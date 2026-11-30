package main

import (
	"fmt"
	"image"
	"log"
	"time"
)

// Pager implements the recursive navigation model from
// INTERACTION-PATTERNS.md §0:
//
//   - physical buttons  = lateral movement among siblings at this depth
//   - tap               = descend into the shown sibling's children
//   - long-press either button = ascend one level
//
// The top level loops (Summary → Index → Ponderings → Summary…); deeper
// levels clamp at their edges. Tap NEVER pages; buttons NEVER change depth.
// Each level remembers where you left it, so re-entering restores position.

type LevelKind int

const (
	LvlCategories LevelKind = iota // 0: Summary | Index cover | Deck cover
	LvlIndex                       // the 3 index pages
	LvlArticle                     // one article's pages (leaf)
	LvlDeck                        // the 5 pondering cards
	LvlNotebook                    // one pondering's notebook pages (leaf)
)

type Level struct {
	Kind LevelKind
	Idx  int      // sibling index at this depth
	Art  *Article // LvlArticle payload
	Pond int      // LvlNotebook payload
}

const longPress = 550 * time.Millisecond

// BtnSwap flips the physical page-button direction (config: swapbtn).
var BtnSwap bool

type Pager struct {
	levels []Level
	dash   *Dashboard
	arts   map[string]*Article // cached views: highlights/pagination persist
	last   map[string]int      // remembered sibling index per level identity
	hits   []indexHit          // tappable entries on the visible index page
	nbInk  InkLayer            // notebook ink capture
	down   map[int]time.Time   // pressed-at per key code (long-press timing)

	coverHits []coverHit  // tap targets on the visible home-stack cover
	chrome    bool        // reader: status bar + running head called up
	swipeAt   image.Point // where the finger went down (page swipe)
	swiping   bool
	attached  bool
	sess      *readSession // the sitting in progress, if a document is open
}

// readSession measures one sitting in one document, for the reading stats:
// ACTIVE seconds (a gap longer than idleCap between page turns counts as
// idleCap — you put the device down), pages turned, and the span of words
// covered.
type readSession struct {
	art     *Article
	start   time.Time
	last    time.Time
	active  time.Duration
	pages   int
	wordLo  int
	wordHi  int
	blockLo int
	blockHi int
}

const idleCap = 3 * time.Minute

func (p *Pager) startSession(a *Article, pg int) {
	lo, hi := a.wordSpan(pg)
	b := a.blockAt(pg)
	now := time.Now()
	p.sess = &readSession{art: a, start: now, last: now, wordLo: lo, wordHi: hi, blockLo: b, blockHi: b}
}

// tick accounts for the time since the last page turn and extends the span.
func (s *readSession) tick(pg int, turned bool) {
	now := time.Now()
	gap := now.Sub(s.last)
	if gap > idleCap {
		gap = idleCap
	}
	if gap > 0 {
		s.active += gap
	}
	s.last = now
	if turned {
		s.pages++
	}
	lo, hi := s.art.wordSpan(pg)
	s.wordLo, s.wordHi = min(s.wordLo, lo), max(s.wordHi, hi)
	b := s.art.blockAt(pg)
	s.blockLo, s.blockHi = min(s.blockLo, b), max(s.blockHi, b)
}

// endSession closes the sitting and queues it for the server. Called when you
// leave the document, when the device sleeps and when the app exits.
func (p *Pager) endSession(a *App) {
	s := p.sess
	if s == nil {
		return
	}
	p.sess = nil
	s.tick(s.art.cur, false)
	secs := int(s.active.Seconds())
	if secs < 10 {
		return // a glance, not a sitting
	}
	words := 0
	if s.pages > 0 {
		words = s.wordHi - s.wordLo + 1
	}
	a.Store.Event("session", s.art.def.ID, map[string]any{
		"seconds": secs, "pages": s.pages, "words": words,
		"local_day": s.start.Format("2006-01-02"), "started": s.start.UTC().Format(time.RFC3339),
		"block_from": s.blockLo, "block_to": s.blockHi,
	})
	log.Printf("pager: session %q %ds, %d pages, %d words", s.art.def.Title, secs, s.pages, words)
}

