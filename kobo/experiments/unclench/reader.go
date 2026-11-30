package main

import (
	"encoding/json"
	"image"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"

	"unclench/doc"
)

// Reader is the essay on the device: a stack of levels (the essay, then
// whatever was tapped into — a detour, a practice card, a progression
// level), each remembering its page. The grammar is the pager model from
// INTERACTION-PATTERNS.md §0:
//
//   - page buttons  = previous / next page at this depth
//   - tap a card    = descend into it
//   - hold a button = ascend one level
//
// Drag on text selects for highlighting, pen in the right gutter writes
// margin ink, tap a sidenote number for the note. Every position change is
// written to state.json so the essay reopens where it was left.
type Reader struct {
	d       *doc.Doc
	c       *image.RGBA
	W, H    int
	refresh func(r image.Rectangle, m kit.RefreshMode)
	base    string
	store   *Store
	imgs    *imgCache

	flows  map[string]*Flow
	titles map[string]string
	stack  []Level
	last   map[string]int
	modal  Modal

	// selection (word index range within the top flow; -1 = none)
	selAnchor, selCur int
	dragging          bool
	downAt            image.Point

	// in-flight margin ink (screen coords)
	inkCur   [][2]int
	inkLast  [2]int
	inkDirty image.Rectangle
	inkFlush time.Time

	// widget receiving the current touch sequence
	activeWidget Widget
	widgetRect   image.Rectangle
	widgets      map[string]Widget

	keyDown map[int]time.Time
	swapBtn bool
}

type Level struct {
	Flow string `json:"flow"`
	Page int    `json:"page"`
}

const longPress = 550 * time.Millisecond

// gpio-keys codes for the page buttons (kit.KeyPageBack/Forward are
// device-only; the sim needs them too).
const (
	keyPageBack    = 193
	keyPageForward = 194
)

type persisted struct {
	Stack   []Level        `json:"stack"`
	Last    map[string]int `json:"last"`
	Widgets map[string]any `json:"widgets,omitempty"`
}

// NewReader lays out the main flow, restores state, and is ready to draw.
func NewReader(d *doc.Doc, c *image.RGBA, base, assets string, refresh func(image.Rectangle, kit.RefreshMode)) *Reader {
	initFaces()
	b := c.Bounds()
	rd := &Reader{
		d: d, c: c, W: b.Dx(), H: b.Dy(), refresh: refresh, base: base,
		store:   OpenStore(base, "howtounclench"),
		imgs:    &imgCache{dir: assets, m: map[string]*image.RGBA{}},
		flows:   map[string]*Flow{},
		titles:  map[string]string{},
		last:    map[string]int{},
		widgets: map[string]Widget{},
		keyDown: map[int]time.Time{},
	}
	rd.selAnchor, rd.selCur = -1, -1
	rd.indexTitles()
	rd.widgets["optionality"] = NewOptionality()
	rd.widgets["upstream"] = NewUpstream()
	rd.stack = []Level{{Flow: "main"}}
	rd.restore()
	return rd
}

// indexTitles names every sub-flow after the card that opens it.
func (rd *Reader) indexTitles() {
	rd.titles["main"] = rd.d.Title
	for _, blocks := range rd.d.Flows {
		for _, b := range blocks {
			switch b.Type {
			case doc.Detour:
				rd.titles[b.ID] = b.Title
			case doc.Carousel:
				for _, t := range b.Tabs {
					rd.titles[t.Flow] = t.Title
				}
			case doc.Deck:
				for _, c := range b.Cards {
					t := c.Title
					if c.Sub != "" {
						t = c.Sub
					}
					rd.titles[c.Flow] = t
				}
			}
		}
	}
}

// flow lays a flow out on first use.
func (rd *Reader) flow(id string) *Flow {
	if f, ok := rd.flows[id]; ok {
		return f
	}
	blocks, ok := rd.d.Flows[id]
	if !ok {
		log.Printf("reader: no flow %q", id)
		return nil
	}
	if id == "main" {
		// title page + how-to-read, then the essay
		front := []doc.Block{
			{Type: doc.H1, Runs: []doc.Run{{T: rd.d.Title}}},
			{Type: doc.Meta, Runs: []doc.Run{{T: rd.d.Byline}}},
			{Type: doc.Rule},
			{Type: doc.Meta, Runs: []doc.Run{{T: "Page with the buttons. Drag across words to highlight; tap a highlight for its note. Write with the pen in the right margin. Tap a small number for its sidenote. Tap a card to open it, and hold either button to come back."}}},
		}
		blocks = append(front, blocks...)
	}
	start := time.Now()
	f := layoutFlow(rd.d, id, blocks, rd.titles[id])
	log.Printf("layout %s: %d pages, %d words in %v", id, len(f.Pages), len(f.words), time.Since(start))
	rd.flows[id] = f
	return f
}

func (rd *Reader) top() *Level { return &rd.stack[len(rd.stack)-1] }

// ------------------------------------------------------------ persistence

func (rd *Reader) statePath() string { return filepath.Join(rd.base, "state.json") }

func (rd *Reader) restore() {
	data, err := os.ReadFile(rd.statePath())
	if err != nil {
		return
	}
	var p persisted
	if err := json.Unmarshal(data, &p); err != nil {
		log.Printf("state: corrupt, starting fresh: %v", err)
		return
	}
	if p.Last != nil {
		rd.last = p.Last
	}
	var stack []Level
	for _, l := range p.Stack {
		if _, ok := rd.d.Flows[l.Flow]; !ok {
			break
		}
		stack = append(stack, l)
	}
	if len(stack) > 0 && stack[0].Flow == "main" {
		rd.stack = stack
	}
	for id, w := range rd.widgets {
		if s, ok := p.Widgets[id]; ok {
			w.Restore(s)
		}
	}
	// clamp pages to what the layout actually produced
	for i := range rd.stack {
		l := &rd.stack[i]
		if f := rd.flow(l.Flow); f != nil {
			l.Page = kit.Clamp(l.Page, 0, len(f.Pages)-1)
		}
	}
	log.Printf("state: restored %v", rd.stack)
}

