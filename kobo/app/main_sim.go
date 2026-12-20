//go:build sim

package main

import (
	"bytes"
	"fmt"
	"image"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Simulator: runs the real app logic against a PNG display and a scripted
// scenario, so screens and interactions can be verified off-device. This
// scenario walks the full recursive-pager model: surface loop, descend into
// the index, read + annotate an article, surface again, then the pondering
// deck and a notebook.

func main() {
	out := "simout"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	if out == "note" { // ll-sim note scratchpad.json OUT.png: the whole note as one picture
		renderNoteFile(os.Args[2:])
		return
	}
	if out == "battery" { // ll-sim battery OUTDIR: just the Battery page, its states
		batterySim(os.Args[2])
		return
	}
	if out == "inkbench" { // ll-sim inkbench TRACE OUT.png: see inkbench_sim.go
		inkBench(os.Args[2:])
		return
	}
	InitFonts()
	d := NewSimDisplay(out, 1264, 1680) // Libra panel
	os.RemoveAll(out + "/data")
	store := OpenStore(out + "/data")
	// KOBO_LIBRARY=<data dir> renders a real synced library (a copy of the
	// device's data/ dir, or one filled by the sync test) instead of the mocks.
	LoadReaderSettings(out + "/data")
	LoadFooter(out + "/data")
	// the lookup card's dictionary (<app>/dict) and a canned Wikipedia
	os.RemoveAll(out + "/dict")
	if err := simDictionary(out + "/dict/dicthtml-sim.zip"); err != nil {
		log.Printf("sim: FAIL writing the sim dictionary: %v", err)
	}
	wikiFetch = simWikipedia
	if lib := os.Getenv("KOBO_LIBRARY"); lib != "" {
		LoadLibrary(lib, store)
	}
	if os.Getenv("KOBO_LIBRARY") == "" {
		simFeed()
		habit = simHabit(time.Now()) // STAT-01: the reading band and the Stats screen
	}
	if os.Getenv("KOBO_LIBRARY") == "" && len(articles) > 0 && len(articles[0].Paras) > 2 {
		// a note reference, as the server pairs them: the sixth word of the
		// second paragraph carries the number, the note is a paragraph at the end
		d0 := &articles[0]
		ws := strings.Fields(d0.Paras[1])
		if len(ws) > 6 {
			at := len([]rune(ws[5]))
			ws[5] += "1"
			d0.Paras[1] = strings.Join(ws, " ")
			d0.Paras = append(d0.Paras, "1. H. Whitmore, in conversation; the figure is the author's own estimate, made for the simulator.")
			d0.Refs = map[int][][4]int{1: {{5, at, 1, len(d0.Paras) - 1}}}
		}
	}
	a := NewApp(d, store)
	a.stack = append(a.stack, NewPager())
	a.Render(RefreshFull)

	pg := a.stack[0].(*Pager)
	mid := func(r image.Rectangle) (int, int) { return (r.Min.X + r.Max.X) / 2, (r.Min.Y + r.Max.Y) / 2 }
	// door i on the desk: length, type, threads, source, everything, web, (review)
	door := func(i int) int {
		n := 6
		if len(pruneList(store)) > 0 {
			n = 7
		}
		return len(pg.coverHits) - n + i
	}
	tap := func(x, y int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
		a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	}
	drag := func(x0, y0, x1, y1, steps int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x0, Y: y0})
		for i := 1; i <= steps; i++ {
			a.Dispatch(Touch{Kind: TouchMove, X: x0 + (x1-x0)*i/steps, Y: y0 + (y1-y0)*i/steps})
		}
		a.Dispatch(Touch{Kind: TouchUp, X: x1, Y: y1})
	}
	// scribble: a small zigzag "handwriting" gesture around (x, y)
	// It is written as a hand would: samples a few pixels apart with the
	// time and the pressure of each, light at both ends, heavier on the
	// downstrokes and slower in the turns, so the line has its widths.
	simT := int64(1e6)
	scribble := func(x, y, w, h int) {
		const n = 90
		at := func(i int) (int, int) {
			u := float64(i) / n
			return x + int(u*float64(w)+0.12*float64(h)*math.Sin(u*4*2*math.Pi)), y + h/2 - int(0.5*float64(h)*math.Cos(u*4*2*math.Pi))
		}
		px, py := at(0)
		for i := 0; i <= n; i++ {
			cx, cy := at(i)
			u := float64(i) / n
			p := 1500 + 1300*float64(cy-py)/math.Max(1, math.Hypot(float64(cx-px), float64(cy-py))) // down is heavy
			p *= math.Min(1, math.Min(u, 1-u)*12+0.08)                                              // the pen lands and lifts
			simT += 6000
			kind := TouchMove
			if i == 0 {
				kind = TouchDown
			}
			a.Dispatch(Touch{Kind: kind, X: cx, Y: cy, Pen: true, Pressure: int(math.Max(40, p)), T: simT})
			px, py = cx, cy
		}
		a.Dispatch(Touch{Kind: TouchUp, X: px, Y: py, Pen: true, T: simT})
		simT += 400000
	}
	press := func(code int) { // short press
		a.DispatchKey(KeyEvent{Code: code, Press: true})
		a.DispatchKey(KeyEvent{Code: code, Press: false})
	}
	hold := func(code int) { // long press = ascend, while the button is still down
		depth := len(pg.levels)
		a.DispatchKey(KeyEvent{Code: code, Press: true})
		time.Sleep(longPress + 80*time.Millisecond)
		a.Tick()
		if len(pg.levels) != max(depth-1, 1) {
			log.Printf("sim: FAIL a held page button did not go up before it was released (depth %d -> %d)", depth, len(pg.levels))
		}
		a.DispatchKey(KeyEvent{Code: code, Press: false})
		if len(pg.levels) != max(depth-1, 1) {
			log.Printf("sim: FAIL releasing a held page button acted a second time")
		}
	}
	const prevBtn, nextBtn = 193, 194

	// toReading goes on through Today's pages to the queue's cover
	toReading := func() {
		for i := 0; i < 20 && pg.top().Idx == 0; i++ {
			press(nextBtn)
		}
	}

	// ---- the surface loop: Today's pages, then the queue, wrapping at the ends
	d.Snap("summary")
	pairs := 0
	for _, page := range pg.dash.laid {
		for _, row := range page {
			if row.Full < 0 {
				pairs++
			}
		}
	}
	if pairs == 0 {
		log.Printf("sim: FAIL no two short cards shared a row")
	}
	if pg.dash.pages < 2 {
		log.Printf("sim: FAIL the sample feed should need more than one Today page (%d)", pg.dash.pages)
	}
	for i := 1; i < pg.dash.pages; i++ {
		press(nextBtn)
		d.Snap(fmt.Sprintf("summary-p%d", i+1))
		if pg.top().Idx != 0 || pg.dash.page != i {
			log.Printf("sim: FAIL next on Today did not go to its page %d", i+1)
		}
	}
	shown := 0
	for _, c := range feed {
		if !c.Gone {
			shown++
		}
	}
	if pg.dash.pages > 0 && shown < 5 {
		log.Printf("sim: FAIL only %d cards in the sample feed", shown)
	}
	press(nextBtn)
	d.Snap("index-cover")
	if pg.top().Idx != 1 {
		log.Printf("sim: FAIL the last Today page did not go on to the queue")
	}
	press(prevBtn) // back from the queue lands on Today's last page
	if pg.top().Idx != 0 || pg.dash.page != pg.dash.pages-1 {
		log.Printf("sim: FAIL back from the queue went to Today page %d of %d", pg.dash.page+1, pg.dash.pages)
	}
	press(nextBtn)
	press(nextBtn) // wraps back to the summary
	d.Snap("summary-wrapped")
	if pg.top().Idx != 0 || pg.dash.page != 0 {
		log.Printf("sim: FAIL wrapping round did not land on Today's first page")
	}
	// ---- reading stats (STAT-01 … STAT-04): the band on Today opens them
	if len(pg.dash.hits) == 0 || pg.dash.hits[0].Card != "" {
		log.Printf("sim: FAIL the reading band is not the first thing on Today")
	} else {
		x, y := mid(pg.dash.hits[0].R)
		tap(x, y)
		if pg.top().Kind != LvlStats {
			log.Printf("sim: FAIL tapping the reading band did not open the stats")
		}
		d.Snap("stats")
		press(nextBtn)
		d.Snap("stats-p2")
		if pg.top().Idx != 1 {
			log.Printf("sim: FAIL next on the stats did not go to its second page")
		}
		press(prevBtn)
		for _, k := range []int{1, 3} { // turned on its side: the stats must fit (a crash on 2026-12-03)
			a.SetTurn(k)
			fwd, back := nextBtn, prevBtn
			if k == 3 { // the buttons swap with the device turned the other way
				fwd, back = back, fwd
			}
			d.Snap(fmt.Sprintf("stats-landscape-%d", k))
			press(fwd)
			d.Snap(fmt.Sprintf("stats-landscape-%d-p2", k))
			if pg.top().Kind != LvlStats || pg.top().Idx != 1 {
				log.Printf("sim: FAIL turned %d, next on the stats did not reach its second page", k)
			}
			press(back)
		}
		a.SetTurn(0)
		goal := currentHabit(time.Now()).Goal
		if len(pg.coverHits) >= 2 {
			x, y := mid(pg.coverHits[1].R) // the goal's +
			tap(x, y)
			if g := currentHabit(time.Now()).Goal; g != goal+5 {
				log.Printf("sim: FAIL + on the goal went from %d to %d", goal, g)
			}
			x, y = mid(pg.coverHits[0].R)
			tap(x, y)
			if g := currentHabit(time.Now()).Goal; g != goal {
				log.Printf("sim: FAIL - on the goal went back to %d, not %d", g, goal)
			}
		} else {
			log.Printf("sim: FAIL the stats screen has no goal buttons")
		}
		// a sitting that ends here moves the numbers before any sync
		before := currentHabit(time.Now())
		habitSitting(time.Now().Format("2006-01-02"), 9*60, 2100)
		after := currentHabit(time.Now())
		if after.Today.Minutes != before.Today.Minutes+9 || !after.Today.GoalMet || !after.TodayCounts || after.Streak < before.Streak {
			log.Printf("sim: FAIL a local sitting did not reach today: %+v -> %+v", before.Today, after.Today)
		}
		a.Render(RefreshFull)
		d.Snap("stats-goal-done")
		press(prevBtn) // back on the only page leaves it
		if pg.top().Kind != LvlCategories {
			log.Printf("sim: FAIL back did not leave the stats")
		}
		d.Snap("summary-goal-done")
		saved, savedLocal := habit, habitLocal
		habit, habitLocal = nil, nil
		a.Render(RefreshFull)
		d.Snap("summary-stats-empty")
		x, y = mid(pg.dash.hits[0].R)
		tap(x, y)
		d.Snap("stats-empty")
		press(prevBtn)
		habit, habitLocal = saved, savedLocal
		pg.dash.page = 0
		a.Render(RefreshFull)
	}
	// a quiet day: two cards, one page, nothing about more
	full := feed
	feed = full[:2:2]
	a.Render(RefreshFull)
	d.Snap("summary-few")
	if pg.dash.pages != 1 {
		log.Printf("sim: FAIL two cards took %d pages", pg.dash.pages)
	}
	for _, row := range pg.dash.laid[0] {
		if row.Full < 0 {
			log.Printf("sim: FAIL a quiet day was packed into columns")
		}
	}
	// a heavy day: fifteen cards, packed
	feed = simBusyFeed(full)
	pg.dash.page = 0
	a.Render(RefreshFull)
	for i := 0; i < pg.dash.pages; i++ {
		if i > 0 {
			press(nextBtn)
		}
		d.Snap(fmt.Sprintf("summary-busy-p%d", i+1))
	}
	placed := 0
	for _, page := range pg.dash.laid {
		for _, row := range page {
			placed += len(row.cards())
		}
	}
	if placed != len(feed) {
		log.Printf("sim: FAIL the busy day placed %d of %d cards", placed, len(feed))
	}
	// ---- a reading habit, a quote to answer, a chapter to start (FEED-06, FEED-09)
	feed = simHabitFeed()
	pg.dash.page = 0
	a.Render(RefreshFull)
	d.Snap("summary-habit")
	hitsOf := func(id string) []cardHit {
		var out []cardHit
		for _, h := range pg.dash.hits {
			if h.Card == id {
				out = append(out, h)
			}
		}
		return out
	}
	if n := len(hitsOf("h2")); n != 3 { // dismiss, open, write
		log.Printf("sim: FAIL the quote with a question offers %d controls, not 3", n)
	}
	if hs := hitsOf("h3"); len(hs) == 2 {
		remembered := map[string]int{}
		for k, v := range pg.last {
			remembered[k] = v
		}
		tap(mid(hs[1].R)) // the chapter card's body
		t := pg.top()
		if t.Kind != LvlArticle || t.Idx != t.Art.pageForBlock(6) {
			log.Printf("sim: FAIL the chapter card did not open at its block (page %d)", t.Idx)
		}
		d.Snap("card-opened-at-block")
		pg.levels = pg.levels[:1]
		pg.levels[0].Idx = 0
		pg.last = remembered // later steps expect the sample document where they left it
	} else {
		log.Printf("sim: FAIL the chapter card has %d hits", len(hs))
	}
	feed = full
	pg.dash.page = 0
	a.Render(RefreshFull)

	// ---- descend into the index, page through the three categories
	toReading()
	tap(mid(pg.coverHits[door(4)].R)) // the desk's "Everything" door
	d.Snap("index-p1")
	if len(indexChips) == 8 { // four states, then the orders from the right: longest, shortest, oldest, newest
		tap(mid(indexChips[5].R))
		d.Snap("index-shortest")
		if a, b := articles[pg.hits[0].Art].Mins, articles[pg.hits[len(pg.hits)-1].Art].Mins; a > b {
			log.Printf("sim: FAIL shortest-first list starts with %d min and ends with %d", a, b)
		}
		tap(mid(indexChips[7].R))
	} else {
		log.Printf("sim: FAIL the list's sort line is missing (%d chips)", len(indexChips))
	}
	press(nextBtn)
	d.Snap("index-p2")
	press(nextBtn)
	d.Snap("index-p3")
	for n := 0; pg.top().Idx > 0; n++ { // back to the first page (one more "back" would leave the list)
		if n > 20 || pg.top().Kind != LvlIndex {
			log.Printf("sim: FAIL could not page back to the first list page (page %d)", pg.top().Idx)
			break
		}
		press(prevBtn)
	}

	// ---- open the first article, read, annotate
	tap(mid(pg.hits[0].R)) // first document in the list
	d.Snap("article-p1")

	// a word carrying a note number: a tap shows the note
	{
		art := pg.top().Art
		found := false
		for i := range art.pages[art.cur].words {
			if w := &art.pages[art.cur].words[i]; w.RefLen > 0 {
				found = true
				tap(mid(w.R))
				break
			}
		}
		if fs, ok := a.modal.(*FootSheet); !found || !ok || !strings.Contains(fs.text, "Whitmore") || strings.HasPrefix(fs.text, "1.") {
			log.Printf("sim: FAIL tapping a note number did not show its note (found=%v)", found)
		}
		d.Snap("footnote")
		// to the notes and back: the button is on every page there, the place
		// in the text is not moved, and the note's own number leads back too
		if fs, ok := a.modal.(*FootSheet); ok && fs.jump != nil {
			home := art.cur
			before := store.Progress[art.def.ID]
			var b0 int
			if before != nil {
				b0 = before.Block
			}
			for _, b := range fs.btns {
				if b.Label == "go to notes" {
					tap(mid(b.R))
				}
			}
			if art.cur == home || art.retBtn.Empty() {
				log.Printf("sim: FAIL going to the notes left no way back (page %d -> %d)", home, art.cur)
			}
			if p := store.Progress[art.def.ID]; p != nil && p.Block != b0 {
				log.Printf("sim: FAIL visiting a note moved the reading position (%d -> %d)", b0, p.Block)
			}
			d.Snap("footnote-at-notes")
			away := art.cur
			tap(mid(art.retBtn))
			if art.cur != home || !art.retBtn.Empty() {
				log.Printf("sim: FAIL the back button did not return to the page (%d, want %d)", art.cur, home)
			}
			// again, this time back by tapping the note's own number
			pg.goToNote(a, len(art.def.Paras)-1)
			if art.cur != away {
				log.Printf("sim: FAIL second visit landed on page %d, not %d", art.cur, away)
			}
			for i := range art.pages[art.cur].words {
				if w := &art.pages[art.cur].words[i]; w.Para == len(art.def.Paras)-1 {
					// (straight to the page: at the very top of the screen a tap
					// belongs to the reader's chrome)
					x, y := mid(w.R)
					art.Touch(a, Touch{Kind: TouchDown, X: x, Y: y})
					art.Touch(a, Touch{Kind: TouchUp, X: x, Y: y})
					break
				}
			}
			if art.cur != home || pg.ret != nil {
				log.Printf("sim: FAIL the note's number did not lead back (page %d, want %d)", art.cur, home)
			}
		} else {
			a.CloseModal()
		}
	}
	// the reader hides its chrome: a tap on the top edge brings the status
	// bar and running head up, a second tap on the running head opens the
	// document menu -> reading layout -> bigger text, then back to the default
	tap(900, 30)
	d.Snap("reader-chrome")
	tap(900, 110)
	d.Snap("doc-menu")
	if ls, ok := a.modal.(*ListSheet); ok {
		r := ls.btns[2].R // [0] close, [1] back to the queue, [2] reading layout
		tap(r.Min.X+60, r.Min.Y+40)
	}
	d.Snap("layout-panel")
	if lp, ok := a.modal.(*LayoutPanel); ok {
		plus, minus, done := lp.btns[5].R, lp.btns[4].R, lp.btns[0].R
		tap(plus.Min.X+40, plus.Min.Y+40)
		tap(plus.Min.X+40, plus.Min.Y+40)
		d.Snap("layout-bigger")
		tap(minus.Min.X+40, minus.Min.Y+40)
		tap(minus.Min.X+40, minus.Min.Y+40)
		// bionic reading on: the sample shows it, then the page does; the
		// words (and so every anchor) are the same ones, only drawn bolder
		allWords := func() (n int) {
			for _, p := range pg.top().Art.pages {
				n += len(p.words)
			}
			return n
		}
		wordsBefore := allWords()
		if on := lp.btns[11].R; lp.btns[11].Label == "On" {
			tap(on.Min.X+40, on.Min.Y+40)
		} else {
			log.Printf("sim: FAIL the layout panel has no bionic On button")
		}
		d.Snap("layout-bionic")
		if !RS.Bionic {
			log.Printf("sim: FAIL bionic reading did not switch on")
		}
		tap(done.Min.X+40, done.Min.Y+30)
		d.Snap("reader-bionic")
		if n := allWords(); n != wordsBefore {
			log.Printf("sim: FAIL bionic reading changed the word count %d -> %d", wordsBefore, n)
		}
		rs := RS
		rs.Bionic = false
		setReader(rs)
		a.OnLayoutChange()
		a.Render(RefreshAuto)
	}
	press(nextBtn)
	d.Snap("article-p2")
	if n := threadsFor(articles[0].ID); len(n) > 0 { // an agent's note on this document
		showAgentNote(a, n[0])
		d.Snap("agent-note")
		a.CloseModal()
	}
	press(prevBtn)

	// drag-select words -> colour popover -> highlight
	// side button + drag on the text highlights at once; a tap on the
	// highlight then opens the colour / note menu for it
	a.Dispatch(Touch{Kind: TouchDown, X: 100, Y: 520, Button: true, Pen: true})
	a.Dispatch(Touch{Kind: TouchMove, X: 450, Y: 525, Button: true, Pen: true})
	a.Dispatch(Touch{Kind: TouchUp, X: 800, Y: 530, Button: true, Pen: true})
	// side button + tap on the highlight opens its note
	if n := len(store.Highlights); n > 0 {
		if w := pg.top().Art.pageWordIndex()[store.Highlights[n-1].Start]; w != nil {
			x, y := mid(w.R)
			a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y, Button: true, Pen: true})
			a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y, Button: true, Pen: true})
		}
	}
	d.Snap("note-empty")
	if nv, ok := a.modal.(*NoteView); ok { // the note for that highlight: colour, keys, a swiped word, close
		tap(mid(nv.swatches[1]))
		for _, b := range nv.btns {
			if b.Label == "keys" {
				tap(mid(b.R))
			}
		}
		nv.add("This is the first paragraph of a longer note, written to see how it sets.\nAnd a second one.")
		a.Render(RefreshAuto)
		// the pen writes under the text; what is typed next follows the handwriting
		scribble(nv.body.Min.X+60, nv.endY+30, 420, 70)
		scribble(nv.body.Min.X+540, nv.endY+10, 200, 60)
		for _, b := range nv.btns {
			if b.Label == "." {
				nv.add("so this")
				tap(mid(b.R))
			}
		}
		if nv.keys != nil {
			cen, _ := nv.keys.centres()
			var pts [][2]int
			for _, ch := range "paper" {
				pts = append(pts, [2]int{int(cen[byte(ch)].x), int(cen[byte(ch)].y)})
			}
			a.Dispatch(Touch{Kind: TouchDown, X: pts[0][0], Y: pts[0][1]})
			for i := 1; i < len(pts); i++ {
				for s := 1; s <= 8; s++ {
					a.Dispatch(Touch{Kind: TouchMove, X: pts[i-1][0] + (pts[i][0]-pts[i-1][0])*s/8, Y: pts[i-1][1] + (pts[i][1]-pts[i-1][1])*s/8})
				}
			}
			a.Dispatch(Touch{Kind: TouchUp, X: pts[len(pts)-1][0], Y: pts[len(pts)-1][1]})
		}
		a.Render(RefreshAuto)
		d.Snap("note-typing")
		before := nv.encode()
		topBefore := nv.top
		scribble(nv.body.Min.X+800, nv.body.Min.Y+300, 200, 60) // more ink: the view must not move
		if nv.top != topBefore {
			log.Printf("sim: FAIL the note scrolled under the pen (%d -> %d)", topBefore, nv.top)
		}
		nv.restore(&nv.undo, &nv.redo)
		if nv.encode() != before {
			log.Printf("sim: FAIL undo did not restore the note")
		}
		nv.restore(&nv.redo, &nv.undo)
		a.Render(RefreshAuto)
		d.Snap("note-ink")
		log.Printf("sim: note blocks now %s", nv.encode())
		nv.close(a)
	}
	d.Snap("article-highlight")

	// push the right margin of the paragraph at y=500 in by two tab stops
	// (pen side button held + swipe left, twice), then write in the room made
	swipeBtn := func(x0, y, x1 int) {
		a.Dispatch(Touch{Kind: TouchDown, X: x0, Y: y, Button: true})
		a.Dispatch(Touch{Kind: TouchMove, X: (x0 + x1) / 2, Y: y, Button: true})
		a.Dispatch(Touch{Kind: TouchUp, X: x1, Y: y, Button: true})
	}
	// (the strokes start beside the text — in the right margin — which is
	// what makes them margin pushes rather than highlights)
	swipeBtn(1230, 600, 1040)
	swipeBtn(1230, 600, 1040)
	d.Snap("article-margin-pushed")
	scribble(300, 1100, 400, 60) // the pen writes over the text itself
	d.Snap("article-ink-on-text")
	// side button + drag ON the text: an instant highlight, no menu
	a.Dispatch(Touch{Kind: TouchDown, X: 120, Y: 1000, Button: true})
	a.Dispatch(Touch{Kind: TouchMove, X: 400, Y: 1005, Button: true})
	a.Dispatch(Touch{Kind: TouchMove, X: 700, Y: 1050, Button: true})
	a.Dispatch(Touch{Kind: TouchUp, X: 700, Y: 1050, Button: true})
	d.Snap("article-button-highlight")
	// a finger held on a word starts a highlight; the drag extends it
	{
		art := pg.top().Art
		var w0, w1 *pageWord
		for i := range art.pages[art.cur].words {
			w := &art.pages[art.cur].words[i]
			if w.R.Min.Y > 1250 && w0 == nil {
				w0 = w
			}
			if w0 != nil && w.Idx == w0.Idx+6 {
				w1 = w
			}
		}
		if w0 != nil && w1 != nil {
			n0 := len(store.Highlights)
			x0, y0 := mid(w0.R)
			x1, y1 := mid(w1.R)
			a.Dispatch(Touch{Kind: TouchDown, X: x0, Y: y0})
			a.Tick() // too soon: nothing yet
			if art.btnMode != btnNone {
				log.Printf("sim: FAIL a finger highlight started without a hold")
			}
			time.Sleep(fingerHold + 40*time.Millisecond)
			a.Tick()
			d.Snap("article-finger-hold")
			a.Dispatch(Touch{Kind: TouchMove, X: x1, Y: y1})
			a.Dispatch(Touch{Kind: TouchUp, X: x1, Y: y1})
			if len(store.Highlights) != n0+1 || pg.top().Art != art || art.cur != pg.top().Idx {
				log.Printf("sim: FAIL finger hold made %d highlights", len(store.Highlights)-n0)
			}
			d.Snap("article-finger-highlight")
		} else {
			log.Printf("sim: FAIL no words found for the finger highlight")
		}
	}
	// a finger held on one word and lifted there: the dictionary card, not a
	// highlight; Wikipedia from the card; then "Highlight" makes the highlight
	{
		art := pg.top().Art
		var w *pageWord
		for i := range art.pages[art.cur].words {
			if cleanQuery(art.pages[art.cur].words[i].S) == "inspecting" {
				w = &art.pages[art.cur].words[i]
			}
		}
		btn := func(m *LookupCard, label string) *Button {
			for _, b := range m.btns {
				if b.Label == label {
					return b
				}
			}
			log.Printf("sim: FAIL the lookup card has no %q button", label)
			return &Button{}
		}
		if w == nil {
			log.Printf("sim: FAIL no word to look up on the page")
		} else {
			n0 := len(store.Highlights)
			x, y := mid(w.R)
			a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
			time.Sleep(fingerHold + 40*time.Millisecond)
			a.Tick()
			a.Dispatch(Touch{Kind: TouchMove, X: x + 3, Y: y + 2}) // a tremble, not a drag
			a.Dispatch(Touch{Kind: TouchUp, X: x + 3, Y: y + 2})
			m, ok := a.modal.(*LookupCard)
			switch {
			case !ok:
				log.Printf("sim: FAIL a hold on one word did not open the lookup card (modal %T)", a.modal)
			case len(store.Highlights) != n0:
				log.Printf("sim: FAIL a hold on one word made a highlight")
			case len(m.entries) == 0 || m.entries[0].Head != "inspect":
				log.Printf("sim: FAIL lookup of %q found %v", w.S, m.entries)
			case art.selAnchor != w.Idx:
				log.Printf("sim: FAIL the word is not kept selected under the card")
			}
			d.Snap("lookup-card")
			if ok {
				b := btn(m, "Wikipedia")
				tap(mid(b.R))
				if m.wiki == nil || !m.wiki.loading {
					log.Printf("sim: FAIL Wikipedia did not start loading")
				}
				d.Snap("lookup-wiki-loading")
				for i := 0; i < 200 && m.wiki != nil && m.wiki.loading; i++ {
					time.Sleep(5 * time.Millisecond)
					a.DrainAsync()
				}
				if m.wiki == nil || m.wiki.sum.Title != "Inspection" {
					log.Printf("sim: FAIL Wikipedia summary not shown (%+v)", m.wiki)
				}
				d.Snap("lookup-wikipedia")
				b = btn(m, "Highlight")
				tap(mid(b.R))
				hs := store.Highlights
				if a.modal != nil || len(hs) != n0+1 || hs[len(hs)-1].Start != w.Idx || hs[len(hs)-1].End != w.Idx ||
					hs[len(hs)-1].Color != hlPalette[lastHlColor].Name || art.selAnchor != -1 {
					log.Printf("sim: FAIL Highlight on the card: modal %T, %d new highlights", a.modal, len(hs)-n0)
				}
				d.Snap("lookup-highlighted")
			}
			// the note view of that one-word highlight offers "look up" too
			a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y, Button: true, Pen: true})
			a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y, Button: true, Pen: true})
			if nv, ok := a.modal.(*NoteView); ok {
				var lu *Button
				for _, b := range nv.btns {
					if b.OnTap != nil && b.Label == "" && b.R.Min.X < a.W/2 && b.R.Min.Y > nv.rect.Min.Y+60 {
						lu = b
					}
				}
				d.Snap("note-lookup-control")
				if lu == nil {
					log.Printf("sim: FAIL the note view has no look up control")
				} else {
					tap(mid(lu.R))
					m, ok := a.modal.(*LookupCard)
					if !ok || m.highlight || len(m.entries) == 0 {
						log.Printf("sim: FAIL look up from the note view (modal %T)", a.modal)
					} else {
						d.Snap("note-lookup")
						tap(mid(btn(m, "close").R))
						if a.modal != Modal(nv) {
							log.Printf("sim: FAIL closing the card did not go back to the note (modal %T)", a.modal)
						}
					}
				}
				nv.close(a)
			} else {
				log.Printf("sim: FAIL side-button tap on the new highlight opened %T", a.modal)
			}
			// a long entry pages; a word the dictionary lacks says so
			m = newLookupCard(a, "running")
			a.ShowModal(m)
			if m.pages < 2 {
				log.Printf("sim: FAIL a long entry did not page (%d pages)", m.pages)
			} else {
				tap(mid(btn(m, "next").R))
				if m.page[0] != 1 {
					log.Printf("sim: FAIL next did not turn the card's page")
				}
				d.Snap("lookup-page-2")
			}
			m.close(a)
			m = newLookupCard(a, "zyzzyva")
			a.ShowModal(m)
			if len(m.entries) != 0 {
				log.Printf("sim: FAIL a made-up word was found")
			}
			d.Snap("lookup-none")
			m.close(a)
		}
	}
	// a finger that lands beside the edge strip and runs straight up is the
	// frontlight swipe: it takes the touch over and nothing else happens
	{
		n0, pg0 := len(store.Highlights), pg.top().Idx
		a.Dispatch(Touch{Kind: TouchDown, X: 130, Y: 1300})
		took := false
		for y := 1280; y >= 1000; y -= 20 {
			a.Dispatch(Touch{Kind: TouchMove, X: 134, Y: y})
			took = took || a.edge.active
		}
		a.Dispatch(Touch{Kind: TouchUp, X: 134, Y: 1000})
		if !took || a.edge.active || len(store.Highlights) != n0 || pg.top().Idx != pg0 {
			log.Printf("sim: FAIL a vertical drag near the left edge was not taken as the light swipe (took=%v)", took)
		}
		drag(900, 900, 300, 910, 4) // on to the next page...
		drag(150, 900, 700, 910, 4) // ...and sideways from beside the edge still turns back
		if pg.top().Idx != pg0 {
			log.Printf("sim: FAIL a sideways swipe from near the left edge did not turn the page")
		}
	}
	scribble(1075, 560, 110, 50)
	scribble(1075, 700, 110, 40)
	d.Snap("article-margin-ink")
	// a finger swipe turns the page; swipe back again
	drag(900, 900, 300, 910, 4)
	d.Snap("article-swiped-next")
	drag(300, 900, 900, 910, 4)
	// eraser end over the first stroke removes it; the second stays
	a.Dispatch(Touch{Kind: TouchDown, X: 1110, Y: 590, Eraser: true})
	a.Dispatch(Touch{Kind: TouchUp, X: 1110, Y: 590, Eraser: true})
	d.Snap("article-margin-erased")

	// ---- the page after the last page: on from the end of a document
	{
		art := pg.top().Art
		for pg.top().Idx < len(art.pages)-1 {
			press(nextBtn)
		}
		press(nextBtn)
		rp := pg.reflect
		if rp == nil {
			log.Printf("sim: FAIL going on from the last page did not open the reflection page")
		} else {
			if pr := store.Progress[art.def.ID]; pr == nil || !pr.Finished {
				log.Printf("sim: FAIL the document is not finished on its reflection page")
			}
			d.Snap("reflect-empty")
			find := func(label string) *Button {
				for _, b := range rp.btns {
					if b.Label == label {
						return b
					}
				}
				return nil
			}
			if b := find("very good"); b != nil {
				tap(mid(b.R))
			}
			if ths := rp.threads(); len(ths) > 0 {
				if b := find(ths[0]); b != nil {
					tap(mid(b.R))
				}
			}
			// the last unlabelled button is the "connects to" note box
			var box *Button
			for _, b := range rp.btns {
				if b.Label == "" {
					box = b
				}
			}
			tap(mid(box.R))
			if nv, ok := a.modal.(*NoteView); ok {
				nv.add("Brand on shearing layers: the slow parts are the ones nobody ships.")
				a.Render(RefreshAuto)
				d.Snap("reflect-note")
				nv.close(a)
			} else {
				log.Printf("sim: FAIL the reflection's note box did not open the editor (modal %T)", a.modal)
			}
			d.Snap("reflect")
			saved := loadReflections(store)[art.def.ID]
			if saved == nil || saved.Rating != 4 || !strings.Contains(saved.Connect.Text, "shearing") {
				log.Printf("sim: FAIL the reflection was not kept: %+v", saved)
			}
			q, _ := filepath.Glob(filepath.Join(store.dir, "queue", "*-event-reflect-*.json"))
			if len(q) != 1 {
				log.Printf("sim: FAIL %d reflect ops queued, want exactly the latest one", len(q))
			}
			// back is the text, on is the queue
			press(prevBtn)
			if pg.reflect != nil || pg.top().Kind != LvlArticle || pg.top().Idx != len(art.pages)-1 {
				log.Printf("sim: FAIL back from the reflection page did not return to the last page")
			}
			press(nextBtn)
			depth := len(pg.levels)
			press(nextBtn)
			if pg.reflect != nil || len(pg.levels) != depth-1 || pg.top().Kind == LvlArticle {
				log.Printf("sim: FAIL on from the reflection page did not go back to the list")
			}
			d.Snap("reflect-on-to-queue")
			// opened from the desk (by way of Everything), finishing goes
			// back to the reading list, not to Everything
			under := append([]Level(nil), pg.levels...)
			pg.levels = pg.levels[:1]
			pg.levels[0].Idx = 1
			pg.pushQuiet(Level{Kind: LvlIndex, Passing: true})
			pg.open(a, art.def)
			for pg.top().Idx < len(art.pages)-1 {
				press(nextBtn)
			}
			press(nextBtn)
			press(nextBtn)
			if t := pg.top(); len(pg.levels) != 1 || t.Kind != LvlCategories || t.Idx != 1 {
				log.Printf("sim: FAIL finishing a document opened from the desk did not return to the reading list (%s)", ident(t))
			}
			pg.levels = under
			// back into it for the rest of the scenario
			pg.open(a, art.def)
			if pg.top().Kind != LvlArticle {
				log.Printf("sim: FAIL could not reopen the document after the reflection page")
			}
		}
	}

	// ---- surface: long-press twice (article -> index -> cover)
	hold(prevBtn)
	d.Snap("back-to-index")
	hold(prevBtn)
	d.Snap("back-to-cover")

	// ---- the queue grouped: by length, into its first group
	if len(pruneList(store)) > 0 {
		tap(mid(pg.coverHits[door(6)].R))
		d.Snap("review-to-drop")
		hold(prevBtn)
	}
	tap(mid(pg.coverHits[door(2)].R))
	d.Snap("groups-threads")
	tap(mid(pg.coverHits[0].R))
	d.Snap("thread-list")
	hold(prevBtn)
	hold(prevBtn)
	tap(mid(pg.coverHits[door(0)].R))
	d.Snap("groups-length")
	tap(mid(pg.coverHits[0].R))
	d.Snap("group-list")
	hold(prevBtn)
	hold(prevBtn)
	// ---- home
	press(prevBtn) // cover: index -> summary
	d.Snap("home")

	// ---- control center: open from the status bar, drag brightness, arm
	// restart, close by tapping below the panel
	tap(600, 20)
	d.Snap("control-center")
	// the battery row opens the Battery page; its windows; back to the centre
	tap(600, 700)
	if bp, ok := a.modal.(*BatteryPage); !ok {
		log.Printf("sim: FAIL the battery row did not open the Battery page (%T)", a.modal)
	} else {
		d.Snap("battery")
		for i, name := range []string{"battery-day", "battery-week"} {
			tap(mid(bp.hits[i+1].R))
			d.Snap(name)
		}
		tap(mid(bp.hits[0].R))
		a.SetTurn(1)
		d.Snap("battery-landscape")
		a.SetTurn(0)
		simBatteryOverride = []byte("unix,event\n")
		a.ShowModal(NewBatteryPage(a))
		d.Snap("battery-empty")
		simBatteryOverride = nil
		tap(mid(queueBack))
		if _, ok := a.modal.(*ControlCenter); !ok {
			log.Printf("sim: FAIL back from the Battery page did not return to the control centre (%T)", a.modal)
		}
	}
	drag(200, 440, 1000, 440, 6)
	d.Snap("control-brightness")
	tap(790, 1008) // Restart -> "tap again to confirm"
	d.Snap("control-confirm")
	tap(632, 1400) // outside the panel closes it
	d.Snap("control-closed")
	// the scratchpad, from its tile; then the keyboard at half width, each side
	tap(600, 20)
	if cc, ok := a.modal.(*ControlCenter); ok {
		// the morning sync's "change": the last unlabelled button (the battery
		// row and an "install build" pill come before it)
		for i := len(cc.btns) - 1; i >= 0; i-- {
			if cc.btns[i].Label == "" {
				tap(mid(cc.btns[i].R))
				break
			}
		}
		d.Snap("wake-time")
		if ls, ok := a.modal.(*ListSheet); ok { // the list is paged now: pick a row by its label, not by position
			picked := false
			for i, it := range ls.items {
				if strings.Contains(it.Label, "07:30") && i < len(ls.btns) {
					tap(mid(ls.btns[i].R))
					picked = true
					break
				}
			}
			if !picked {
				log.Printf("sim: FAIL the sleep sheet has no 07:30 row on its first page")
			}
		}
		if Dev.WakeAt == "06:10" {
			log.Printf("sim: FAIL the wake time did not change")
		}
		Dev.WakeAt = "06:10"
	}
	if cc, ok := a.modal.(*ControlCenter); ok {
		for _, t := range cc.tiles {
			if t.label == "Note" {
				tap(mid(t.r))
			}
		}
	}
	if nv, ok := a.modal.(*NoteView); ok && nv.pad {
		nv.add("Sleep wakes behind the cover.\nKeyboard at half width for swiping.")
		a.Render(RefreshAuto)
		d.Snap("scratchpad")
		ctl := func(code string) {
			for _, ct := range nv.keys.ctl {
				if ct.Code == code {
					tap(mid(ct.R))
					return
				}
			}
			log.Printf("sim: FAIL keyboard has no %q control", code)
		}
		ctl("size")
		a.Render(RefreshAuto)
		d.Snap("keys-small-right")
		cen, _ := nv.keys.centres()
		var pts [][2]int
		for _, ch := range "paper" {
			pts = append(pts, [2]int{int(cen[byte(ch)].x), int(cen[byte(ch)].y)})
		}
		before := nv.tail()
		a.Dispatch(Touch{Kind: TouchDown, X: pts[0][0], Y: pts[0][1]})
		for i := 1; i < len(pts); i++ {
			for st := 1; st <= 8; st++ {
				a.Dispatch(Touch{Kind: TouchMove, X: pts[i-1][0] + (pts[i][0]-pts[i-1][0])*st/8, Y: pts[i-1][1] + (pts[i][1]-pts[i-1][1])*st/8})
			}
		}
		a.Dispatch(Touch{Kind: TouchUp, X: pts[len(pts)-1][0], Y: pts[len(pts)-1][1]})
		if nv.tail() != before+" paper " {
			log.Printf("sim: FAIL swipe on the small keyboard gave %q", nv.tail()[len(before):])
		}
		// del straight after a swipe takes the whole word back, spaces and
		// all; after that it is one character at a time again
		for _, key := range nv.keys.keys {
			if key.Code == "bksp" {
				tap(mid(key.R))
				if nv.tail() != before {
					log.Printf("sim: FAIL del after a swipe left %q, want %q", nv.tail(), before)
				}
				tap(mid(key.R))
				if r := []rune(before); nv.tail() != string(r[:len(r)-1]) {
					log.Printf("sim: FAIL a second del took more than one character: %q", nv.tail())
				}
				nv.add(string(r2last(before)))
			}
		}
		ctl("side")
		a.Render(RefreshAuto)
		d.Snap("keys-small-left")
		ctl("size")
		nv.close(a)
		if data, err := os.ReadFile(scratchPath(store)); err != nil || len(data) < 40 {
			log.Printf("sim: FAIL the scratchpad was not saved (%v)", err)
		}
		openScratchpad(a) // it comes back as it was left
		d.Snap("scratchpad-reopened")
		a.modal.(*NoteView).close(a)
	} else {
		log.Printf("sim: FAIL the Note tile did not open the scratchpad")
	}
	// ---- the builder (DEV-13): Claude's tile, its threads, a reply
	tap(600, 20)
	if cc, ok := a.modal.(*ControlCenter); ok {
		for _, t := range cc.tiles {
			if t.label == "Claude" {
				tap(mid(t.r))
			}
		}
	}
	if bv, ok := a.modal.(*BuilderView); ok {
		for len(a.Async) > 0 { // sync is not set up in the sim: it says so
			(<-a.Async)()
		}
		now := time.Now().UTC()
		ts := func(m int) string { return now.Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }
		bv.data = bList{Status: bStatus{Alive: true, Ready: true}, Threads: []bThread{
			{ID: "a1", Title: "Show reading streaks on the Today page", State: "running", Updated: ts(1),
				Step: "Edit kobo/app/feed.go", Messages: []bMsg{{Role: "you", Text: "Show reading streaks on the Today page.", At: ts(6)}}},
			{ID: "b2", Title: "Make the web reader's margins wider on iPad", State: "shipped", Updated: ts(80), Commits: []string{"4f9c2e1aa"},
				Messages: []bMsg{
					{Role: "you", Text: "Make the web reader's margins wider on iPad, it feels cramped in landscape.", At: ts(95)},
					{Role: "claude", Text: "Done. On screens wider than 1000 pixels the reader's column now stops at 72 characters and the margins take the rest, so landscape on the iPad reads like a page.\n\nNothing for you to do: it is live once the server restarts.", At: ts(82)},
					{Role: "runner", Text: "Shipped 4f9c2e1 to main (pytest passed). The server rebuilds and restarts in a few minutes.", At: ts(80)}}},
			{ID: "c3", Title: "Add a weekly digest card", State: "waiting", Updated: ts(300),
				Messages: []bMsg{{Role: "you", Text: "Add a weekly digest card", At: ts(310)}, {Role: "claude", Text: "Should the digest replace Sunday's brief, or sit beside it?", At: ts(300)}}},
		}}
		bv.note = ""
		a.Render(RefreshAuto)
		d.Snap("builder")
		// DEV-14: a picture of the screen for Claude is of what lies under
		// the Claude screen, and leaves the canvas as it was
		before := append([]uint8(nil), a.D.Canvas().Pix...)
		under, note, err1 := screenPNG(a, true)
		top, _, err2 := screenPNG(a, false)
		if err1 != nil || err2 != nil || bytes.Equal(under, top) || !strings.Contains(note, "Builder") {
			log.Printf("sim: FAIL screen for Claude: %v %v %q", err1, err2, note)
		} else if !bytes.Equal(before, a.D.Canvas().Pix) {
			log.Printf("sim: FAIL picturing the screen for Claude changed the canvas")
		} else {
			os.WriteFile(filepath.Join(d.dir, "builder-context-screen.png"), under, 0644)
		}
		for _, b := range bv.btns {
			if strings.HasPrefix(b.Label, "Claude may ask") {
				tap(mid(b.R))
				if !Dev.ClaudeAskOff || !strings.HasSuffix(bv.btns[len(bv.btns)-1].Label, "off") {
					log.Printf("sim: FAIL the context switch did not turn answering off")
				}
				tap(mid(b.R))
			}
		}
		if Dev.ClaudeAskOff {
			log.Printf("sim: FAIL the context switch did not turn answering back on")
		}
		tap(mid(bv.rows[1]))
		d.Snap("builder-thread")
		for _, b := range bv.btns {
			if b.Label == "undo" {
				tap(mid(b.R))
				break
			}
		}
		if bv.confirm != "undo" {
			log.Printf("sim: FAIL undo did not ask to be sure first")
		}
		bv.confirm = ""
		for _, b := range bv.btns {
			if b.Label == "reply" {
				tap(mid(b.R))
				break
			}
		}
		if nv, ok := a.modal.(*NoteView); ok && nv.onSend != nil {
			nv.add("Also on the phone, please.")
			a.Render(RefreshAuto)
			d.Snap("builder-reply")
			nv.close(a) // "done": back to the thread, the draft kept
			if _, err := os.Stat(builderDraftPath(store.dir, "b2")); err != nil {
				log.Printf("sim: FAIL the reply's draft was not kept: %v", err)
			}
			if a.modal != Modal(bv) {
				log.Printf("sim: FAIL done in a reply did not go back to the thread")
			}
		} else {
			log.Printf("sim: FAIL reply did not open the editor")
		}
		a.CloseModal()
	} else {
		log.Printf("sim: FAIL the Claude tile did not open the builder")
	}
	a.ShowModal(NewBTPanel(a))
	d.Snap("bluetooth")
	a.CloseModal()
	wp := NewWifiPanel(a)
	a.ShowModal(wp)
	time.Sleep(200 * time.Millisecond)
	for len(a.Async) > 0 {
		(<-a.Async)()
	}
	d.Snap("wifi")
	tap(mid(wp.rows[4].r)) // a new secured network: the password keyboard
	keyTap := func(kb *Keyboard, code string) {
		for _, k := range kb.keys.keys {
			if k.Code == code {
				tap(k.R.Min.X+10, k.R.Min.Y+10)
				return
			}
		}
	}
	if kb, ok := a.modal.(*Keyboard); ok {
		keyTap(kb, "sym")
	}
	d.Snap("wifi-password")
	if kb, ok := a.modal.(*Keyboard); ok { // dictation: mic on, mic off, the words land in the field
		keyTap(kb, "mic")
		a.DrainAsync()
		d.Snap("mic-listening")
		keyTap(kb, "mic")
		a.DrainAsync()
		d.Snap("mic-text")
	}
	a.CloseModal()
	wp.close(a)

	// ---- rotation: annotate in portrait, turn the device, the ink follows
	toReading()
	tap(mid(pg.coverHits[door(4)].R)) // the desk's "Everything" door
	tap(mid(pg.hits[0].R))            // first document in the list
	// an underline along one line of text, a handwritten squiggle over the
	// text, and a note in the right margin
	a.Dispatch(Touch{Kind: TouchDown, X: 200, Y: 362, Pen: true})
	for x := 240; x <= 900; x += 40 {
		a.Dispatch(Touch{Kind: TouchMove, X: x, Y: 362 + (x/40)%2, Pen: true})
	}
	a.Dispatch(Touch{Kind: TouchUp, X: 900, Y: 362, Pen: true})
	scribble(500, 880, 240, 70)
	d.Snap("rot-portrait")
	tap(1150, 1650) // footer figure: next mode
	d.Snap("foot-mode-next")
	tap(400, 1648) // footer line: the chapter list
	d.Snap("chapters")
	a.CloseModal()
	a.SetTurn(1)
	d.Snap("rot-landscape")
	scribble(1450, 300, 160, 60) // a note in the wide landscape margin
	tap(800, 20)                 // chrome, then the status bar -> control center
	tap(800, 20)
	d.Snap("rot-landscape-control")
	a.Orient(0) // turned upright with the control centre still open
	a.rotateTick()
	d.Snap("rot-control-turned-portrait")
	a.Orient(1)
	a.rotateTick()
	d.Snap("rot-control-turned-landscape")
	tap(800, 1240)
	press(nextBtn)
	d.Snap("rot-landscape-p2")
	press(prevBtn)
	a.SetTurn(2)
	d.Snap("rot-upside-down")
	a.SetTurn(0)
	d.Snap("rot-back-to-portrait")
	hold(prevBtn)
	a.SetTurn(3)
	d.Snap("rot-landscape-index")
	hold(prevBtn)
	d.Snap("rot-landscape-home")
	toReading()
	d.Snap("rot-landscape-cover")
	a.SetTurn(0)

	simInstants(a, pg, d)
	simReactive(a, pg, d)
	simPopcorn(a, pg, d)
	simPaper(a, pg, d)

	drawSleepScreen(a, d.Canvas(), false)
	d.Snap("sleep")
	log.Printf("sim: done — %d highlights, %d margin strokes",
		len(store.Highlights), len(store.Margins))
}

