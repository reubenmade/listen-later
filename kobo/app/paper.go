package main

import (
	"fmt"
	"image"
	"log"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font/gofont/goitalic"
)

// Reading on paper (READ-16): the screens. The whole mode is landscape — the
// device lies on its side beside the open book.
//
//	clock    the page you are probably on, very big, with that page's opening
//	         words; it moves on at your pace. Page buttons: further / not yet.
//	find     pages as their opening sentences, to match against the paper,
//	         and a keypad. Picking one opens its paragraphs.
//	paras    the paragraphs on one printed page, by their first lines.
//	para     one paragraph, its neighbours in grey, a wide margin for the pen.
//	check    the page numbers of the owner's copy against the ebook's.

type paperView int

const (
	pvClock paperView = iota
	pvFind
	pvParas
	pvPara
	pvCheck
)

// paperNow is the clock the mode runs on (the simulator replaces it).
var paperNow = wallNow

// paperLandscape: paper mode is open; the device stays on its side.
var paperLandscape bool

type paperHit struct {
	R  image.Rectangle
	Fn func()
}

type Paper struct {
	p    *Pager
	def  ArticleDef
	x    *paperBookIndex
	ps   *paperStore
	b    *paperBook
	view paperView

	findTop int    // first page shown in the finder
	typed   string // digits typed into the finder's keypad
	page    int    // the printed page the paragraph list shows
	rowTop  int    // first paragraph row shown (a page with many)
	para    int    // the paragraph open in the paragraph view
	chunk   int    // which screenful of a paragraph too long for one
	chunks  int
	shift   int // the page shift being tried on the check screen

	hits     []paperHit
	down     map[int]time.Time
	tapAt    image.Point
	tapOK    bool
	liveR    image.Rectangle // the part of the clock that changes by itself
	shownKey string          // what the clock showed, to repaint only on change

	// the paragraph view's layout, for ink
	words  []pageWord
	colL   int
	colR   int
	inkOn  bool
	nib    Nib
	pen    inkPen
	inkCur [][3]int
	dirty  image.Rectangle
	flush  time.Time

	prevTurn int
	prevBg   func()
}

// ---- faces ----------------------------------------------------------------------

var (
	pfHuge, pfNum, pfIt Face
	pfKey               string
)

func paperFaces() {
	if pfKey == RS.Font {
		return
	}
	pfKey = RS.Font
	pfHuge = mustFace(fontBytes(RS.Font, true), 250)
	pfNum = mustFace(fontBytes(RS.Font, true), 64)
	it := goitalic.TTF
	if b, err := fontFS.ReadFile("fonts/Literata-Italic.ttf"); err == nil && RS.Font == "literata" {
		it = b
	}
	pfIt = mustFaceLead(it, 36, 1.5)
}

// ---- entering and leaving -------------------------------------------------------

// openPaper opens a book in paper mode, over the pager.
func (p *Pager) openPaper(a *App, def ArticleDef) {
	paperFaces()
	s := &Paper{p: p, def: def, x: newPaperIndex(&def), ps: paperStoreFor(a.Store), down: map[int]time.Time{}}
	s.b = s.ps.book(def.ID)
	if s.b.Mode != "paper" {
		s.b.Mode = "paper"
		s.ps.publish(a.Store, def.ID)
	}
	now := paperNow()
	// Read on screen (or another device) since the paper place was last
	// set: start from there.
	if pr := a.Store.Progress[def.ID]; pr != nil && !s.b.Running {
		if ts, err := time.Parse(time.RFC3339, pr.TS); err == nil && ts.After(s.b.FixAt) {
			s.b.FixWord, s.b.FixAt, s.b.Sure = s.x.global(pr.Block, pr.Word), now, true
		}
	}
	s.b.LastTouch = now
	s.ps.save()
	a.Store.Event("open", def.ID, map[string]any{"paper": true})
	log.Printf("paper: open %q at word %d (running %v)", def.Title, s.b.FixWord, s.b.Running)

	s.prevTurn = a.D.Turn()
	s.prevBg = a.Background
	a.Background = func() { s.background(a) }
	paperLandscape = true
	a.modal = nil
	a.stack = append(a.stack, s)
	if a.D.Turn()%2 == 0 {
		k := 1
		if lastPose == 3 {
			k = 3
		}
		pendingTurn = -1
		a.SetTurn(k) // renders
	} else {
		a.Render(RefreshFull)
	}
}

// leave closes paper mode; onScreen goes on into the screen reader.
func (s *Paper) leave(a *App, onScreen bool) {
	now := paperNow()
	s.b.Stop(now, s.x.total)
	s.endSitting(a, now)
	s.saveProgress(a)
	if onScreen {
		s.b.Mode = "screen"
		s.ps.publish(a.Store, s.def.ID)
	}
	s.ps.save()
	a.Background = s.prevBg
	paperLandscape = false
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
	block, _ := s.x.local(s.b.FixWord)
	turn := s.prevTurn
	if AutoRotate && lastPose >= 0 {
		turn = lastPose // however it is being held now
	}
	if turn != a.D.Turn() {
		a.SetTurn(turn) // renders
		if !onScreen {
			return
		}
	}
	if onScreen {
		s.p.openAt(a, s.def, block)
		return
	}
	a.Render(RefreshFull)
}