func (rd *Reader) save() {
	p := persisted{Stack: rd.stack, Last: rd.last, Widgets: map[string]any{}}
	for id, w := range rd.widgets {
		p.Widgets[id] = w.State()
	}
	data, _ := json.MarshalIndent(p, "", " ")
	writeSynced(rd.statePath(), data)
}

// ---------------------------------------------------------------- render

// Render redraws the whole screen (page + modal) and refreshes it.
func (rd *Reader) Render(mode kit.RefreshMode) {
	rd.drawPage()
	if rd.modal != nil {
		rd.modal.Render(rd)
	}
	rd.refresh(rd.c.Bounds(), mode)
}

// ------------------------------------------------------------ navigation

func (rd *Reader) descend(flow string) {
	if rd.flow(flow) == nil {
		return
	}
	t := rd.top()
	rd.last[t.Flow] = t.Page
	l := Level{Flow: flow, Page: kit.Clamp(rd.last[flow], 0, len(rd.flow(flow).Pages)-1)}
	rd.stack = append(rd.stack, l)
	rd.selAnchor = -1
	log.Printf("nav: descend -> %s [%d]", flow, l.Page)
	rd.save()
	rd.Render(kit.RefreshFull)
}

func (rd *Reader) ascend() {
	if len(rd.stack) <= 1 {
		return
	}
	t := rd.top()
	rd.last[t.Flow] = t.Page
	rd.stack = rd.stack[:len(rd.stack)-1]
	rd.selAnchor = -1
	log.Printf("nav: ascend -> %s [%d]", rd.top().Flow, rd.top().Page)
	rd.save()
	rd.Render(kit.RefreshFull)
}

func (rd *Reader) lateral(dir int) {
	t := rd.top()
	n := len(rd.flow(t.Flow).Pages)
	next := kit.Clamp(t.Page+dir, 0, n-1)
	if next == t.Page {
		return
	}
	t.Page = next
	rd.last[t.Flow] = next
	rd.selAnchor = -1
	rd.save()
	rd.Render(kit.RefreshFull)
}

// Key implements the button grammar: short press = page, long press =
// ascend. The kit delivers +code on press and -code on release.
func (rd *Reader) Key(code int) {
	if rd.modal != nil {
		return
	}
	press := code > 0
	if !press {
		code = -code
	}
	prev := code == keyPageBack
	next := code == keyPageForward
	if rd.swapBtn {
		prev, next = next, prev
	}
	if !prev && !next {
		return
	}
	if press {
		rd.keyDown[code] = time.Now()
		return
	}
	at, ok := rd.keyDown[code]
	delete(rd.keyDown, code)
	if !ok || at.IsZero() {
		return // the hold already ascended in Step
	}
	if time.Since(at) >= longPress {
		rd.ascend()
		return
	}
	if prev {
		rd.lateral(-1)
	} else {
		rd.lateral(+1)
	}
}

// Step runs once per tick: a held button ascends as soon as the hold is
// long enough, so the level changes while the finger is still down.
func (rd *Reader) Step() {
	for code, at := range rd.keyDown {
		if !at.IsZero() && time.Since(at) >= longPress {
			rd.keyDown[code] = time.Time{} // consumed; the release is a no-op
			rd.ascend()
		}
	}
}

// ---------------------------------------------------------------- touch

func (rd *Reader) widget(id string) Widget { return rd.widgets[id] }

func (rd *Reader) page() *Page {
	t := rd.top()
	return &rd.flow(t.Flow).Pages[t.Page]
}

func (rd *Reader) Touch(t kit.Touch) {
	if t.Kind == kit.TouchHover {
		return
	}
	if rd.modal != nil {
		rd.modal.Touch(rd, t)
		return
	}
	pt := image.Pt(t.X, t.Y)
	pg := rd.page()

	// a touch sequence that started on a widget stays with it
	if rd.activeWidget != nil {
		rd.forwardWidget(t)
		if t.Kind == kit.TouchUp {
			rd.activeWidget = nil
			rd.save()
		}
		return
	}
	if t.Kind == kit.TouchDown && pg.Widget != nil && pt.In(pg.Widget.R) {
		rd.activeWidget = rd.widget(pg.Widget.ID)
		rd.widgetRect = pg.Widget.R
		rd.forwardWidget(t)
		return
	}
	rd.annotateTouch(t)
}

func (rd *Reader) forwardWidget(t kit.Touch) {
	if dirty, mode, ok := rd.activeWidget.Touch(rd, t, rd.widgetRect); ok {
		rd.refresh(dirty, mode)
	}
}

// Widget is a native interactive figure living inside a page.
type Widget interface {
	Draw(c *image.RGBA, r image.Rectangle)
	// Touch handles a touch inside r; returns the region to refresh.
	Touch(rd *Reader, t kit.Touch, r image.Rectangle) (image.Rectangle, kit.RefreshMode, bool)
	State() any
	Restore(any)
}

func widgetHeight(id string) int {
	switch id {
	case "optionality":
		return optionalityH
	case "upstream":
		return upstreamH
	}
	return 200
}
