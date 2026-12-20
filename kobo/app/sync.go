package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	// The Kobo has no CA store where Go looks; embed Mozilla's roots.
	_ "golang.org/x/crypto/x509roots/fallback"
)

// Sync with the listen-later server (kobo_sync.py there). "Room-temperature
// inbox": it runs on wake, at launch, or on a manual tap — never live.
//
//  1. PUSH  every file in <data>/queue/ (one mutation each, written by the
//           Store) goes up in one request. The server answers with the ids it
//           has safely stored; exactly those files are deleted. Anything it
//           rejects is parked in queue-failed/ so one bad op can't wedge the
//           queue. Crash or power cut mid-sync = the files are still there
//           and the server de-duplicates by id.
//  2. PULL  the queue index; fetch only articles whose content hash changed.
//
// Config (config.cfg):  server = https://listen.example   token = <device token>

type SyncConfig struct {
	Server string
	Token  string
	Device string
}

// Sync is set once at startup by the device backend.
var Sync SyncConfig

func (c SyncConfig) Enabled() bool { return c.Server != "" && c.Token != "" }

type SyncResult struct {
	Pushed, Rejected int         // ops stored / parked
	Fetched          int         // document bodies downloaded
	Images           int         // figures downloaded
	Total            int         // documents in the library
	Remote           []Highlight // highlights the server holds (merged on the UI thread)
	RemoteComplete   bool        // Remote is every highlight, so one missing from it was removed
	FeedChanged      bool        // the home-screen cards or agent notes are different
	LayoutChanged    bool        // reader settings were changed on another device
	ContextPending   int         // the builder's Claude is waiting on this many requests (context.go)
	Instants         int         // live instants on the server (instants.go)
	NewInstants      []string    // ones that were not here at the last sync, newest first
}

func (r SyncResult) String() string {
	return fmt.Sprintf("Synced: %d documents (%d new), %d changes sent", r.Total, r.Fetched, r.Pushed)
}

// libFormat names what this build reads from a document body beyond its
// text; raising it makes the next sync fetch every body again.
const libFormat = "5" // 5: footnotes set as a bare number before the note (2026-12-04)

var syncClient = &http.Client{Timeout: 30 * time.Second}

