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
	t := p.top()
	switch t.Kind {
	case LvlCategories:
		switch t.Idx {
		case 0:
			p.dash.Render(a)
		case 1:
			DrawStatusBar(a)
			r := contentRect(a).Inset(34)
			p.hits = RenderIndexPage(a, p.last["index"], r.Inset(26))
			p.hits = nil // cover: entries are not individually tappable yet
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
		t.Art.Render(a)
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
			return "tap to open · three pages"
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
	if v, ok := p.last[ident(&l)]; ok {
		l.Idx = clamp(v, 0, p.count(&l)-1)
	}
	p.levels = append(p.levels, l)
	log.Printf("pager: descend -> %s [%d]", ident(&l), l.Idx)
	a.Render(RefreshFull)
}

func (p *Pager) ascend(a *App) {
	if len(p.levels) <= 1 {
		log.Printf("pager: ascend at surface (no-op)")
		return
	}
	t := p.top()
	p.last[ident(t)] = t.Idx
	p.levels = p.levels[:len(p.levels)-1]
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
	if t.Kind == LvlArticle && next == n-1 && n > 1 {
		a.Store.Event("finish", t.Art.def.ID, map[string]any{"pages": n})
	}
	a.Render(RefreshFull)
}

// Key implements the button grammar: short press = lateral, long press =
// ascend. Long-press is a timing check on release — the buttons are
// exclusively grabbed and deliver both edges (FIELD-NOTES §2).
func (p *Pager) Key(a *App, e KeyEvent) {
	prev := e.Code == 193 || e.Code == 104
	next := e.Code == 194 || e.Code == 109
	if BtnSwap {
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
	switch top.Kind {
	case LvlCategories:
		switch top.Idx {
		case 0:
			p.dash.Touch(a, t)
		case 1:
			if t.Kind == TouchUp {
				p.push(a, Level{Kind: LvlIndex})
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
		for _, h := range p.hits {
			if image.Pt(t.X, t.Y).In(h.R) {
				art := articles[h.Art]
				v, ok := p.arts[art.ID]
				if !ok {
					v = NewArticle(a, art)
					p.arts[art.ID] = v
				}
				a.Store.Event("open", art.ID, map[string]any{"pages": len(v.pages)})
				p.push(a, Level{Kind: LvlArticle, Art: v})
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
