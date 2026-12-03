//go:build sim

package main

import (
	"fmt"
	"log"
	"math"
	"strings"
	"time"
)

// simPaperBook makes a book with a print edition out of the simulator's own
// sample articles (no real book's text goes into the screenshots): a few
// chapters, roman-numbered front matter, a page every ~230 words.
func simPaperBook() ArticleDef {
	def := ArticleDef{ID: "sim-paper-book", Title: "The Long Way Round", Byline: "A. Sample", Kind: "book"}
	add := func(text, kind string, level int) {
		def.Paras = append(def.Paras, text)
		def.Kinds = append(def.Kinds, kind)
		def.Levels = append(def.Levels, level)
	}
	add("This edition is a stand-in, made for the simulator from its sample articles, so the screens can be checked without anyone's real book.", "p", 0)
	add("It runs to a few chapters, which is all a page-finding screen needs.", "p", 0)
	n := 0
	for _, art := range articles {
		var body []int
		for i, p := range art.Paras {
			if art.kindOf(i) == "p" && len(strings.Fields(p)) > 20 {
				body = append(body, i)
			}
		}
		if len(body) < 3 {
			continue
		}
		n++
		def.TOC = append(def.TOC, tocEntry{Block: len(def.Paras), Title: art.Title})
		add(art.Title, "h", 2)
		for _, i := range body {
			add(art.Paras[i], "p", 0)
		}
	}
	// pages: front matter i-ii, then 1.. every ~230 words; chapters start a page
	heads := map[int]bool{}
	for _, t := range def.TOC {
		heads[t.Block] = true
	}
	roman := []string{"i", "ii"}
	page, count := 0, 0
	label := func() string {
		page++
		if page <= len(roman) {
			return roman[page-1]
		}
		return fmt.Sprint(page - len(roman))
	}
	def.Pages = append(def.Pages, printPage{Label: label(), Block: 0, Word: 0})
	for b, p := range def.Paras {
		if heads[b] && b > 0 {
			def.Pages = append(def.Pages, printPage{Label: label(), Block: b, Word: 0})
			count = 0
		}
		for w := range strings.Fields(p) {
			if count >= 110 {
				def.Pages = append(def.Pages, printPage{Label: label(), Block: b, Word: w})
				count = 0
			}
			count++
		}
	}
	return def
}