// attach wires the pager into the app's hooks (it is the only screen that
// knows which document is open).
func (p *Pager) attach(a *App) {
	p.attached = true
	a.Background = func() { p.endSession(a) }
	a.OnLayoutChange = func() { p.relayout(a) }
	a.OnDocMenu = func() { p.docMenu(a) }
}

// relayout re-flows the open document after a reader-settings change, keeping
// you on the paragraph you were reading. Cached views of other documents are
// dropped (they re-paginate when next opened).
func (p *Pager) relayout(a *App) {
	p.arts = map[string]*Article{}
	t := p.top()
	if t.Kind == LvlIndex {
		t.Idx = clamp(t.Idx, 0, len(indexPages)-1)
	}
	if t.Kind != LvlArticle {
		return
	}
	block := t.Art.blockAt(t.Idx)
	v := NewArticle(a, t.Art.def)
	p.arts[v.def.ID] = v
	if p.sess != nil && p.sess.art == t.Art {
		p.sess.art = v
	}
	t.Art = v
	t.Idx = v.pageForBlock(block)
	v.cur = t.Idx
}

// open descends into a document at the place you left it — on this device or
// any other (the store holds the newest position from the last sync).
func (p *Pager) open(a *App, art ArticleDef) {
	v, ok := p.arts[art.ID]
	if !ok {
		v = NewArticle(a, art)
		p.arts[art.ID] = v
	}
	lvl := Level{Kind: LvlArticle, Art: v}
	if pr := a.Store.Progress[art.ID]; pr != nil && !pr.Finished {
		p.last[ident(&lvl)] = v.pageForBlock(pr.Block)
	}
	a.Store.Event("open", art.ID, map[string]any{"pages": len(v.pages)})
	p.push(a, lvl)
	p.startSession(v, p.top().Idx)
}

// jump moves to the page holding a block (contents list).
func (p *Pager) jump(a *App, block int) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	t.Idx = t.Art.pageForBlock(block)
	p.turned(a, t)
	a.Render(RefreshFull)
}

// immersive: a document is open with its top chrome hidden.
func (p *Pager) immersive() bool { return p.top().Kind == LvlArticle && !p.chrome }

// TopTap handles a tap along the top edge before the status bar gets it. In
// a document the top is hidden: the first tap brings the status bar and
// running head up; with them up, the status bar opens the control center as
// everywhere else, and the running head opens the document menu.
func (p *Pager) TopTap(a *App, t Touch) bool {
	if p.top().Kind != LvlArticle || t.Y >= readerHeadH {
		return false
	}
	if !p.chrome {
		p.chrome = true
		a.Render(RefreshAuto)
		return true
	}
	if t.Y >= StatusBarH+statusTapSlop {
		p.docMenu(a)
		return true
	}
	return false // the status bar itself
}

// turned records the new position after any page change in a document.
func (p *Pager) turned(a *App, t *Level) {
	p.chrome = false // turning the page puts the chrome away
	n := len(t.Art.pages)
	p.last[ident(t)] = t.Idx
	t.Art.cur = t.Idx
	if p.sess != nil {
		p.sess.tick(t.Idx, true)
	}
	done := t.Idx == n-1 && n > 1
	a.Store.SetProgress(t.Art.def.ID, t.Art.blockAt(t.Idx), t.Art.pct(t.Idx), done)
	if done {
		a.Store.Event("finish", t.Art.def.ID, map[string]any{"pages": n})
	}
}

