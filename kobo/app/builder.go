package main

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The builder (DEV-13): brief Claude Code from the reader. Reached from the
// control center's Claude tile. A thread is one piece of work: the brief,
// Claude's replies, and what the server's runner did with it (tested,
// pushed to main, undone). The server is listen-later's builder.py; Claude
// Code runs in its worker container, not here.
//
// Unlike sync this is live: opening the view fetches the threads (raising
// the radio as Sync now does), and while one is queued or running it asks
// again every 15 seconds. The last answer is kept in <data>/builder.json, so
// the view opens at once, and offline, with what was last seen.
//
// Briefs and replies are written in the note editor (typing, dictation; the
// pen's ink is not sent, only text) and sent live. If sending fails the
// draft stays, in <data>/builder-draft-<thread or "new">.json.

type bMsg struct {
	Role string `json:"role"` // you | claude | runner
	Text string `json:"text"`
	At   string `json:"created_at"`
}

type bThread struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	State    string   `json:"state"`
	Commits  []string `json:"commits"`
	Updated  string   `json:"updated_at"`
	Messages []bMsg   `json:"messages"`
	Step     string   `json:"step"` // what it is doing now, while it runs
}

type bStatus struct {
	Alive  bool   `json:"alive"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason"`
}

type bList struct {
	Threads []bThread `json:"threads"`
	Status  bStatus   `json:"status"`
	Context int       `json:"context_pending"` // Claude's requests for context (context.go)
}

func builderCache(dir string) string { return filepath.Join(dir, "builder.json") }

func builderDraftPath(dir, id string) string {
	if id == "" {
		id = "new"
	}
	return filepath.Join(dir, "builder-draft-"+id+".json")
}

// builderBusy: a state in which the server will change the thread by itself.
func builderBusy(state string) bool {
	switch state {
	case "queued", "running", "stopping", "undo-queued":
		return true
	}
	return false
}

func builderStateLabel(t bThread) string {
	switch t.State {
	case "queued":
		return "waiting its turn"
	case "running":
		return "Claude is working"
	case "stopping":
		return "stopping"
	case "waiting":
		return "Claude replied"
	case "shipped":
		return "shipped"
	case "failed":
		return "not shipped"
	case "undo-queued":
		return "undoing"
	case "undone":
		return "undone"
	}
	return t.State
}

// builderWhen: a server time as the owner reads it — the time today, the
// day otherwise.
func builderWhen(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ""
	}
	t = t.Local()
	if y, m, d := t.Date(); y == wallNow().Year() && m == wallNow().Month() && d == wallNow().Day() {
		return t.Format("15:04")
	}
	return t.Format("2 Jan 15:04")
}

type BuilderView struct {
	rect     image.Rectangle
	data     bList
	open     string // the thread shown; "" = the list
	note     string // under the header: fetching, an error, when last fetched
	fetched  time.Time
	busy     bool // a request is in flight
	top      int  // lines of the open thread scrolled off above
	end      bool // bring the end of the thread into view at the next draw
	body     image.Rectangle
	overflow bool
	confirm  string // "undo" armed by a first tap
	btns     []*Button
	rows     []image.Rectangle // list rows, parallel to data.Threads
}

func openBuilder(a *App) {
	v := &BuilderView{rect: image.Rect(0, StatusBarH, a.W, a.H)}
	if data, err := os.ReadFile(builderCache(a.Store.dir)); err == nil {
		json.Unmarshal(data, &v.data)
	}
	a.ShowModal(v)
	v.fetch(a)
}

func (v *BuilderView) Rect() image.Rectangle { return v.rect }

func (v *BuilderView) thread() *bThread {
	for i := range v.data.Threads {
		if v.data.Threads[i].ID == v.open {
			return &v.data.Threads[i]
		}
	}
	return nil
}

// online runs f off the UI thread with the radio up, then done on the UI
// thread with f's error.
func (v *BuilderView) online(a *App, f func() error, done func(err error)) {
	if !Sync.Enabled() {
		done(fmt.Errorf("sync is not set up on this reader"))
		return
	}
	v.busy = true
	go func() {
		wifiRaise()
		err := f()
		a.Async <- func() {
			v.busy = false
			wifiTouch()
			done(err)
		}
	}()
}