// background: the device is going to sleep (or the app is closing). The
// clock stops where it has got to; the sitting is over.
func (s *Paper) background(a *App) {
	now := paperNow()
	s.b.Stop(now, s.x.total)
	s.endSitting(a, now)
	s.saveProgress(a)
	s.ps.save()
}

func (s *Paper) endSitting(a *App, now time.Time) {
	b := s.b
	if b.SessAt.IsZero() {
		return
	}
	secs := int(b.SessActive * 60)
	words := max(0, b.FixWord-b.SessWord)
	// finding a page far ahead is travel, not reading: a sitting faster than
	// readMaxWPM is not recorded (the server would drop it too)
	if secs >= 30 && words*60 <= secs*readMaxWPM {
		lo, _ := s.x.local(b.SessWord)
		hi, _ := s.x.local(b.FixWord)
		a.Store.Event("session", s.def.ID, map[string]any{
			"seconds": secs, "pages": max(0, s.x.pageAt(b.FixWord)-s.x.pageAt(b.SessWord)),
			"words": words, "local_day": b.SessAt.Format("2006-01-02"),
			"started": b.SessAt.UTC().Format(time.RFC3339), "block_from": lo, "block_to": hi,
			"paper": true, "fixes": b.SessFixes,
		})
	}
	b.SessAt, b.SessActive, b.SessFixes = time.Time{}, 0, 0
}

// saveProgress puts the paper place where every reader looks for it.
func (s *Paper) saveProgress(a *App) {
	w := min(s.b.Guess(paperNow()), s.x.total)
	block, _ := s.x.local(w)
	a.Store.SetProgress(s.def.ID, block, float64(w)/float64(max(s.x.total, 1)), false)
}

// fix: the owner says where they are.
func (s *Paper) fix(a *App, w int) {
	pace := s.b.WPM
	s.b.Fix(paperNow(), clamp(w, 0, max(s.x.total-1, 0)))
	if s.b.WPM != pace {
		s.ps.publish(a.Store, s.def.ID) // a pace learned here is the pace everywhere
	}
	s.ps.save()
	s.saveProgress(a)
}

// HoldAwake keeps the clock up while it is running (the kit still dozes
// between minutes), until the book has evidently been put down.
func (s *Paper) HoldAwake() bool {
	return s.b.Running && paperNow().Sub(s.b.LastTouch) < paperIdleStop
}

// ---- input ----------------------------------------------------------------------

func (s *Paper) Key(a *App, e KeyEvent) {
	prev := e.Code == 193 || e.Code == 104
	next := e.Code == 194 || e.Code == 109
	if BtnSwap != buttonsFlipped(a.D.Turn()) {
		prev, next = next, prev
	}
	if !prev && !next {
		return
	}
	s.b.LastTouch = paperNow()
	if e.Press {
		s.down[e.Code] = wallNow()
		return
	}
	at, ok := s.down[e.Code]
	if !ok {
		return
	}
	delete(s.down, e.Code)
	if time.Since(at) >= longPress {
		s.back(a)
		return
	}
	d := 1
	if prev {
		d = -1
	}
	s.step(a, d)
}

func (s *Paper) Tick(a *App) {
	for code, at := range s.down { // a held button goes back at once
		if time.Since(at) >= longPress {
			delete(s.down, code)
			s.back(a)
			return
		}
	}
	if s.inkOn && len(s.inkCur) == 0 && !s.dirty.Empty() {
		a.D.Refresh(s.dirty, RefreshAuto)
		s.dirty = image.Rectangle{}
	}
	now := paperNow()
	if s.b.Running && now.Sub(s.b.LastTouch) >= paperIdleStop {
		s.b.Stop(s.b.LastTouch.Add(paperIdleStop), s.x.total)
		s.endSitting(a, now)
		s.ps.save()
		s.saveProgress(a)
		log.Printf("paper: clock stopped after %v untouched", paperIdleStop)
		if s.view == pvClock {
			a.Render(RefreshAuto)
		}
		return
	}
	if s.view == pvClock && a.modal == nil && s.clockKey(now) != s.shownKey {
		s.Render(a)
		a.D.Refresh(s.liveR, RefreshAuto)
	}
}

// back is the hold / "‹" of each screen: the clock, or out of the mode.
func (s *Paper) back(a *App) {
	switch s.view {
	case pvClock:
		s.leave(a, false)
		return
	case pvPara:
		s.fix(a, s.x.start[s.para])
	}
	s.view = pvClock
	a.Render(RefreshFull)
}