// docMenu is the sheet behind a tap on the running head.
func (p *Pager) docMenu(a *App) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	def := t.Art.def
	items := []sheetItem{
		{Label: "Back to the queue", Sub: "or hold a page button", OnTap: func() {
			a.modal = nil
			p.ascend(a)
		}},
		{Label: "Reading layout", Sub: "font · size · spacing · margins", OnTap: func() { a.ShowModal(NewLayoutPanel(a)) }},
	}
	if len(def.TOC) > 0 {
		items = append(items, sheetItem{Label: "Contents", Sub: fmt.Sprintf("%d sections", len(def.TOC)), OnTap: func() {
			var toc []sheetItem
			for _, e := range def.TOC {
				e := e
				pg := t.Art.pageForBlock(e.Block)
				toc = append(toc, sheetItem{Label: e.Title, Sub: fmt.Sprintf("p. %d", pg+1), OnTap: func() {
					a.modal = nil
					p.jump(a, e.Block)
				}})
			}
			a.ShowModal(NewListSheet(a, "Contents", toc))
		}})
	}
	if pr := a.Store.Progress[def.ID]; pr == nil || !pr.Finished {
		items = append(items, sheetItem{Label: "Mark as finished", OnTap: func() {
			a.Store.SetProgress(def.ID, t.Art.blockAt(t.Idx), t.Art.pct(t.Idx), true)
			a.Store.Event("finish", def.ID, map[string]any{"manual": true})
			a.modal = nil
			p.leaveDoc(a)
		}})
	}
	items = append(items, sheetItem{Label: "Archive", Sub: "remove from the queue", OnTap: func() {
		a.Store.Archive(def.ID)
		a.modal = nil
		p.leaveDoc(a)
		a.StartSync(false)
	}})
	a.ShowModal(NewListSheet(a, def.Title, items))
}

// leaveDoc goes back up to the index after a document was finished/archived,
// with the index rebuilt for its new state.
func (p *Pager) leaveDoc(a *App) {
	p.endSession(a)
	if len(p.levels) > 1 {
		p.levels = p.levels[:len(p.levels)-1]
	}
	kept := articles[:0]
	for _, d := range articles {
		if pr := a.Store.Progress[d.ID]; pr != nil && pr.Archived {
			continue
		}
		kept = append(kept, d)
	}
	articles = kept
	rebuildIndex(a.Store)
	if t := p.top(); t.Kind == LvlIndex {
		t.Idx = clamp(t.Idx, 0, len(indexPages)-1)
	}
	a.Render(RefreshFull)
}

// atIndex: the library is on screen (so a sync that changed it should repaint).
func (a *App) atIndex() bool {
	p, ok := a.top().(*Pager)
	if !ok {
		return false
	}
	k := p.top().Kind
	return k == LvlIndex || k == LvlCategories
}

func NewPager() *Pager {
	return &Pager{
		levels: []Level{{Kind: LvlCategories}},
		dash:   NewDashboard(),
		arts:   map[string]*Article{},
		last:   map[string]int{},
		down:   map[int]time.Time{},
	}
}

func (p *Pager) top() *Level { return &p.levels[len(p.levels)-1] }

// count returns how many siblings the level has.
func (p *Pager) count(l *Level) int {
	switch l.Kind {
	case LvlCategories:
		return 3
	case LvlIndex:
		return len(indexPages)
	case LvlArticle:
		return len(l.Art.pages)
	case LvlDeck:
		return len(ponderings)
	case LvlNotebook:
		return notebookPages(l.Pond)
	}
	return 1
}

// ident names a level for position persistence.
func ident(l *Level) string {
	switch l.Kind {
	case LvlIndex:
		return "index"
	case LvlArticle:
		return "article:" + l.Art.def.ID
	case LvlDeck:
		return "deck"
	case LvlNotebook:
		return fmt.Sprintf("notebook:%d", l.Pond)
	}
	return "categories"
}

// ------------------------------------------------------------- rendering

// contentRect is the region between status bar and chrome strip.
func contentRect(a *App) image.Rectangle {
	return image.Rect(0, StatusBarH, a.W, a.H-ChromeH)
}

func (p *Pager) Render(a *App) {
	if !p.attached {
		p.attach(a)
	}
	t := p.top()
	switch t.Kind {
	case LvlCategories:
		switch t.Idx {
		case 0:
			p.dash.Render(a)
		case 1:
			DrawStatusBar(a)
			r := contentRect(a).Inset(34)
			p.hits = nil
			p.coverHits = RenderQueueCover(a, p, r)
			DrawCoverFrame(a, r)
		case 2:
			DrawStatusBar(a)
			r := contentRect(a).Inset(34)
			RenderDeckCover(a, r.Inset(10))
			DrawCoverFrame(a, r)
		}
	case LvlIndex:
		DrawStatusBar(a)
		p.hits = RenderIndexPage(a, t.Idx, contentRect(a).Inset(8))
	case LvlArticle:
		t.Art.cur = t.Idx
		t.Art.chrome = p.chrome
		t.Art.Render(a)
		t.Art.drawFoot(a)
		return // a document draws its own, much quieter, footer
	case LvlDeck:
		RenderDeckCard(a, t.Idx)
		p.foldMark(a)
	case LvlNotebook:
		RenderNotebookPage(a, t.Pond, t.Idx)
		p.armNotebookInk(a)
	}
	p.drawChrome(a)
}