func (v *BuilderView) fetch(a *App) {
	if v.busy {
		return
	}
	v.note = "Fetching…"
	v.repaintHead(a)
	var got bList
	dir := a.Store.dir
	v.online(a, func() error {
		err := Sync.do("GET", "/api/builder/threads?full=1&limit=12", nil, &got)
		if err == nil && got.Context > 0 && answerContext(a) > 0 {
			// the answers are step lines in the thread: show them
			Sync.do("GET", "/api/builder/threads?full=1&limit=12", nil, &got)
		}
		return err
	}, func(err error) {
		v.fetched = time.Now()
		if err != nil {
			v.note = "Offline: " + shortErr(err)
		} else {
			v.data = got
			v.note = ""
			if data, e := json.Marshal(got); e == nil {
				writeFileAtomic(builderCache(dir), data)
			}
		}
		v.repaint(a)
	})
}

// adopt puts a thread the server just returned into the list, newest first.
func (v *BuilderView) adopt(a *App, t bThread) {
	var rest []bThread
	for _, o := range v.data.Threads {
		if o.ID != t.ID {
			rest = append(rest, o)
		}
	}
	var clean []bMsg
	for _, m := range t.Messages {
		if m.Role != "step" {
			clean = append(clean, m)
		}
	}
	t.Messages = clean
	v.data.Threads = append([]bThread{t}, rest...)
	if data, e := json.Marshal(v.data); e == nil {
		writeFileAtomic(builderCache(a.Store.dir), data)
	}
}

// post sends a brief or a reply (or stop/undo, with no text).
func (v *BuilderView) post(a *App, path string, body any, after func(ok bool)) {
	var got struct {
		Thread bThread `json:"thread"`
		Status bStatus `json:"status"`
	}
	v.note = "Sending…"
	if m, ok := body.(map[string]any); ok && m["blocks"] != nil {
		v.note = "Sending… reading the handwriting"
	}
	v.repaintHead(a)
	v.online(a, func() error { return Sync.do("POST", path, body, &got) }, func(err error) {
		if err != nil {
			v.note = "Not sent: " + shortErr(err)
			Toast(a, "Not sent — "+fitText(Body, shortErr(err), a.W-360))
		} else {
			v.note, v.fetched = "", time.Now()
			v.data.Status = got.Status
			v.adopt(a, got.Thread)
			v.open, v.end = got.Thread.ID, true
		}
		if after != nil {
			after(err == nil)
		}
		v.repaint(a)
	})
}

// compose opens the note editor for a new brief (id "") or a reply.
func (v *BuilderView) compose(a *App, id string) {
	draft := builderDraftPath(a.Store.dir, id)
	title := "Brief Claude"
	if t := v.thread(); id != "" && t != nil {
		title = "Reply · " + t.Title
	}
	n := &NoteView{title: title, inkTop: map[int]int{}, follow: true}
	if data, err := os.ReadFile(draft); err == nil {
		json.Unmarshal(data, &n.blocks)
	}
	n.orig = n.encode()
	n.onSave = func(text string, blocks []NoteBlock) {
		if data, err := json.Marshal(blocks); err == nil {
			writeFileAtomic(draft, data)
		}
	}
	n.onSend = func(text string, blocks []NoteBlock) {
		path, body := "/api/builder/threads", map[string]any{"text": text, "source": "kobo"}
		if id != "" {
			path, body = "/api/builder/threads/"+id+"/messages", map[string]any{"text": text}
		}
		if len(blocks) > 0 { // handwriting: the server reads it and keeps the picture for Claude
			body["blocks"] = blocks
		}
		a.ShowModal(v)
		v.post(a, path, body, func(ok bool) {
			if ok {
				os.Remove(draft)
			}
		})
	}
	n.onClose = func() { a.ShowModal(v) }
	n.rect = image.Rect(0, StatusBarH, a.W, a.H)
	n.showKeys(a, true)
	a.ShowModal(n)
}

// Tick asks again every 15 seconds while the server is still working on
// something.
func (v *BuilderView) Tick(a *App) {
	if a.modal != Modal(v) || v.busy || time.Since(v.fetched) < 15*time.Second {
		return
	}
	for _, t := range v.data.Threads {
		if builderBusy(t.State) {
			v.fetch(a)
			return
		}
	}
}

func (v *BuilderView) repaint(a *App) {
	if a.modal != Modal(v) {
		return
	}
	v.Render(a)
	a.D.Refresh(v.rect, RefreshAuto)
}

func (v *BuilderView) repaintHead(a *App) {
	if a.modal != Modal(v) {
		return
	}
	v.Render(a)
	a.D.Refresh(image.Rect(0, v.rect.Min.Y, a.W, v.rect.Min.Y+150), RefreshAuto)
}