// step is a page button.
func (s *Paper) step(a *App, d int) {
	switch s.view {
	case pvClock:
		// "further" / "not there yet": the page after or before the one
		// shown is where they are.
		i := clamp(s.x.pageAt(s.b.Guess(paperNow()))+d, 0, len(s.x.pages)-1)
		s.fix(a, s.x.pages[i])
		s.Render(a)
		a.D.Refresh(s.liveR, RefreshAuto)
		return
	case pvFind:
		s.findTop = clamp(s.findTop+d*s.findRows(a), 0, max(len(s.x.pages)-1, 0))
	case pvParas:
		s.page = clamp(s.page+d, 0, len(s.x.pages)-1)
		s.rowTop = 0
	case pvPara:
		if c := s.chunk + d; c >= 0 && c < s.chunks {
			s.chunk = c
		} else {
			p := s.para + d
			for p >= 0 && p < len(s.def.Paras) && strings.TrimSpace(s.def.Paras[p]) == "" {
				p += d
			}
			if p < 0 || p >= len(s.def.Paras) {
				return
			}
			s.para, s.chunk = p, 0
			if d < 0 {
				s.chunk = -1 // the last screenful of the one before
			}
		}
	case pvCheck:
		s.shift += d
	}
	a.Render(RefreshAuto)
}

func (s *Paper) TouchCancel(a *App) {
	s.tapOK = false
	if s.inkOn && len(s.inkCur) > 0 {
		s.inkCur = nil
		a.Render(RefreshAuto)
	}
}

func (s *Paper) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	s.b.LastTouch = paperNow()
	if s.view == pvPara && t.Pen && s.inkTouch(a, t) {
		return
	}
	switch t.Kind {
	case TouchDown:
		s.tapAt, s.tapOK = pt, true
	case TouchMove:
		if abs(pt.X-s.tapAt.X)+abs(pt.Y-s.tapAt.Y) > 40 {
			s.tapOK = false
		}
	case TouchUp:
		if !s.tapOK {
			return
		}
		s.tapOK = false
		for i := len(s.hits) - 1; i >= 0; i-- {
			if pt.In(s.hits[i].R) {
				s.hits[i].Fn()
				return
			}
		}
	}
}

// ---- drawing helpers ------------------------------------------------------------

func (s *Paper) hit(r image.Rectangle, fn func()) { s.hits = append(s.hits, paperHit{r, fn}) }

func (s *Paper) button(c *image.RGBA, r image.Rectangle, label string, fill bool, fn func()) {
	b := Button{R: r, Label: label, Fill: fill}
	b.Draw(c)
	s.hit(r, fn)
}

// header draws the top row: a way back on the left, a title, and returns
// where the screen's own content starts.
func (s *Paper) header(a *App, back, title string) int {
	c := a.D.Canvas()
	y := StatusBarH
	if back != "" {
		r := image.Rect(30, y+18, 30+Measure(Bold, back)+60, y+98)
		DrawStringTop(c, Bold, back, r.Min.X+20, r.Min.Y+20, 0)
		s.hit(r.Inset(-10), func() { s.back(a) })
	}
	if title != "" {
		x := 30 + Measure(Bold, back) + 140
		DrawStringTop(c, Small, Clip(Small, title, a.W/2), x, y+44, 90)
	}
	HLine(c, 30, a.W-30, y+116, 1, 190)
	return y + 116
}