// foldMark draws just the clipped-corner "openable" affordance (used on
// deck cards, which are full-bleed but still covers for their notebooks).
func (p *Pager) foldMark(a *App) {
	c := a.D.Canvas()
	sz := 44
	tr := image.Pt(a.W-6, StatusBarH+6)
	fillTriangle(c, tr, image.Pt(tr.X-sz, tr.Y), image.Pt(tr.X, tr.Y+sz), 255)
	Line(c, tr.X-sz, tr.Y+1, tr.X-1, tr.Y+sz, 2, 60)
	Line(c, tr.X-sz, tr.Y+1, tr.X-sz+10, tr.Y+sz-10, 1, 160)
}

func (p *Pager) armNotebookInk(a *App) {
	t := p.top()
	top := StatusBarH
	if t.Idx > 0 {
		top = StatusBarH + headImgs[t.Pond].Bounds().Dy() + 8
	}
	pond, pg := t.Pond, t.Idx
	p.nbInk = InkLayer{
		Area: image.Rect(12, top, a.W-12, a.H-ChromeH-6),
		Commit: func(stroke [][2]int) {
			a.Store.AddPonderInk(PonderInk{Pondering: pond, Page: pg, Stroke: stroke})
		},
		Erase: func(x, y int) bool {
			hit := false
			for _, pi := range a.Store.PonderInkFor(pond, pg) {
				for _, pt := range pi.Stroke {
					if abs(pt[0]-x) <= 30 && abs(pt[1]-y) <= 30 {
						a.Store.DeletePonderInk(pi.ID)
						hit = true
						break
					}
				}
			}
			return hit
		},
	}
}

func (p *Pager) drawChrome(a *App) {
	rows := make([]ChromeRow, len(p.levels))
	for i := range p.levels {
		l := &p.levels[i]
		rows[i] = ChromeRow{Count: p.count(l), Idx: l.Idx, Wraps: l.Kind == LvlCategories}
	}
	DrawPagerChrome(a, rows, p.hint())
	// depth escape hint, bottom-left, only once we're below the surface
	if len(p.levels) > 1 {
		DrawTracked(a.D.Canvas(), Small, "HOLD — UP", 40, a.H-40, 150, 2)
	}
}

// hint is the small-caps line under the dot ladder: only covers get one.
func (p *Pager) hint() string {
	t := p.top()
	switch t.Kind {
	case LvlCategories:
		switch t.Idx {
		case 1:
			return "tap continue, or open the queue"
		case 2:
			return "tap to open · five threads"
		}
	case LvlIndex:
		return "tap an article to read"
	case LvlDeck:
		return fmt.Sprintf("tap for the notebook · %d note pages", len(ponderings[t.Idx].Prompts))
	}
	return ""
}

// ------------------------------------------------------------ navigation

func (p *Pager) push(a *App, l Level) {
	p.pushQuiet(l)
	a.Render(RefreshFull)
}

// pushQuiet descends a level without painting it — for passing through a
// level on the way somewhere else (the cover's "continue reading" goes
// through the queue so that going back up lands there, but must not flash it).
func (p *Pager) pushQuiet(l Level) {
	if v, ok := p.last[ident(&l)]; ok {
		l.Idx = clamp(v, 0, p.count(&l)-1)
	}
	p.levels = append(p.levels, l)
	log.Printf("pager: descend -> %s [%d]", ident(&l), l.Idx)
}