const bM = 56

func (v *BuilderView) Render(a *App) {
	c := a.D.Canvas()
	r := v.rect
	FillRect(c, r, 255)
	HLine(c, 0, a.W, r.Min.Y, 5, 0)
	v.btns = v.btns[:0]
	btn := func(label string, x1, w int, fill bool, tap func()) int {
		v.btns = append(v.btns, &Button{R: image.Rect(x1-w, r.Min.Y+14, x1, r.Min.Y+78), Label: label, Fill: fill, OnTap: tap})
		return x1 - w - 14
	}
	if t := v.thread(); t != nil {
		v.renderThread(a, *t, btn)
	} else {
		v.open = ""
		v.renderList(a, btn)
	}
	for _, b := range v.btns {
		b.Draw(c)
	}
}

// statusLine: whether the server's builder can take work, and how fresh
// this view is.
func (v *BuilderView) statusLine() string {
	if v.note != "" {
		return v.note
	}
	s := v.data.Status
	line := "Ready"
	if !s.Ready {
		line = "Not ready: " + s.Reason
		if s.Reason == "" {
			line = "Not ready"
		}
	}
	if !v.fetched.IsZero() {
		line += " · " + v.fetched.Format("15:04")
	}
	return line
}

func (v *BuilderView) renderList(a *App, btn func(string, int, int, bool, func()) int) {
	c := a.D.Canvas()
	r := v.rect
	DrawStringTop(c, H2, "Claude", bM, r.Min.Y+24, 0)
	x := btn("done", a.W-bM, 150, false, func() { a.CloseModal() })
	x = btn("refresh", x, 170, false, func() { v.fetch(a) })
	btn("new", x, 130, true, func() { v.compose(a, "") })
	DrawStringTop(c, Small, fitText(Small, v.statusLine(), a.W-2*bM), bM, r.Min.Y+96, 90)
	y := r.Min.Y + 140
	HLine(c, bM, a.W-bM, y, 2, 0)
	v.rows = v.rows[:0]
	// DEV-14: whether Claude's requests for this reader's log, screen and
	// files are answered (context.go).
	ask := "Claude may ask this Kobo for its log, screen and files: on"
	if Dev.ClaudeAskOff {
		ask = "Claude may ask this Kobo for its log, screen and files: off"
	}
	bottom := r.Max.Y - 96
	v.btns = append(v.btns, &Button{R: image.Rect(bM, bottom+16, a.W-bM, bottom+80), Label: ask,
		OnTap: func() {
			Dev.ClaudeAskOff = !Dev.ClaudeAskOff
			saveDeviceSettings()
			v.repaint(a)
		}})
	if len(v.data.Threads) == 0 {
		WrapDraw(c, Body, "No threads yet. Tap new and say what you would like built: Claude Code works on "+
			"listen-later on the server, tests it, and ships it to main.", bM, y+30, a.W-2*bM, 90)
		return
	}
	for _, t := range v.data.Threads {
		row := image.Rect(0, y, a.W, y+112)
		if row.Max.Y > bottom {
			break
		}
		DrawStringTop(c, Bold, fitText(Bold, t.Title, a.W-2*bM), bM, y+16, 0)
		sub := builderStateLabel(t) + " · " + builderWhen(t.Updated)
		if t.Step != "" && t.State == "running" {
			sub += " · " + t.Step
		} else if n := len(t.Messages); n > 0 {
			sub += " · " + strings.Join(strings.Fields(t.Messages[n-1].Text), " ")
		}
		DrawStringTop(c, Small, fitText(Small, sub, a.W-2*bM), bM, y+62, 90)
		if builderBusy(t.State) {
			FillRect(c, image.Rect(bM-30, y+30, bM-16, y+44), 0)
		}
		HLine(c, bM, a.W-bM, row.Max.Y, 1, 170)
		v.rows = append(v.rows, row)
		y = row.Max.Y
	}
}

type bLine struct {
	s   string
	f   Face
	g   uint8
	gap int // space above
}