// Clip shortens s to fit w pixels, with an ellipsis.
func Clip(f Face, s string, w int) string {
	if Measure(f, s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 1 && Measure(f, string(r)+"…") > w {
		r = r[:len(r)-1]
	}
	return strings.TrimRight(string(r), " ,.;:") + "…"
}

// wrapDrawN wraps text into at most n lines (the last ending in "…" if cut).
func wrapDrawN(c *image.RGBA, f Face, text string, x, y, w, n int, g uint8) int {
	lines := wrapLines(f, text, w)
	if len(lines) > n {
		lines = lines[:n]
		lines[n-1] = Clip(f, lines[n-1]+" …", w)
	}
	for i, l := range lines {
		DrawStringTop(c, f, l, x, y+i*f.Line, g)
	}
	return y + len(lines)*f.Line
}

func (s *Paper) Render(a *App) {
	s.hits = s.hits[:0]
	c := a.D.Canvas()
	FillRect(c, a.D.Bounds(), 255)
	DrawStatusBar(a)
	switch s.view {
	case pvClock:
		s.renderClock(a, c)
	case pvFind:
		s.renderFind(a, c)
	case pvParas:
		s.renderParas(a, c)
	case pvPara:
		s.renderPara(a, c)
	case pvCheck:
		s.renderCheck(a, c)
	}
}

// ---- the clock -------------------------------------------------------------------

func (s *Paper) clockKey(now time.Time) string {
	return fmt.Sprintf("%d/%v/%d", s.x.pageAt(s.b.Guess(now)), s.b.Running, int(s.b.active(now)))
}

func (s *Paper) renderClock(a *App, c *image.RGBA) {
	now := paperNow()
	s.shownKey = s.clockKey(now)
	y0 := s.header(a, "‹ Done", s.def.Title)
	// the way out to the screen reader, and the page numbers
	bw := 330
	s.button(c, image.Rect(a.W-30-bw, StatusBarH+18, a.W-30, StatusBarH+98), "Read on screen", false, func() { s.leave(a, true) })
	s.button(c, image.Rect(a.W-60-2*bw, StatusBarH+18, a.W-60-bw, StatusBarH+98), "Page numbers", false, func() {
		s.shift = s.b.Shift
		s.view = pvCheck
		a.Render(RefreshFull)
	})

	w := min(s.b.Guess(now), max(s.x.total-1, 0))
	i := s.x.pageAt(w)
	label := s.x.paperLabel(i, s.b.Shift)
	x := 90
	lead := "You're on"
	switch {
	case s.b.Running:
		lead = "You're probably on"
	case !s.b.Sure:
		lead = "You'd got to"
	}
	if s.b.FixAt.IsZero() && !s.b.Running {
		lead = "Start from"
	}
	ty := y0 + 50
	DrawStringTop(c, Body, lead, x, ty, 90)
	ny := ty + Body.Line - 40 // the face's ascent is mostly air above the figures
	pw := Measure(pfNum, "p.")
	DrawStringTop(c, pfNum, "p.", x, ny+pfHuge.Asc-pfNum.Asc, 0)
	nw := DrawStringTop(c, pfHuge, label, x+pw+8, ny, 0)
	numR := image.Rect(x-20, ny-10, nw+30, ny+pfHuge.Line)
	s.hit(numR, func() { s.openFind(a) })
	of := "of " + s.x.lastLabel(s.b.Shift)
	if ch := s.chapterAt(w); ch != "" {
		of += "  ·  " + ch
	}
	oy := ny + pfHuge.Asc + 24
	DrawStringTop(c, Small, Clip(Small, of, a.W*58/100-x), x, oy, 90)
	// that page's opening words, to glance across at the paper
	sy := oy + Small.Line + 50
	open := "“" + s.x.sentence(s.x.pages[i], 40) + "”"
	wrapDrawN(c, pfIt, open, x, sy, a.W*58/100-x, 3, 70)
	s.hit(image.Rect(x-20, sy-10, a.W*58/100, sy+3*pfIt.Line), func() { s.openParas(a, i) })
	s.liveR = image.Rect(0, y0+1, a.W*60/100, sy+3*pfIt.Line+10)

	// the sitting
	rx := a.W * 62 / 100
	rw := a.W - 60 - rx
	ry := y0 + 50
	VLine(c, rx-40, y0+40, a.H-150, 1, 200)
	mins := int(s.b.active(now))
	switch {
	case s.b.Running:
		DrawStringTop(c, Body, "Reading", rx, ry, 90)
		DrawStringTop(c, H1, durLabel(mins), rx, ry+Body.Line+6, 0)
		DrawStringTop(c, Small, "since "+s.b.SessAt.Format("15:04")+"  ·  about "+paceLabel(s.b.wpm(), s.x), rx, ry+Body.Line+H1.Line+14, 90)
		s.button(c, image.Rect(rx, ry+250, rx+rw, ry+350), "Pause", false, func() {
			s.b.Stop(paperNow(), s.x.total)
			s.ps.save()
			s.saveProgress(a)
			a.Render(RefreshAuto)
		})
	default:
		DrawStringTop(c, Body, "Not timing", rx, ry, 90)
		sub := "the page moves on at your pace"
		if mins > 0 {
			sub = durLabel(mins) + " so far this sitting"
		}
		WrapDraw(c, Small, sub, rx, ry+Body.Line+10, rw, 90)
		label := "Start reading"
		if mins > 0 {
			label = "Carry on"
		}
		s.button(c, image.Rect(rx, ry+250, rx+rw, ry+350), label, true, func() {
			s.b.Start(paperNow())
			s.ps.save()
			a.Render(RefreshAuto)
		})
	}
	s.liveR = s.liveR.Union(image.Rect(rx-20, ry-10, a.W, ry+250))
	s.button(c, image.Rect(rx, ry+380, rx+rw, ry+480), "Find my page", false, func() { s.openFind(a) })
	s.button(c, image.Rect(rx, ry+510, rx+rw, ry+610), "Write a note", false, func() { s.openParas(a, i) })
	if !s.b.Checked {
		r := image.Rect(rx, ry+660, rx+rw, ry+760)
		FillRect(c, r, 230)
		DrawStringTop(c, Bold, "Check page numbers ›", r.Min.X+24, r.Min.Y+14, 0)
		DrawStringTop(c, Small, "once, against your copy", r.Min.X+24, r.Min.Y+14+Bold.Line, 70)
		s.hit(r, func() { s.shift = s.b.Shift; s.view = pvCheck; a.Render(RefreshFull) })
	}
	hint := "Page buttons: › I'm further on   ‹ not there yet   ·   hold to leave"
	DrawStringTop(c, Small, hint, x, a.H-70, 120)
}

func durLabel(mins int) string {
	if mins < 60 {
		return fmt.Sprintf("%d min", mins)
	}
	return fmt.Sprintf("%dh %02d", mins/60, mins%60)
}

// paceLabel: minutes a page, at this pace, for this book's pages.
func paceLabel(wpm float64, x *paperBookIndex) string {
	if len(x.pages) < 2 {
		return fmt.Sprintf("%.0f words a minute", wpm)
	}
	per := float64(x.total) / float64(len(x.pages)) / wpm
	return fmt.Sprintf("%.1f min a page", math.Max(per, 0.1))
}

func (s *Paper) chapterAt(w int) string {
	block, _ := s.x.local(w)
	t := ""
	for _, e := range s.def.TOC {
		if e.Block <= block {
			t = e.Title
		}
	}
	return t
}

// ---- finding the page ------------------------------------------------------------

func (s *Paper) openFind(a *App) {
	s.typed = ""
	s.findTop = max(0, s.x.pageAt(s.b.Guess(paperNow()))-1)
	s.view = pvFind
	a.Render(RefreshFull)
}

const findRowH = 196

func (s *Paper) findRows(a *App) int { return max(1, (a.H-StatusBarH-116-100)/findRowH) }

func (s *Paper) renderFind(a *App, c *image.RGBA) {
	y0 := s.header(a, "‹ Back", "Find your page: match the opening words to your copy")
	guess := s.x.pageAt(s.b.Guess(paperNow()))
	kx := a.W - 470
	listR := kx - 60
	y := y0 + 10
	for k := 0; k < s.findRows(a); k++ {
		i := s.findTop + k
		if i >= len(s.x.pages) {
			break
		}
		r := image.Rect(30, y, listR, y+findRowH)
		if i == guess {
			FillRect(c, image.Rect(r.Min.X, r.Min.Y+20, r.Min.X+10, r.Max.Y-20), 0)
		}
		DrawStringTop(c, pfNum, s.x.paperLabel(i, s.b.Shift), 70, y+34, 0)
		if i == guess {
			DrawStringTop(c, Small, "probably", 70, y+34+pfNum.Line, 90)
		}
		wrapDrawN(c, pfIt, s.x.sentence(s.x.pages[i], 36), 280, y+30, listR-280, 3, 60)
		HLine(c, 40, listR, r.Max.Y-1, 1, 210)
		s.hit(r, func() {
			s.fix(a, s.x.pages[i])
			s.openParas(a, i)
		})
		y += findRowH
	}
	DrawStringTop(c, Small, "Page buttons scroll", 70, a.H-70, 120)
	s.keypad(a, c, image.Rect(kx, y0+40, a.W-40, a.H-60))
}

// keypad: digits for a page number; the list follows as you type.
func (s *Paper) keypad(a *App, c *image.RGBA, r image.Rectangle) {
	disp := image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+110)
	StrokeRect(c, disp, 2, 0)
	if s.typed == "" {
		DrawStringTop(c, Body, "or type the page", disp.Min.X+24, disp.Min.Y+36, 140)
	} else {
		DrawStringTop(c, pfNum, "p."+s.typed, disp.Min.X+24, disp.Min.Y+20, 0)
	}
	keys := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "del", "0", "Go"}
	gy := disp.Max.Y + 24
	cw := (r.Dx() - 2*16) / 3
	ch := min((r.Max.Y-gy-3*16)/4, 130)
	for k, lab := range keys {
		cr := image.Rect(r.Min.X+(k%3)*(cw+16), gy+(k/3)*(ch+16), r.Min.X+(k%3)*(cw+16)+cw, gy+(k/3)*(ch+16)+ch)
		lab := lab
		s.button(c, cr, lab, lab == "Go", func() { s.keyTap(a, lab) })
	}
}