// simPaper walks reading on paper (READ-16), every screen of it.
func simPaper(a *App, pg *Pager, d *SimDisplay) {
	clock := time.Date(2026, 12, 3, 20, 30, 0, 0, time.Local)
	paperNow = func() time.Time { return clock }
	defer func() { paperNow = wallNow }()
	tap := func(x, y int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
		a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	}
	press := func(code int) {
		a.DispatchKey(KeyEvent{Code: code, Press: true})
		a.DispatchKey(KeyEvent{Code: code, Press: false})
	}
	hold := func(code int) {
		a.DispatchKey(KeyEvent{Code: code, Press: true})
		time.Sleep(longPress + 80*time.Millisecond)
		a.Tick()
		a.DispatchKey(KeyEvent{Code: code, Press: false})
	}
	t := int64(5e8)
	scribble := func(x, y, w, h int) {
		const n = 70
		for i := 0; i <= n; i++ {
			u := float64(i) / n
			cx := x + int(u*float64(w))
			cy := y + h/2 - int(0.5*float64(h)*math.Cos(u*6*math.Pi))
			kind := TouchMove
			if i == 0 {
				kind = TouchDown
			}
			t += 6000
			a.Dispatch(Touch{Kind: kind, X: cx, Y: cy, Pen: true, Pressure: 1800, T: t})
		}
		a.Dispatch(Touch{Kind: TouchUp, X: x + w, Y: y, Pen: true, T: t})
	}
	paper := func() *Paper {
		s, _ := a.top().(*Paper)
		return s
	}
	const prev, next = 193, 194

	def := simPaperBook()
	articles = append(articles, def)
	setPaperMode(a.Store, def.ID, true)
	pg.openAt(a, def, -1)
	s := paper()
	if s == nil || a.W < a.H {
		log.Printf("sim: FAIL a paper-mode book did not open on paper, on its side (%T, %dx%d)", a.top(), a.W, a.H)
		return
	}
	d.Snap("paper-clock-new")

	// the page numbers, once, against the owner's copy
	tap(1330, 932)
	d.Snap("paper-check")
	press(next)
	press(next)
	d.Snap("paper-check-shifted")
	tap(1380, 1144)
	if s.b.Shift != 2 || !s.b.Checked || s.view != pvClock {
		log.Printf("sim: FAIL the page check did not set a shift of 2 (shift %d, checked %v)", s.b.Shift, s.b.Checked)
	}
	tap(1125, 114) // Page numbers again: put it back
	tap(450, 1144) // Same as the ebook
	tap(1380, 1144)

	// start, and let time pass
	tap(1330, 522)
	clock = clock.Add(7 * time.Minute)
	a.Tick()
	d.Snap("paper-clock-running")
	before := s.x.pageAt(s.b.Guess(clock))
	press(next) // further on than it thinks
	if got := s.x.pageAt(s.b.Guess(clock)); got != before+1 {
		log.Printf("sim: FAIL › did not move the clock on a page (%d -> %d)", before, got)
	}
	if s.b.WPM == 0 {
		log.Printf("sim: FAIL a correction after 7 minutes taught no pace")
	}
	d.Snap("paper-clock-corrected")

	// find the page by its opening words
	tap(1330, 652)
	d.Snap("paper-find")
	tap(1276, 411) // 1
	tap(1424, 411) // 2
	d.Snap("paper-find-typed")
	tap(1572, 849) // Go
	if s.view != pvParas || s.x.paperLabel(s.page, s.b.Shift) != "12" {
		log.Printf("sim: FAIL typing 12 did not open page 12's paragraphs (view %d, page %s)", s.view, s.x.paperLabel(s.page, s.b.Shift))
	}
	d.Snap("paper-paras")
	tap(600, 263) // the first paragraph on it
	d.Snap("paper-para")
	notes := len(a.Store.Margins)
	scribble(1290, 520, 240, 50)
	scribble(1290, 600, 180, 50)
	if len(a.Store.Margins) != notes+2 {
		log.Printf("sim: FAIL margin writing on paper stored %d strokes, want 2", len(a.Store.Margins)-notes)
	}
	a.Render(RefreshFull)
	d.Snap("paper-para-note")
	noted := s.para
	press(next)
	d.Snap("paper-para-next")
	press(prev)
	hold(next)
	if s.view != pvClock {
		log.Printf("sim: FAIL holding a page button did not go back to the clock")
	}
	d.Snap("paper-clock-after")

	// on to the screen reader: same place, and the note beside the paragraph
	tap(1485, 114)
	if _, ok := a.top().(*Pager); !ok || pg.top().Kind != LvlArticle {
		log.Printf("sim: FAIL Read on screen did not open the book in the reader")
		return
	}
	if setNo := paperStoreFor(a.Store).Books[def.ID].Mode; setNo != "screen" {
		log.Printf("sim: FAIL Read on screen did not make the book open on screen (mode %q)", setNo)
	}
	art := pg.top().Art
	if b := art.blockAt(art.cur); b > noted+1 || b < noted-3 {
		log.Printf("sim: FAIL the screen reader opened at block %d, not near the paragraph written beside (%d)", b, noted)
	}
	d.Snap("paper-to-screen")
	// and back to paper from the document menu
	pg.docMenu(a)
	d.Snap("paper-doc-menu")
	if m, ok := a.modal.(*ListSheet); ok {
		for _, it := range m.items {
			if it.Label == "Read on paper" {
				it.OnTap()
			}
		}
	}
	if paper() == nil {
		log.Printf("sim: FAIL Read on paper in the document menu did not open paper mode")
		return
	}
	d.Snap("paper-back-on-paper")
	hold(prev) // leave: back to the desk
	if paper() != nil {
		log.Printf("sim: FAIL holding a page button on the clock did not leave paper mode")
	}
	a.SetTurn(0)
}
