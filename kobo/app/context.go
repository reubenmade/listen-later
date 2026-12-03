package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Context for the builder (DEV-14). Claude Code, working on the server for a
// brief, asks this reader for one thing at a time — the tail of the log, a
// picture of the screen, the app's state, the list of data files, one data
// file — with a reason, and the reader answers that request and nothing
// more, without being asked to confirm. Requests reach it after a sync (the
// sync's builder_context count) and while the Claude screen is open (every
// fetch). The server side is listen-later's builder_context.py.
//
// What it will not send, whatever is asked: anything outside its data
// folder (so never config.cfg, which holds the token and server), names
// that look like secrets, files over the cap, binary files other than
// pictures. The device token is scrubbed from any text it sends. With
// Dev.ClaudeAskOff (the switch on the Claude screen) every request is
// refused at once, so Claude does not sit waiting.

type ctxRequest struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Arg    string `json:"arg"`
	Reason string `json:"reason"`
}

type ctxAnswer struct {
	Text    string `json:"text,omitempty"`
	DataB64 string `json:"data_b64,omitempty"`
	Mime    string `json:"mime,omitempty"`
	Note    string `json:"note,omitempty"`
	Refused string `json:"refused,omitempty"`
}

const (
	ctxMaxFile  = 512 << 10 // one data file
	ctxMaxLog   = 256 << 10 // the log tail, at most
	ctxMaxFiles = 2000      // entries in a listing
)

// ctxSecret: file names never sent, wherever they sit.
var ctxSecret = regexp.MustCompile(`(?i)(token|secret|passw|key|cred|wifi|\.cfg$|\.pem$|\.state)`)

// answerContext answers every request the server holds. Call it off the UI
// thread with the radio up. Returns how many it answered.
func answerContext(a *App) int {
	var got struct {
		Requests []ctxRequest `json:"requests"`
	}
	if err := Sync.do("GET", "/api/builder/context-pending", nil, &got); err != nil {
		log.Printf("context: %v", err)
		return 0
	}
	n := 0
	for _, r := range got.Requests {
		ans := ctxRefused("Reuben has switched this off on the Kobo")
		if !Dev.ClaudeAskOff {
			ans = contextAnswer(a, r)
		}
		if err := Sync.do("POST", "/api/builder/context/"+r.ID+"/answer", ans, nil); err != nil {
			log.Printf("context: answering %s: %v", r.ID, err)
			continue
		}
		what := r.Kind
		if ans.Refused != "" {
			what += " (refused: " + ans.Refused + ")"
		}
		log.Printf("context: sent %s %s for %q", what, r.Arg, r.Reason)
		n++
	}
	return n
}

func ctxRefused(why string) ctxAnswer { return ctxAnswer{Refused: why} }

func ctxText(s, mime, note string) ctxAnswer {
	return ctxAnswer{Text: scrubToken(s), Mime: mime, Note: note}
}

var bearer = regexp.MustCompile(`(?i)(bearer\s+)\S+`)

func scrubToken(s string) string {
	if Sync.Token != "" {
		s = strings.ReplaceAll(s, Sync.Token, "[token]")
	}
	return bearer.ReplaceAllString(s, "${1}[token]")
}

// onUI runs f on the UI thread and waits for it (the canvas and the screen
// stack belong to it).
func onUI(a *App, f func()) bool {
	done := make(chan struct{})
	select {
	case a.Async <- func() { f(); close(done) }:
	case <-time.After(5 * time.Second):
		return false
	}
	select {
	case <-done:
		return true
	case <-time.After(10 * time.Second):
		return false
	}
}

func contextAnswer(a *App, r ctxRequest) ctxAnswer {
	dir := a.Store.dir
	switch r.Kind {
	case "log":
		n, _ := strconv.Atoi(r.Arg)
		return ctxLog(filepath.Join(filepath.Dir(dir), "log.log"), n)
	case "files":
		return ctxFiles(dir)
	case "file":
		return ctxFile(dir, r.Arg)
	case "screen":
		var shot []byte
		var note string
		var err error
		if !onUI(a, func() { shot, note, err = screenPNG(a, r.Arg != "top") }) {
			return ctxRefused("the screen was busy; ask again")
		}
		if err != nil {
			return ctxRefused(err.Error())
		}
		return ctxAnswer{DataB64: base64.StdEncoding.EncodeToString(shot), Mime: "image/png", Note: note}
	case "state":
		var st map[string]any
		if !onUI(a, func() { st = appState(a) }) {
			return ctxRefused("the app was busy; ask again")
		}
		if data, err := os.ReadFile(filepath.Join(dir, "update.json")); err == nil {
			st["update"] = json.RawMessage(data)
		}
		data, _ := json.MarshalIndent(st, "", "  ")
		return ctxText(string(data), "application/json", "")
	}
	return ctxRefused("this reader does not know " + strconv.Quote(r.Kind))
}