func (s *Paper) keyTap(a *App, k string) {
	switch k {
	case "del":
		if s.typed != "" {
			s.typed = s.typed[:len(s.typed)-1]
		}
	case "Go":
		if i := s.x.pageForPaper(s.typed, s.b.Shift); i >= 0 {
			s.fix(a, s.x.pages[i])
			s.openParas(a, i)
			return
		}
		Toast(a, "No page "+s.typed+" in this book")
		s.typed = ""
	default:
		if len(s.typed) < 4 {
			s.typed += k
		}
	}
	if i := s.x.pageForPaper(s.typed, s.b.Shift); i >= 0 {
		s.findTop = max(0, i-1)
	}
	a.Render(RefreshAuto)
}

// ---- the paragraphs on a page ---------------------------------------------------

func (s *Paper) openParas(a *App, i int) {
	s.page, s.rowTop = i, 0
	s.view = pvParas
	a.Render(RefreshFull)
}

// pageParas: the paragraphs a printed page holds, and the word each is seen
// from on that page (a page can open part-way through one).
func (s *Paper) pageParas(i int) (blocks, from []int) {
	start, end := s.x.pages[i], s.x.pageEnd(i)
	b, off := s.x.local(start)
	for b < len(s.def.Paras) && s.x.start[b] < max(end, start+1) {
		if strings.TrimSpace(s.def.Paras[b]) != "" && s.def.kindOf(b) != "img" {
			blocks = append(blocks, b)
			from = append(from, off)
		}
		b, off = b+1, 0
	}
	return
}

const paraRowH = 150

