package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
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
	Pushed, Rejected int // ops stored / parked
	Fetched          int // article bodies downloaded
	Total            int // articles in the queue
}

func (r SyncResult) String() string {
	return fmt.Sprintf("Synced: %d articles (%d new), %d notes sent", r.Total, r.Fetched, r.Pushed)
}

var syncClient = &http.Client{Timeout: 30 * time.Second}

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

	// ---- 2. pull
	var index struct {
		Articles []libMeta `json:"articles"`
	}
	if err := c.do("GET", "/api/kobo/sync", nil, &index); err != nil {
		return res, fmt.Errorf("pull: %w", err)
	}
	res.Total = len(index.Articles)
	os.MkdirAll(libDir(dataDir), 0755)
	have := map[string]string{}
	for _, m := range readLibIndex(dataDir) {
		have[m.ID] = m.Hash
	}
	for _, m := range index.Articles {
		path := filepath.Join(libDir(dataDir), m.ID+".json")
		if _, err := os.Stat(path); err == nil && have[m.ID] == m.Hash {
			continue
		}
		var raw json.RawMessage
		if err := c.do("GET", "/api/kobo/articles/"+m.ID, nil, &raw); err != nil {
			log.Printf("sync: fetch %s: %v", m.ID, err)
			continue // listed without a body; LoadLibrary skips it, next sync retries
		}
		if err := writeFileAtomic(path, raw); err != nil {
			return res, err
		}
		res.Fetched++
	}
	data, _ := json.MarshalIndent(index.Articles, "", " ")
	if err := writeFileAtomic(filepath.Join(libDir(dataDir), "index.json"), data); err != nil {
		return res, err
	}
	// Drop bodies the server no longer lists (archived there, or left over
	// from another server): the index is the truth.
	keep := map[string]bool{"index.json": true}
	for _, m := range index.Articles {
		keep[m.ID+".json"] = true
	}
	if files, err := os.ReadDir(libDir(dataDir)); err == nil {
		for _, f := range files {
			if !keep[f.Name()] {
				os.Remove(filepath.Join(libDir(dataDir), f.Name()))
			}
		}
	}
	log.Printf("sync: ok — %+v", res)
	return res, nil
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
	go func() {
		// A manual sync with the radio off: bring it up for the sync, then
		// put it back the way the user had it.
		raised := false
		if announce && !WifiUp() {
			SetWifi(true)
			raised = true
		}
		res, err := SyncNow(dir)
		if raised {
			SetWifi(false)
		}
		a.Async <- func() {
			a.syncing = false
			a.LastSync, a.LastSyncErr = time.Now(), err
			if err != nil {
				log.Printf("sync: failed: %v", err)
				if announce {
					Toast(a, "Sync failed — "+fitText(Body, err.Error(), a.W-360))
				}
				return
			}
			changed := res.Fetched > 0 || len(articles) != res.Total
			if changed && LoadLibrary(dir) > 0 && a.modal == nil {
				a.Render(RefreshAuto)
			}
			if announce {
				Toast(a, res.String())
			}
		}
	}()
}