// r2last is the last character of s.
func r2last(s string) rune {
	r := []rune(s)
	return r[len(r)-1]
}

// simInstants: the instants page with two cards, the empty page, and the
// "Need this again?" prompt at the end of one. Every wait is bounded.
func simInstants(a *App, pg *Pager, d *SimDisplay) {
	saved := instantDefs
	defer func() { instantDefs = saved }()
	if len(articles) == 0 {
		log.Printf("sim: FAIL no library to borrow instants from")
		return
	}
	mk := func(id, title string, saved bool) ArticleDef {
		def := articles[0]
		def.ID, def.Title, def.Instant, def.Saved = id, title, true, saved
		def.AddedBy = "whip"
		if !saved {
			def.ExpiresAt = time.Now().UTC().Add(5 * time.Hour).Format(time.RFC3339)
		}
		return def
	}
	instantDefs = []ArticleDef{mk("sim-instant-1", "Pre-call card", false), mk("sim-instant-2", "Dal recipe", true)}
	base := len(pg.levels)
	pg.openInstants(a)
	if pg.top().Kind != LvlInstants || len(pg.coverHits) != len(instantDefs) {
		log.Printf("sim: FAIL the instants page shows %d rows (level %v), want %d", len(pg.coverHits), pg.top().Kind, len(instantDefs))
		return
	}
	d.Snap("instants-page")
	h := pg.coverHits[0].R
	a.Dispatch(Touch{Kind: TouchDown, X: (h.Min.X + h.Max.X) / 2, Y: (h.Min.Y + h.Max.Y) / 2})
	a.Dispatch(Touch{Kind: TouchUp, X: (h.Min.X + h.Max.X) / 2, Y: (h.Min.Y + h.Max.Y) / 2})
	if t := pg.top(); t.Kind != LvlArticle || t.Art == nil || t.Art.def.ID != "sim-instant-1" {
		log.Printf("sim: FAIL a tap on the first instant did not open it")
		return
	}
	for i := 0; i < 500 && pg.top().Idx < len(pg.top().Art.pages)-1; i++ {
		pg.lateral(a, 1)
	}
	if pg.top().Idx != len(pg.top().Art.pages)-1 {
		log.Printf("sim: FAIL could not reach the last page of the instant")
		return
	}
	pg.lateral(a, 1)
	if pg.instant == nil {
		log.Printf("sim: FAIL the end of an instant did not ask \"Need this again?\"")
	}
	d.Snap("instant-prompt")
	pg.lateral(a, 1) // on without choosing: leaves the instant
	// a note on an instant goes back to its sender: the note sheet says so
	if t := pg.top(); t.Kind == LvlArticle && t.Art != nil {
		pg.leaveReading(a)
	}
	pg.openInstantDef(a, instantDefs[0])
	if art := pg.top().Art; art != nil {
		art.openNote(a, Highlight{ID: "sim-instant-hl", Article: art.def.ID, Start: 0, End: 2, Text: "Pre-call card", Color: hlPalette[0].Name,
			Note: &Note{Type: "text", Text: "Shorter, please?", Blocks: []NoteBlock{{T: "text", Text: "Shorter, please?"}}}})
		if _, ok := a.modal.(*NoteView); !ok {
			log.Printf("sim: FAIL the note sheet did not open on an instant (%T)", a.modal)
		}
		d.Snap("instant-note-back")
		a.CloseModal()
	} else {
		log.Printf("sim: FAIL could not open an instant to write a note on")
	}
	if pg.top().Kind == LvlArticle {
		pg.ascend(a) // back up to the instants page, as the reader would
	}
	instantDefs = nil
	pg.openInstants(a)
	d.Snap("instants-empty")
	for i := 0; len(pg.levels) > base && i < 10; i++ {
		pg.ascend(a)
	}
	if len(pg.levels) != base {
		log.Printf("sim: FAIL the instants steps left %d levels, want %d", len(pg.levels), base)
	}
	a.Render(RefreshFull)
}