func (s *Paper) renderParas(a *App, c *image.RGBA) {
	label := s.x.paperLabel(s.page, s.b.Shift)
	y0 := s.header(a, "‹ Clock", "")
	DrawStringTop(c, Bold, "p."+label+": which paragraph are you in?", 330, StatusBarH+38, 0)
	if s.page > 0 {
		s.button(c, image.Rect(a.W-420, StatusBarH+18, a.W-230, StatusBarH+98), "‹ p."+s.x.paperLabel(s.page-1, s.b.Shift), false, func() { s.step(a, -1) })
	}
	if s.page < len(s.x.pages)-1 {
		s.button(c, image.Rect(a.W-210, StatusBarH+18, a.W-30, StatusBarH+98), "p."+s.x.paperLabel(s.page+1, s.b.Shift)+" ›", false, func() { s.step(a, 1) })
	}
	blocks, from := s.pageParas(s.page)
	noted := map[int]bool{}
	for _, m := range a.Store.MarginForArticle(s.def.ID) {
		noted[m.Para] = true
	}
	rows := (a.H - y0 - 100) / paraRowH
	y := y0 + 16
	for k := s.rowTop; k < len(blocks) && k < s.rowTop+rows; k++ {
		b, off := blocks[k], from[k]
		r := image.Rect(30, y, a.W-30, y+paraRowH)
		text := strings.Join(strings.Fields(s.def.Paras[b])[off:], " ")
		if off > 0 {
			text = "… " + text
		}
		f, g := Body, uint8(50)
		if s.def.kindOf(b) == "h" {
			f, g = Bold, 0
		}
		wrapDrawN(c, f, text, 90, y+22, a.W-420, 2, g)
		if noted[b] {
			DrawStringTop(c, Small, "your notes", a.W-260, y+30, 90)
		}
		HLine(c, 60, a.W-60, r.Max.Y-1, 1, 210)
		w := s.x.start[b] + off
		s.hit(r, func() {
			s.fix(a, w)
			s.openPara(a, b)
		})
		y += paraRowH
	}
	if len(blocks) > s.rowTop+rows {
		s.button(c, image.Rect(a.W/2-200, a.H-90, a.W/2+200, a.H-20), "More on this page", false, func() {
			s.rowTop += rows
			a.Render(RefreshAuto)
		})
	} else if s.rowTop > 0 {
		s.button(c, image.Rect(a.W/2-200, a.H-90, a.W/2+200, a.H-20), "Top of this page", false, func() {
			s.rowTop = 0
			a.Render(RefreshAuto)
		})
	}
}

// ---- one paragraph, a margin to write in ----------------------------------------

func (s *Paper) openPara(a *App, b int) {
	s.para, s.chunk = b, 0
	s.view = pvPara
	a.Render(RefreshFull)
}

const paperGrey = 165