func ctxLog(path string, lines int) ctxAnswer {
	lines = max(1, min(lines, 1000))
	f, err := os.Open(path)
	if err != nil {
		return ctxRefused("no log on this reader")
	}
	defer f.Close()
	st, _ := f.Stat()
	start := st.Size() - ctxMaxLog
	if start < 0 {
		start = 0
	}
	buf := make([]byte, st.Size()-start)
	f.ReadAt(buf, start)
	all := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if start > 0 && len(all) > 1 {
		all = all[1:] // a partial first line
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return ctxText(strings.Join(all, "\n")+"\n", "text/plain", fmt.Sprintf("%d lines", len(all)))
}

func ctxFiles(dir string) ctxAnswer {
	type entry struct{ rel, line string }
	var out []entry
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if ctxSecret.MatchString(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || len(out) >= ctxMaxFiles {
			return nil
		}
		if info, e := d.Info(); e == nil && info.Mode().IsRegular() {
			out = append(out, entry{rel, fmt.Sprintf("%9d  %s  %s", info.Size(), info.ModTime().Format("2006-01-02 15:04"), rel)})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	lines := make([]string, len(out))
	for i, e := range out {
		lines[i] = e.line
	}
	return ctxText(strings.Join(lines, "\n")+"\n", "text/plain", fmt.Sprintf("%d files", len(out)))
}

// ctxFile sends one file from the data folder: a picture as it is, anything
// else only when it is text.
func ctxFile(dir, rel string) ctxAnswer {
	clean := filepath.Clean(rel)
	if rel == "" || filepath.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "..") {
		return ctxRefused("only files inside the data folder")
	}
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if ctxSecret.MatchString(part) {
			return ctxRefused("that name looks like a secret")
		}
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ctxRefused("no data folder")
	}
	p, err := filepath.EvalSymlinks(filepath.Join(dir, clean))
	if err != nil {
		return ctxRefused("no such file")
	}
	if !strings.HasPrefix(p, root+string(filepath.Separator)) {
		return ctxRefused("only files inside the data folder")
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return ctxRefused("not a file")
	}
	if info.Size() > ctxMaxFile {
		return ctxRefused(fmt.Sprintf("too large (%d KB; the limit is %d KB)", info.Size()>>10, ctxMaxFile>>10))
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ctxRefused("unreadable")
	}
	if strings.HasSuffix(strings.ToLower(p), ".png") {
		return ctxAnswer{DataB64: base64.StdEncoding.EncodeToString(data), Mime: "image/png"}
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ctxRefused("not a text file")
	}
	mime := "text/plain"
	if strings.HasSuffix(p, ".json") {
		mime = "application/json"
	}
	return ctxText(string(data), mime, "")
}

// quietDisplay draws into the real canvas but refreshes nothing, so a
// screen can be painted for a picture without the panel showing it.
type quietDisplay struct{ Display }

func (quietDisplay) Refresh(image.Rectangle, RefreshMode) {}

// screenPNG pictures the screen as grey PNG. under: what is beneath the
// control centre and the Claude screen (what Reuben was looking at), not
// those panels themselves. Runs on the UI thread; the canvas is put back.
func screenPNG(a *App, under bool) ([]byte, string, error) {
	c := a.D.Canvas()
	note := "the screen as shown"
	if under && a.modal != nil {
		saved := append([]uint8(nil), c.Pix...)
		d, m := a.D, a.modal
		a.D, a.modal = quietDisplay{d}, nil
		a.Render(RefreshAuto)
		a.D, a.modal = d, m
		defer copy(c.Pix, saved)
		note = fmt.Sprintf("the screen under the %s", modalName(m))
	}
	g := image.NewGray(c.Bounds())
	for y := c.Rect.Min.Y; y < c.Rect.Max.Y; y++ {
		for x := c.Rect.Min.X; x < c.Rect.Max.X; x++ {
			i := c.PixOffset(x, y)
			r, gg, b := int(c.Pix[i]), int(c.Pix[i+1]), int(c.Pix[i+2])
			g.Pix[g.PixOffset(x, y)] = uint8((299*r + 587*gg + 114*b) / 1000)
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, g); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), note, nil
}

func modalName(m Modal) string {
	s := strings.TrimPrefix(fmt.Sprintf("%T", m), "*main.")
	return strings.TrimSuffix(s, "View")
}

// appState: what a bug report would start with. No library contents.
func appState(a *App) map[string]any {
	var stack []string
	for _, s := range a.stack {
		stack = append(stack, strings.TrimPrefix(fmt.Sprintf("%T", s), "*main."))
	}
	st := map[string]any{
		"build":   appBuild,
		"screens": stack,
		"size":    fmt.Sprintf("%dx%d", a.W, a.H),
		"turn":    a.D.Turn(),
		"device":  Dev,
		"time":    time.Now().Format(time.RFC3339),
	}
	if a.modal != nil {
		st["modal"] = strings.TrimPrefix(fmt.Sprintf("%T", a.modal), "*main.")
	}
	if !a.LastSync.IsZero() {
		st["last_sync"] = a.LastSync.Format(time.RFC3339)
	}
	if a.LastSyncErr != nil {
		st["last_sync_error"] = scrubToken(a.LastSyncErr.Error())
	}
	if q, _ := filepath.Glob(filepath.Join(a.Store.dir, "queue", "*.json")); len(q) > 0 {
		st["queued_ops"] = len(q)
	}
	if q, _ := filepath.Glob(filepath.Join(a.Store.dir, "queue-failed", "*.json")); len(q) > 0 {
		st["parked_ops"] = len(q)
	}
	return st
}

// appBuild is the build id on the device (context_device.go); "sim" here.
var appBuild = "sim"