// getRaw fetches a binary resource (figures). A 404 is not an error here:
// the server answers 404 for decorative images, and that is final.
func (c SyncConfig) getRaw(path string) ([]byte, bool, error) {
	req, err := http.NewRequest("GET", strings.TrimRight(c.Server, "/")+path, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := syncClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, false, nil
	}
	if resp.StatusCode != 200 {
		return nil, false, fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return data, err == nil, err
}

func (c SyncConfig) do(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(c.Server, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", "reubenos-kobo")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := syncClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s %s: HTTP %d: %.120s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// writeFileAtomic: tmp + rename, so a power cut never leaves a half article.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SyncNow runs one full sync. It blocks on the network: call it off the UI
// thread. It touches only files, never UI state.
func SyncNow(dataDir string) (SyncResult, error) {
	var res SyncResult
	c := Sync
	if !c.Enabled() {
		return res, fmt.Errorf("sync is not set up (server/token missing in config.cfg)")
	}

	// ---- 1. push
	qdir := filepath.Join(dataDir, "queue")
	names, _ := filepath.Glob(filepath.Join(qdir, "*.json"))
	sort.Strings(names) // filenames start with a millisecond timestamp
	const batch = 200
	for len(names) > 0 {
		n := min(batch, len(names))
		var ops []map[string]any
		byID := map[string]string{}
		for _, path := range names[:n] {
			data, err := os.ReadFile(path)
			var op map[string]any
			if err != nil || json.Unmarshal(data, &op) != nil {
				log.Printf("sync: unreadable queue file %s — parking it", path)
				park(dataDir, path)
				continue
			}
			id := strings.TrimSuffix(filepath.Base(path), ".json")
			op["id"] = id
			ops = append(ops, op)
			byID[id] = path
		}
		names = names[n:]
		if len(ops) == 0 {
			continue
		}
		var reply struct {
			Stored []string `json:"stored"`
			Failed []struct {
				ID, Error string
			} `json:"failed"`
		}
		if err := c.do("POST", "/api/kobo/push", map[string]any{"device": c.Device, "ops": ops}, &reply); err != nil {
			return res, fmt.Errorf("push: %w", err)
		}
		for _, id := range reply.Stored {
			if p, ok := byID[id]; ok {
				os.Remove(p)
				res.Pushed++
			}
		}
		for _, f := range reply.Failed {
			if p, ok := byID[f.ID]; ok {
				log.Printf("sync: server rejected %s: %s", f.ID, f.Error)
				park(dataDir, p)
				res.Rejected++
			}
		}
	}

	// ---- 1b. reader layout: ours goes up if we changed it, otherwise the
	// server's comes down if another device did.
	if rsDirty {
		if err := c.do("PUT", "/api/kobo/settings", map[string]any{"reader": RS, "ts": rsTS}, nil); err != nil {
			return res, fmt.Errorf("settings: %w", err)
		}
		rsDirty = false
		saveReaderSettings()
	}

	// ---- 2. pull
	var index struct {
		Articles    []libMeta       `json:"articles"`
		Suggestions []suggestion    `json:"suggestions"`
		Curator     json.RawMessage `json:"curator"`
		Feed        json.RawMessage `json:"feed"`            // home-screen cards, composed by the server
		Stats       json.RawMessage `json:"stats"`           // the reading habit numbers (stats.go)
		Context     int             `json:"builder_context"` // requests from the builder (context.go)
		Instants    []libMeta       `json:"instants"`        // agent-pushed, ephemeral; never in Articles (instants.go)
		Settings    struct {
			Reader json.RawMessage `json:"reader"`
			TS     string          `json:"ts"`
		} `json:"settings"`
	}
	if err := c.do("GET", "/api/kobo/sync", nil, &index); err != nil {
		return res, fmt.Errorf("pull: %w", err)
	}
	res.Total = len(index.Articles)
	res.ContextPending = index.Context
	res.LayoutChanged = adoptServerReader(index.Settings.Reader, index.Settings.TS)
	os.MkdirAll(libDir(dataDir), 0755)
	have := map[string]string{}
	for _, m := range readLibIndex(dataDir) {
		have[m.ID] = m.Hash
	}
	oldInstants := map[string]bool{}
	for _, m := range readInstantIndex(dataDir) {
		have[m.ID] = m.Hash
		oldInstants[m.ID] = true
	}
	// Bodies to fetch: the queue, then the instants (listed apart, fetched alike).
	want := append(append([]libMeta{}, index.Articles...), index.Instants...)
	res.Instants = len(index.Instants)
	for _, m := range index.Instants {
		if !oldInstants[m.ID] {
			res.NewInstants = append(res.NewInstants, m.ID) // the server lists newest first
		}
	}
	// The server can start sending more with a document without its text —
	// and so its hash — changing (note references, 2026-12-02). When this
	// build understands more than the copies on the card were fetched for,
	// fetch every body once more. Pictures already here are kept.
	fmtPath := filepath.Join(libDir(dataDir), "format")
	if got, _ := os.ReadFile(fmtPath); strings.TrimSpace(string(got)) != libFormat {
		log.Printf("sync: library format %q -> %s: fetching every document again", strings.TrimSpace(string(got)), libFormat)
		have = map[string]string{}
	}
	// Books gained their print pages (paper mode, READ-16) without their
	// hash changing: fetch each book once more.
	pagesPath := filepath.Join(libDir(dataDir), "format-pages")
	if _, err := os.Stat(pagesPath); err != nil {
		for _, m := range index.Articles {
			if m.Kind == "book" {
				delete(have, m.ID)
			}
		}
	}
	allFetched, pagesSent := true, true
	haveAny := map[string]bool{} // documents with a body on the card, whatever its hash
	for _, m := range readLibIndex(dataDir) {
		haveAny[m.ID] = true
	}
	for _, m := range want {
		path := filepath.Join(libDir(dataDir), m.ID+".json")
		if _, err := os.Stat(path); err == nil && have[m.ID] == m.Hash {
			continue
		}
		var raw json.RawMessage
		if err := c.do("GET", "/api/kobo/articles/"+m.ID, nil, &raw); err != nil {
			log.Printf("sync: fetch %s: %v", m.ID, err)
			allFetched = false
			continue // listed without a body; LoadLibrary skips it, next sync retries
		}
		// Figures first, body last: the body file is what marks a document
		// as complete, so an interrupted sync re-fetches it next time.
		var doc libArticle
		if json.Unmarshal(raw, &doc) == nil {
			if m.Kind == "book" && doc.Pages == nil {
				pagesSent = false
			}
			for _, b := range doc.Blocks {
				if b.T != "img" || b.Src == "" {
					continue
				}
				if _, err := os.Stat(imgPath(dataDir, m.ID, b.Src)); err == nil && have[m.ID] == "" {
					if _, known := haveAny[m.ID]; known {
						continue // a re-fetch of a document we had: its pictures are on the card
					}
				}
				data, ok, err := c.getRaw(fmt.Sprintf("/api/kobo/articles/%s/img/%s?w=1000", m.ID, b.Src))
				if err != nil {
					log.Printf("sync: image %s/%s: %v", m.ID, b.Src, err)
					continue
				}
				if !ok {
					data = nil // decorative: remember with an empty file
				} else {
					res.Images++
				}
				writeFileAtomic(imgPath(dataDir, m.ID, b.Src), data)
			}
		}
		if err := writeFileAtomic(path, raw); err != nil {
			return res, err
		}
		res.Fetched++
	}
	for _, m := range index.Instants { // reactive instants: the spec and its pictures, beside the plain body
		if m.Reactive != nil {
			if err := syncReactive(c, dataDir, m, &res); err != nil {
				log.Printf("sync: reactive %s: %v", m.ID, err)
			}
		}
	}
	if allFetched {
		writeFileAtomic(fmtPath, []byte(libFormat))
		if pagesSent { // a server from before print pages: ask again next time
			writeFileAtomic(pagesPath, []byte("1"))
		}
	}
	if len(index.Curator) > 0 {
		writeFileAtomic(filepath.Join(libDir(dataDir), "curator.json"), index.Curator)
	}
	if len(index.Feed) > 0 { // absent on a server from before the feed existed
		res.FeedChanged = replaceIfChanged(filepath.Join(libDir(dataDir), "feed.json"), index.Feed)
	}
	if len(index.Stats) > 0 && string(index.Stats) != "null" &&
		replaceIfChanged(filepath.Join(libDir(dataDir), "stats.json"), index.Stats) {
		res.FeedChanged = true // the Today band shows them
	}
	if sg, err := json.Marshal(index.Suggestions); err == nil {
		writeFileAtomic(filepath.Join(libDir(dataDir), "suggestions.json"), sg)
	}
	data, _ := json.MarshalIndent(index.Articles, "", " ")
	if err := writeFileAtomic(filepath.Join(libDir(dataDir), "index.json"), data); err != nil {
		return res, err
	}
	// The instants have their own index, so nothing that reads the queue's can see them.
	for i := range index.Instants {
		index.Instants[i].Instant = true
	}
	if idata, err := json.MarshalIndent(index.Instants, "", " "); err == nil {
		if err := writeFileAtomic(filepath.Join(libDir(dataDir), "instants.json"), idata); err != nil {
			return res, err
		}
	}
	// ---- 3. highlights made elsewhere (the web reader). Not fatal if it fails.
	var ann struct {
		Annotations []struct {
			Kind string          `json:"kind"`
			Data json.RawMessage `json:"data"`
		} `json:"annotations"`
		Complete bool `json:"complete"` // every row of the kinds asked for (older servers: the newest 500 of all kinds)
	}
	annErr := c.do("GET", "/api/kobo/annotations?kinds=highlight,note", nil, &ann)
	res.RemoteComplete = annErr == nil && ann.Complete
	if annErr != nil {
		log.Printf("sync: annotations: %v", annErr)
	}
	notes := []json.RawMessage{}
	for _, an := range ann.Annotations {
		var h Highlight
		if an.Kind == "highlight" && json.Unmarshal(an.Data, &h) == nil && h.ID != "" {
			res.Remote = append(res.Remote, h)
		}
		if an.Kind == "note" { // written by an agent, or a reply in such a thread
			notes = append(notes, an.Data)
		}
	}
	if annErr == nil {
		if data, e := json.Marshal(notes); e == nil &&
			replaceIfChanged(filepath.Join(libDir(dataDir), "agent-notes.json"), data) {
			res.FeedChanged = true
		}
	}

	// Drop bodies the server no longer lists (archived there, or left over
	// from another server): the index is the truth.
	keep := map[string]bool{}
	for _, m := range want {
		keep[m.ID] = true
	}
	if files, err := os.ReadDir(libDir(dataDir)); err == nil {
		for _, f := range files {
			name := f.Name()
			id := libFileID(name)
			if libKeep[name] { // not documents
				continue
			}
			if name != "index.json" && !keep[id] {
				os.Remove(filepath.Join(libDir(dataDir), f.Name()))
			}
		}
	}
	log.Printf("sync: ok — %s (%d figures, %d remote highlights)", res, res.Images, len(res.Remote))
	return res, nil
}

// syncReactive fetches a reactive instant's spec (and the owner's inputs the
// server has) and its pictures, when the copy on the card is not current. The
// spec file is written last: it is what marks the document as complete.
func syncReactive(c SyncConfig, dataDir string, m libMeta, res *SyncResult) error {
	var have rxFile
	if data, err := os.ReadFile(rxPath(dataDir, m.ID)); err == nil && json.Unmarshal(data, &have) == nil &&
		have.Hash == m.Reactive.Hash && have.State.Rev == m.Reactive.Rev {
		complete := true
		for _, im := range have.Images {
			if st, err := os.Stat(rxImgPath(dataDir, m.ID, im.ID, im.SHA)); err != nil || st.Size() == 0 {
				complete = false
			}
		}
		if complete {
			return nil
		}
	}
	var raw json.RawMessage
	if err := c.do("GET", "/api/kobo/reactive/"+m.ID, nil, &raw); err != nil {
		return err
	}
	var f rxFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	for _, im := range f.Images {
		p := rxImgPath(dataDir, m.ID, im.ID, im.SHA)
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			continue
		}
		data, ok, err := c.getRaw("/api/kobo/reactive/" + m.ID + "/img/" + im.ID)
		if err != nil || !ok {
			return fmt.Errorf("image %s: %v", im.ID, err)
		}
		if err := writeFileAtomic(p, data); err != nil {
			return err
		}
		res.Images++
	}
	return writeFileAtomic(rxPath(dataDir, m.ID), raw)
}

// libFileID is the document a file in the library folder belongs to:
// <id>.json (its body), <id>-img<n>.dat (a figure), <id>.rx.json (a reactive
// instant's spec) and <id>-rximg-<name>-<sha>.dat (its pictures).
func libFileID(name string) string {
	id := strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".rx")
	if i := strings.Index(name, "-img"); i > 0 && strings.HasSuffix(name, ".dat") {
		id = name[:i]
	}
	if i := strings.Index(name, "-rximg-"); i > 0 && strings.HasSuffix(name, ".dat") {
		id = name[:i]
	}
	return id
}

// netFailure: the request never reached the server (no name, no route, no
// connection), as against the server answering with an error.
func netFailure(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	return errors.As(err, &dns) || errors.As(err, &op)
}

// replaceIfChanged writes data to path unless that is what it already holds.
// libKeep are the files in the library folder that are not documents, which
// the prune at the end of a sync must leave alone. A new one goes here, or it
// is deleted at every sync (as the reading numbers were, STAT-01).
var libKeep = map[string]bool{
	"suggestions.json": true, "curator.json": true, "feed.json": true, "agent-notes.json": true,
	"format": true, "format-pages": true,
	"stats.json": true, "stats-local.json": true, // stats.go
	"instants.json": true, // instants.go: the instants' own index
}

func replaceIfChanged(path string, data []byte) bool {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false
	}
	return writeFileAtomic(path, data) == nil
}