func (s *Paper) renderPara(a *App, c *image.RGBA) {
	applyReader()
	f := rdBody
	top, bottom := StatusBarH+40, a.H-90
	s.colL = 220
	s.colR = min(s.colL+1000, a.W-470)
	colW := s.colR - s.colL
	pi := s.para

	// back, and where this is in the book
	back := image.Rect(20, StatusBarH+16, 190, StatusBarH+96)
	DrawStringTop(c, Bold, "‹ Clock", back.Min.X+10, back.Min.Y+20, 0)
	s.hit(back.Inset(-10), func() { s.back(a) })

	words, _ := LayoutWords(f, s.def.Paras[pi], s.colL, 0, colW)
	nLines := 0
	if len(words) > 0 {
		nLines = (words[len(words)-1].R.Min.Y)/f.Line + 1
	}
	avail := (bottom - top) / f.Line
	ctx := 2
	if nLines+2*ctx+1 > avail {
		ctx = 0
	}
	per := max(1, avail-2*ctx)
	s.chunks = max(1, (nLines+per-1)/per)
	if s.chunk < 0 {
		s.chunk = s.chunks - 1
	}
	s.chunk = clamp(s.chunk, 0, s.chunks-1)
	firstLine := s.chunk * per
	shown := min(per, nLines-firstLine)
	// centre what is shown, context and all
	before, after := 0, 0
	if ctx > 0 && s.chunk == 0 {
		before = ctx
	}
	if ctx > 0 && s.chunk == s.chunks-1 {
		after = ctx
	}
	blockH := (before+shown+after)*f.Line + boolInt(before > 0)*f.Line/2 + boolInt(after > 0)*f.Line/2
	y := top + max(0, (bottom-top-blockH)/2)

	// the end of the paragraph before, in grey
	if before > 0 {
		if p := s.neighbour(pi, -1); p >= 0 {
			pw, _ := LayoutWords(f, s.def.Paras[p], s.colL, 0, colW)
			last := (pw[len(pw)-1].R.Min.Y)/f.Line + 1
			for _, w := range pw {
				l := w.R.Min.Y / f.Line
				if l >= last-before {
					DrawString(c, f, w.S, w.R.Min.X+Measure(f, " ")/2, y+(l-(last-before))*f.Line+f.Asc, paperGrey)
				}
			}
		}
		y += before*f.Line + f.Line/2
	}

	// the paragraph itself
	s.words = s.words[:0]
	space := Measure(f, " ")
	for i, w := range words {
		l := w.R.Min.Y / f.Line
		if l < firstLine || l >= firstLine+shown {
			continue
		}
		dy := y + (l-firstLine)*f.Line - w.R.Min.Y
		w.R = w.R.Add(image.Pt(0, dy))
		w.B += dy
		pw := pageWord{Word: w, Idx: s.x.start[pi] + i, Para: pi}
		s.words = append(s.words, pw)
		g := uint8(0)
		if s.def.kindOf(pi) == "h" {
			g = 0
		}
		DrawString(c, f, w.S, w.R.Min.X+space/2, w.B, g)
	}
	// where the printed pages turn: the page in the gutter beside its line
	gx := 40
	labelled := false
	for j, ps := range s.x.pages {
		if ps < s.x.start[pi] || ps >= s.x.start[pi+1] {
			continue
		}
		for _, w := range s.words {
			if w.Idx == ps {
				DrawStringTop(c, Bold, "p."+s.x.paperLabel(j, s.b.Shift), gx, w.R.Min.Y+(f.Line-Bold.Line)/2, 0)
				if ps > s.x.start[pi] {
					FillRect(c, image.Rect(w.R.Min.X+space/2-8, w.R.Min.Y+6, w.R.Min.X+space/2-5, w.R.Max.Y-6), 120)
				}
				if w.R.Min.Y <= s.words[0].R.Min.Y {
					labelled = true
				}
			}
		}
	}
	if !labelled && len(s.words) > 0 {
		j := s.x.pageAt(s.words[0].Idx)
		DrawStringTop(c, Bold, "p."+s.x.paperLabel(j, s.b.Shift), gx, s.words[0].R.Min.Y+(f.Line-Bold.Line)/2, 120)
	}
	y += shown * f.Line

	// the start of the next, in grey
	if after > 0 {
		y += f.Line / 2
		if p := s.neighbour(pi, 1); p >= 0 {
			nw, _ := LayoutWords(f, s.def.Paras[p], s.colL, 0, colW)
			for _, w := range nw {
				if l := w.R.Min.Y / f.Line; l < after {
					DrawString(c, f, w.S, w.R.Min.X+space/2, y+l*f.Line+f.Asc, paperGrey)
				}
			}
		}
	}

	// the margin, and what is written in it
	mx := s.colR + 40
	VLine(c, mx-20, top, bottom, 1, 215)
	s.drawNotes(a, c)
	foot := "Write in the margin with the pen  ·  page buttons: next / previous paragraph  ·  hold for the clock"
	if s.chunks > 1 {
		foot = fmt.Sprintf("Part %d of %d of this paragraph  ·  ", s.chunk+1, s.chunks) + foot
	}
	DrawStringTop(c, Small, Clip(Small, foot, a.W-80), 40, a.H-70, 120)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// neighbour is the nearest paragraph with text before (d=-1) or after.
func (s *Paper) neighbour(pi, d int) int {
	for p := pi + d; p >= 0 && p < len(s.def.Paras); p += d {
		if strings.TrimSpace(s.def.Paras[p]) != "" && s.def.kindOf(p) != "img" {
			return p
		}
	}
	return -1
}

// drawNotes draws the ink tied to the words on screen (the same notes the
// screen reader shows beside this paragraph).
func (s *Paper) drawNotes(a *App, c *image.RGBA) {
	idx := map[int]*pageWord{}
	for i := range s.words {
		idx[s.words[i].Idx] = &s.words[i]
	}
	for _, mi := range a.Store.MarginForArticle(s.def.ID) {
		if len(mi.Pts) == 0 {
			continue
		}
		lh := max(mi.LH, 1)
		var pts [][3]int
		for _, p := range mi.Pts {
			w, ok := idx[p[0]]
			if !ok {
				pts = nil
				break
			}
			dy := w.R.Dy()
			var x int
			switch p[1] {
			case 0:
				x = w.R.Min.X + p[2]*w.R.Dx()/1000
			case 1:
				x = s.colL - p[2]*dy/lh
			case 2:
				x = s.colR + p[2]*dy/lh
			default:
				x = w.R.Min.X + p[2]*dy/lh
			}
			pts = append(pts, [3]int{clamp(x, 4, a.W-4), w.R.Min.Y + p[3]*dy/1000, p[5]})
		}
		if len(pts) > 0 {
			InkStroke(c, pts, func(p [3]int) (float64, float64) { return float64(p[0]), float64(p[1]) }, 1, c.Bounds())
		}
	}
}

// inkTouch: the pen writing in the margin. Reports whether it took the event.
func (s *Paper) inkTouch(a *App, t Touch) bool {
	c := a.D.Canvas()
	switch t.Kind {
	case TouchDown:
		if t.X < s.colR+16 || t.Y < StatusBarH+20 || len(s.words) == 0 {
			return false
		}
		s.inkOn, s.inkCur, s.nib, s.pen = true, nil, Nib{}, inkPen{}
		p := s.nib.Point(t.X, t.Y, t.Pressure, t.T)
		s.inkCur = append(s.inkCur, p)
		s.dirty = s.dirty.Union(s.pen.add(c, float64(t.X), float64(t.Y), inkW(p[2]), c.Bounds()))
		return true
	case TouchMove:
		if !s.inkOn || len(s.inkCur) == 0 {
			return false
		}
		p := s.nib.Point(t.X, t.Y, t.Pressure, t.T)
		s.inkCur = append(s.inkCur, p)
		s.dirty = s.dirty.Union(s.pen.add(c, float64(t.X), float64(t.Y), inkW(p[2]), c.Bounds()))
		if time.Since(s.flush) >= inkFlushEvery {
			a.D.Refresh(s.dirty, RefreshPen)
			s.dirty = image.Rectangle{}
			s.flush = time.Now()
		}
		return true
	case TouchUp:
		if !s.inkOn || len(s.inkCur) == 0 {
			return false
		}
		s.dirty = s.dirty.Union(s.pen.end(c, c.Bounds()))
		a.D.Refresh(s.dirty, RefreshPen)
		stroke := s.inkCur
		s.inkCur = nil
		if mi, ok := s.toMargin(stroke); ok {
			a.Store.AddMargin(mi)
		}
		s.dirty = image.Rect(s.colR, StatusBarH, a.W, a.H) // settled on the next tick
		return true
	}
	return false
}

// toMargin ties a stroke to the line beside it: the first word of the line
// nearest where the pen landed, in the reader's own format (right margin,
// kind 2), so the screen reader draws it beside the same paragraph.
func (s *Paper) toMargin(stroke [][3]int) (MarginInk, bool) {
	if len(stroke) == 0 || len(s.words) == 0 {
		return MarginInk{}, false
	}
	y0 := stroke[0][1]
	anc := s.words[0]
	best := 1 << 30
	for _, w := range s.words {
		if d := abs((w.R.Min.Y+w.R.Max.Y)/2 - y0); d < best || (d == best && w.R.Min.X < anc.R.Min.X) {
			best, anc = d, w
		}
	}
	for _, w := range s.words { // the line's first word
		if w.R.Min.Y == anc.R.Min.Y && w.Idx < anc.Idx {
			anc = w
		}
	}
	lh := anc.R.Dy()
	pts := make([][6]int, len(stroke))
	for i, p := range stroke {
		pts[i] = [6]int{anc.Idx, 2, p[0] - s.colR, (p[1] - anc.R.Min.Y) * 1000 / lh, anc.R.Min.Y, p[2]}
	}
	return MarginInk{Article: s.def.ID, Para: s.para, Anchored: true, AnchorWord: anc.Idx, Pts: pts, LH: lh}, true
}

// ---- the page numbers of the owner's copy ---------------------------------------

func (s *Paper) renderCheck(a *App, c *image.RGBA) {
	y0 := s.header(a, "‹ Back", "Your copy's page numbers")
	i := s.x.checkPage()
	x := 90
	w := a.W - 180
	y := y0 + 50
	DrawStringTop(c, Body, "Find this in your copy. It's the start of a chapter, so it's easy to spot:", x, y, 60)
	y += Body.Line + 24
	y = wrapDrawN(c, pfIt, "“"+s.x.sentence(s.x.pages[i], 30)+"”", x, y, w, 3, 0)
	y += 30
	ebook := s.x.paperLabel(i, 0)
	DrawStringTop(c, Body, "The ebook has it on page "+ebook+". What page is it on in yours?", x, y, 60)
	y += Body.Line + 30
	// − [number] +
	cx := a.W / 2
	num := s.x.paperLabel(i, s.shift)
	nw := Measure(pfHuge, num)
	DrawStringTop(c, pfHuge, num, cx-nw/2, y-30, 0)
	bh := 150
	s.button(c, image.Rect(cx-nw/2-260, y+100, cx-nw/2-60, y+100+bh), "−", false, func() { s.step(a, -1) })
	s.button(c, image.Rect(cx+nw/2+60, y+100, cx+nw/2+260, y+100+bh), "+", false, func() { s.step(a, 1) })
	by := a.H - 170
	if s.shift != 0 {
		s.button(c, image.Rect(x, by, x+420, by+100), "Same as the ebook", false, func() {
			s.shift = 0
			a.Render(RefreshAuto)
		})
	}
	s.button(c, image.Rect(a.W-x-420, by, a.W-x, by+100), "That's right", true, func() {
		s.b.Shift, s.b.Checked = s.shift, true
		a.Store.Event("paper_pages", s.def.ID, map[string]any{"shift": s.shift}) // for servers from before "paper"
		s.ps.publish(a.Store, s.def.ID)
		s.ps.save()
		s.view = pvClock
		a.Render(RefreshFull)
	})
	DrawStringTop(c, Small, "Page buttons count up and down", x, a.H-40, 120)
}