func (v *BuilderView) lines(t bThread, w int) []bLine {
	var out []bLine
	for _, m := range t.Messages {
		who := map[string]string{"you": "You", "claude": "Claude", "runner": "Builder"}[m.Role]
		if who == "" {
			continue
		}
		out = append(out, bLine{s: who + " · " + builderWhen(m.At), f: Small, g: 110, gap: 26})
		g := uint8(0)
		if m.Role == "runner" {
			g = 70
		}
		for _, para := range strings.Split(m.Text, "\n") {
			ls := wrapLines(rdBody, para, w)
			if len(ls) == 0 {
				out = append(out, bLine{s: "", f: rdBody, gap: 0})
				continue
			}
			for _, l := range ls {
				out = append(out, bLine{s: l, f: rdBody, g: g})
			}
		}
	}
	if t.Step != "" && builderBusy(t.State) {
		out = append(out, bLine{s: "› " + t.Step, f: Small, g: 110, gap: 20})
	}
	return out
}

func (v *BuilderView) renderThread(a *App, t bThread, btn func(string, int, int, bool, func()) int) {
	c := a.D.Canvas()
	r := v.rect
	x := btn("back", a.W-bM, 150, false, func() { v.open, v.confirm = "", ""; v.repaint(a) })
	x = btn("refresh", x, 170, false, func() { v.fetch(a) })
	title := fitText(Bold, t.Title, x-bM-10)
	DrawStringTop(c, Bold, title, bM, r.Min.Y+28, 0)
	line := builderStateLabel(t)
	if len(t.Commits) > 0 {
		var short []string
		for _, s := range t.Commits {
			short = append(short, s[:min(7, len(s))])
		}
		line += " · " + strings.Join(short, ", ")
	}
	if v.note != "" {
		line = v.note
	}
	DrawStringTop(c, Small, fitText(Small, line, a.W-2*bM), bM, r.Min.Y+96, 90)
	HLine(c, bM, a.W-bM, r.Min.Y+140, 2, 0)

	// the bar: reply, and stop or undo
	bar := image.Rect(0, r.Max.Y-noteBarH, a.W, r.Max.Y)
	bx := bM
	add := func(label string, w int, fill bool, tap func()) {
		v.btns = append(v.btns, &Button{R: image.Rect(bx, bar.Min.Y+10, bx+w, bar.Max.Y-12), Label: label, Fill: fill, OnTap: tap})
		bx += w + 14
	}
	add("reply", 170, true, func() { v.compose(a, t.ID) })
	if builderBusy(t.State) && t.State != "stopping" {
		add("stop", 140, false, func() { v.post(a, "/api/builder/threads/"+t.ID+"/stop", map[string]any{}, nil) })
	} else if len(t.Commits) > 0 && t.State != "undone" {
		label := "undo"
		if v.confirm == "undo" {
			label = "undo: sure?"
		}
		add(label, 220, v.confirm == "undo", func() {
			if v.confirm != "undo" {
				v.confirm = "undo"
				v.repaint(a)
				return
			}
			v.confirm = ""
			v.post(a, "/api/builder/threads/"+t.ID+"/undo", map[string]any{}, nil)
		})
	}

	// the messages, from v.top; the newest in view when asked
	v.body = image.Rect(bM, r.Min.Y+150, a.W-bM, bar.Min.Y-8)
	ls := v.lines(t, v.body.Dx())
	h := func(l bLine) int { return l.gap + l.f.Line }
	total := 0
	for _, l := range ls {
		total += h(l)
	}
	if v.end {
		// first line whose rest fits
		v.top, v.end = 0, false
		for rest := total; v.top < len(ls) && rest > v.body.Dy(); v.top++ {
			rest -= h(ls[v.top])
		}
	}
	v.top = clamp(v.top, 0, max(len(ls)-1, 0))
	y := v.body.Min.Y
	v.overflow = v.top > 0
	for _, l := range ls[v.top:] {
		if y+h(l) > v.body.Max.Y {
			v.overflow = true
			break
		}
		y += l.gap
		DrawStringTop(c, l.f, l.s, bM, y, l.g)
		y += l.f.Line
	}
}

func (v *BuilderView) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	if hitButtons(a, t, v.btns) {
		return
	}
	pt := image.Pt(t.X, t.Y)
	if v.open == "" {
		for i, row := range v.rows {
			if pt.In(row) && i < len(v.data.Threads) {
				v.open, v.end, v.confirm = v.data.Threads[i].ID, true, ""
				v.repaint(a)
				return
			}
		}
		return
	}
	if pt.In(v.body) && v.overflow { // top half back, bottom half on
		step := max(v.body.Dy()/rdBody.Line-2, 1)
		if pt.Y < (v.body.Min.Y+v.body.Max.Y)/2 {
			v.top -= step
		} else {
			v.top += step
		}
		v.repaint(a)
	}
}