func (p *Pager) ascend(a *App) {
	if len(p.levels) <= 1 {
		log.Printf("pager: ascend at surface (no-op)")
		return
	}
	t := p.top()
	p.last[ident(t)] = t.Idx
	p.chrome = false
	if t.Kind == LvlArticle {
		p.endSession(a)
		rebuildIndex(a.Store) // its status line (and maybe its filter bucket) changed
	}
	p.levels = p.levels[:len(p.levels)-1]
	if nt := p.top(); nt.Kind == LvlIndex {
		nt.Idx = clamp(nt.Idx, 0, len(indexPages)-1)
	}
	log.Printf("pager: ascend -> %s [%d]", ident(p.top()), p.top().Idx)
	a.Render(RefreshFull)
}

func (p *Pager) lateral(a *App, dir int) {
	t := p.top()
	n := p.count(t)
	next := t.Idx + dir
	if t.Kind == LvlCategories {
		next = (next + n) % n // the surface loops
	} else {
		next = clamp(next, 0, n-1) // inner levels clamp at their edges
	}
	if next == t.Idx {
		return
	}
	t.Idx = next
	p.last[ident(t)] = next
	if t.Kind == LvlArticle {
		p.turned(a, t)
	}
	a.Render(RefreshFull)
}

// Key implements the button grammar: short press = lateral, long press =
// ascend. Long-press is a timing check on release — the buttons are
// exclusively grabbed and deliver both edges (FIELD-NOTES §2).
func (p *Pager) Key(a *App, e KeyEvent) {
	prev := e.Code == 193 || e.Code == 104
	next := e.Code == 194 || e.Code == 109
	if BtnSwap != buttonsFlipped(a.D.Turn()) {
		prev, next = next, prev
	}
	if !prev && !next {
		return
	}
	if e.Press {
		p.down[e.Code] = time.Now()
		return
	}
	held := time.Duration(0)
	if at, ok := p.down[e.Code]; ok {
		held = time.Since(at)
		delete(p.down, e.Code)
	}
	if held >= longPress {
		p.ascend(a)
		return
	}
	if prev {
		p.lateral(a, -1)
	} else {
		p.lateral(a, +1)
	}
}

func (p *Pager) Touch(a *App, t Touch) {
	top := p.top()

	// A finger swipe sideways turns the page, like the page buttons: left to
	// go on, right to go back. Fingers only — the pen writes, and a
	// side-button stroke is a highlight or a margin push.
	if !t.Pen && !t.Button && !t.Eraser {
		switch t.Kind {
		case TouchDown:
			p.swipeAt, p.swiping = image.Pt(t.X, t.Y), true
		case TouchUp:
			if p.swiping {
				p.swiping = false
				dx, dy := t.X-p.swipeAt.X, t.Y-p.swipeAt.Y
				if abs(dx) >= 110 && abs(dx) > 2*abs(dy) {
					if dx < 0 {
						p.lateral(a, +1)
					} else {
						p.lateral(a, -1)
					}
					return // not a tap
				}
			}
		}
	} else {
		p.swiping = false
	}

	switch top.Kind {
	case LvlCategories:
		switch top.Idx {
		case 0:
			p.dash.Touch(a, t)
		case 1:
			if t.Kind == TouchUp {
				for _, h := range p.coverHits {
					if image.Pt(t.X, t.Y).In(h.R) {
						h.Act()
						return
					}
				}
				p.push(a, Level{Kind: LvlIndex}) // anywhere else on the card opens the queue
			}
		case 2:
			if t.Kind == TouchUp {
				p.push(a, Level{Kind: LvlDeck})
			}
		}
	case LvlIndex:
		if t.Kind != TouchUp {
			return
		}
		for _, ch := range indexChips {
			if image.Pt(t.X, t.Y).In(ch.R) {
				ch.Set()
				rebuildIndex(a.Store)
				top.Idx = 0
				p.last["index"] = 0
				a.Render(RefreshAuto)
				return
			}
		}
		for _, h := range p.hits {
			if image.Pt(t.X, t.Y).In(h.R) {
				p.open(a, articles[h.Art])
				return
			}
		}
	case LvlArticle:
		top.Art.Touch(a, t)
		top.Idx = top.Art.cur // keep level index honest if anything moves it
	case LvlDeck:
		if t.Kind == TouchUp {
			p.push(a, Level{Kind: LvlNotebook, Pond: top.Idx})
		}
	case LvlNotebook:
		p.nbInk.Touch(a, t)
	}
}