func park(dataDir, path string) {
	dir := filepath.Join(dataDir, "queue-failed")
	os.MkdirAll(dir, 0755)
	os.Rename(path, filepath.Join(dir, filepath.Base(path)))
}

// StartSync runs a sync in the background and reports on the UI thread:
// reloads the library, repaints if nothing modal is in the way, and (when
// announce is set) toasts the outcome. One at a time.
func (a *App) StartSync(announce bool) {
	if a.syncing || !Sync.Enabled() {
		if announce && !Sync.Enabled() {
			Toast(a, "Sync isn't set up yet (no server token on this device)")
		}
		return
	}
	a.syncing = true
	dir := a.Store.dir
	rxFlush(a.Store, 0) // inputs changed on an instant go up with this sync (reactive.go)
	go func() {
		// The radio is normally off (wifipolicy.go): bring it up for the sync.
		// The policy drops it again a little after we finish.
		wifiRaise()
		res, err := SyncNow(dir)
		if err != nil && netFailure(err) && WifiUp() {
			// Joined, but the name or the server could not be reached yet:
			// once more, after Go's resolv.conf cache (5 s) has run out.
			log.Printf("sync: %v — trying again in 6s", err)
			time.Sleep(6 * time.Second)
			waitNetReady(netReadyWait)
			res, err = SyncNow(dir)
		}
		if err == nil && res.ContextPending > 0 {
			answerContext(a) // Claude, working on a brief, asked this reader for something
		}
		staged := ""
		if err == nil && checkUpdate != nil {
			staged = checkUpdate(dir) // a newer build of this app, signed by the owner
		}
		a.Async <- func() {
			if staged != "" {
				updateReady = staged
			}
			a.syncing = false
			wifiTouch()
			a.LastSync, a.LastSyncErr = wallNow(), err
			if cb := a.onSynced; cb != nil { // the both-buttons chord is waiting on this one (instants.go)
				a.onSynced = nil
				defer cb(res, err)
			}
			if err != nil {
				log.Printf("sync: failed: %v", err)
				if announce {
					Toast(a, "Sync failed — "+fitText(Body, err.Error(), a.W-360))
				}
				return
			}
			// Always reload: positions read on another device arrive in the
			// index even when no document body changed.
			newHl := a.Store.MergeHighlights(res.Remote, res.RemoteComplete)
			var listed []string
			for _, m := range readLibIndex(dir) {
				listed = append(listed, m.ID)
			}
			a.Store.Restore(listed)
			open, before := "", ""
			if a.OpenDoc != nil {
				if open = a.OpenDoc(); open != "" && a.Store.Progress[open] != nil {
					before = a.Store.Progress[open].TS
				}
			}
			n := LoadLibrary(dir, a.Store)
			adoptServerPaper(a.Store, readLibIndex(dir)) // READ-16: paper or screen, page shift, pace
			// Read further on another device while this document sat open
			// here: go there, or the next page turn would send the old place
			// back as the newest.
			moved := false
			if pr := a.Store.Progress[open]; open != "" && pr != nil && pr.TS != before && !pr.Finished && a.OnRemotePosition != nil {
				moved = a.OnRemotePosition(pr.Block)
			}
			if res.LayoutChanged && a.OnLayoutChange != nil {
				a.OnLayoutChange()
			}
			if n > 0 && a.modal == nil && (moved || res.Fetched > 0 || res.LayoutChanged || newHl > 0 || res.FeedChanged || len(res.NewInstants) > 0 || a.atIndex()) {
				a.Render(RefreshAuto)
			}
			if announce {
				Toast(a, res.String())
			}
		}
	}()
}
