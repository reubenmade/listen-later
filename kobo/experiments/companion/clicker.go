package main

import (
	"fmt"
	"image"
	"sort"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Clicker — locate by counting. Each time you turn a leaf, click the forward
// button without looking. Position is exact to the spread with nothing asked,
// and the click times give a dwell map: where you slowed down. A finger tap
// flags the open spread; the pen opens it to write on. At the end: a short
// report and a pass over the spreads you flagged or lingered on.

func init() {
	register(Variant{
		ID:      "clicker",
		Name:    "Clicker",
		Tagline: "Click a button every time you turn a leaf. It always knows the spread.",
		Pitch:   "Exact position without asking, plus where you slowed down. Tap to flag a spread; at the end, revisit the flagged and the slowest ones.",
		Open:    func(a *App) Screen { return &ClickIn{a: a} },
		Sim:     simClicker,
	})
}

// spreadOf is the open spread holding an ebook page: left is the even paper
// page, right the odd one (as books are printed).
func spreadOf(a *App, label string) (left, right string) {
	n := PageNumber(a.St.PaperPage(label))
	if n <= 0 {
		return label, label
	}
	if n%2 == 1 {
		n--
	}
	return a.St.EbookPage(n), a.St.EbookPage(n + 1)
}

func (a *App) spreadLabel(left string) string {
	l, r := a.St.PaperPage(left), a.St.PaperPage(left)
	if n := PageNumber(l); n > 0 {
		r = fmt.Sprint(n + 1)
	}
	return l + "–" + r
}

// ---- opening -------------------------------------------------------------------

type ClickIn struct {
	a    *App
	btns Buttons
	tap  Tapper
}

func (s *ClickIn) Render(c *image.RGBA) {
	a := s.a
	Header(c, "CLICKER", now().Format("Mon 2 Jan · 15:04"))
	kit.DrawString(c, T.UI, LastSession(a), 80, 200, 70)
	y := ResumeCard(c, a, 300)
	y += 80
	kit.DrawString(c, T.Tag, "HOW IT WORKS", 80, y, 0)
	y = Wrap(c, T.UI, "Turn a leaf, click the forward button. That's all. Back button undoes a click. Finger tap flags the spread you're on; the pen opens it. Hold forward to stop.", 80, y+20, ScreenW-160, 40)
	s.btns = Buttons{
		{R: image.Rect(80, ScreenH-260, ScreenW/2+60, ScreenH-140), Label: "Start", Style: BtnFilled, Act: s.start},
		{R: image.Rect(ScreenW/2+100, ScreenH-260, ScreenW-80, ScreenH-140), Label: "Different page", Act: s.other},
		{R: image.Rect(80, ScreenH-110, 300, ScreenH-40), Label: "‹ doors", Style: BtnBare, Act: a.Home},
	}
	s.btns.Draw(c)
}

func (s *ClickIn) start() {
	a := s.a
	a.St.StartSession("clicker")
	left, _ := spreadOf(a, a.Book.PageAt(a.St.S.Pos))
	a.St.S.Open.Leaves = []Leaf{{At: now(), Left: left}}
	a.St.Save()
	a.Log("session_start", map[string]any{"page": left})
	a.Reset(&Floor{a: a})
}

func (s *ClickIn) other() {
	a := s.a
	a.Push(NewPagePicker(a, "Where are you starting?", a.Book.PageAt(a.St.S.Pos), func(label string) {
		p, _ := a.Book.PageStart(label)
		a.St.SetPos(p, true)
		a.Pop()
	}))
}

func (s *ClickIn) Touch(t kit.Touch) bool {
	if x, y, ok := s.tap.Feed(t); ok {
		return s.btns.Tap(x, y)
	}
	return false
}
func (s *ClickIn) Key(code int) {
	if code > 0 {
		s.start()
	}
}
func (s *ClickIn) Step() {}

// ---- the floor (the session) ------------------------------------------------------

type Floor struct {
	a       *App
	tap     Tapper
	fwdDown time.Time
	held    bool
}

const (
	tallyTop = 140
	tallyBot = 760
	barW     = 96
	barH     = 34
)

func (f *Floor) leaves() []Leaf { return f.a.St.S.Open.Leaves }
func (f *Floor) cur() Leaf      { l := f.leaves(); return l[len(l)-1] }

func (f *Floor) Render(c *image.RGBA) {
	a, b := f.a, f.a.Book
	s := a.St.S.Open
	Header(c, fmt.Sprintf("CLICKER · began %s", s.Start.Format("15:04")), "")
	// the tally: one bar per leaf, piling up from the bottom
	for i := range f.leaves()[1:] {
		f.drawBar(c, i)
	}
	// the open spread, big
	cur := f.cur()
	l, r := a.St.PaperPage(cur.Left), ""
	if n := PageNumber(l); n > 0 {
		r = fmt.Sprint(n + 1)
	}
	kit.FillRect(c, image.Rect(ScreenW/2-1, 830, ScreenW/2+1, 1150), 0)
	kit.DrawCentered(c, T.Huge, l, 0, ScreenW/2, 1060, 0)
	kit.DrawCentered(c, T.Huge, r, ScreenW/2, ScreenW/2, 1060, 0)
	if cur.Notch {
		kit.DrawCentered(c, T.UIBold, "flagged", 0, ScreenW, 1130, 0)
	}
	// the chapter, page by page: word count as height (dense pages are tall),
	// pages done filled, the open spread boxed
	f.terrain(c, image.Rect(80, 1220, ScreenW-80, 1460))
	kit.HLine(c, 80, ScreenW-80, 1530, 1, 0)
	kit.DrawString(c, T.UISmall, "forward: turned a leaf  ·  back: undo  ·  hold forward: stop", 80, 1580, 0)
	kit.DrawString(c, T.UISmall, "finger: flag this spread  ·  pen: open it", 80, 1625, 0)
	_ = b
}

// barRect places bar i of the tally (10 a row, rows stacking upward).
func barRect(i int) image.Rectangle {
	row, col := i/10, i%10
	x := 80 + col*(barW+14)
	y := tallyBot - (row+1)*(barH+12)
	return image.Rect(x, y, x+barW, y+barH)
}

func (f *Floor) drawBar(c *image.RGBA, i int) {
	lv := f.leaves()[i+1]
	r := barRect(i)
	if r.Min.Y < tallyTop {
		return
	}
	if lv.Gap {
		kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 3, 0)
	} else {
		kit.FillRect(c, r, 0)
	}
	if lv.Notch {
		kit.FillRect(c, image.Rect(r.Min.X+r.Dx()/2-8, r.Min.Y, r.Min.X+r.Dx()/2+8, r.Min.Y+14), 255)
	}
}

func (f *Floor) terrain(c *image.RGBA, r image.Rectangle) {
	a, b := f.a, f.a.Book
	from, _ := b.PageStart(f.cur().Left)
	ch := b.ChapterOf(from.B)
	first := b.PageIndex(ch.Page)
	last := b.PageIndex(b.PageAt(Pos{b.ChapterEnd(ch.N) - 1, 0}))
	if first < 0 || last < first {
		return
	}
	n := last - first + 1
	w := min(56, r.Dx()/n)
	curI := b.PageIndex(f.cur().Left)
	words := func(j int) int {
		p, _ := b.PageStart(b.Pages[j])
		return b.WordAt(b.PageEnd(b.Pages[j])) - b.WordAt(p)
	}
	most := 1
	for j := first; j <= last; j++ {
		most = max(most, words(j))
	}
	for k := 0; k < n; k++ {
		j := first + k
		h := 20 + (r.Dy()-60)*words(j)/most
		br := image.Rect(r.Min.X+k*w+3, r.Max.Y-40-h, r.Min.X+(k+1)*w-3, r.Max.Y-40)
		if j < curI {
			kit.FillRect(c, br, 0)
		} else {
			kit.Frame(c, br.Min.X, br.Min.Y, br.Dx(), br.Dy(), 2, 0)
		}
		if j == curI || j == curI+1 {
			kit.Frame(c, br.Min.X-3, r.Min.Y, br.Dx()+6, r.Dy()-34, 3, 0)
		}
	}
	left := last - curI - 1
	kit.DrawString(c, T.UISmall, Clip(T.UISmall, ch.Label(), 680), r.Min.X, r.Max.Y+10, 0)
	if left > 0 {
		s := fmt.Sprintf("%s to the end of the chapter", plural((left+1)/2, "leaf", "leaves"))
		kit.DrawString(c, T.UISmall, s, r.Max.X-kit.Measure(T.UISmall, s), r.Max.Y+10, 0)
	}
	_ = a
}

func (f *Floor) Key(code int) {
	switch code {
	case keyPageForward:
		f.fwdDown, f.held = now(), false
	case -keyPageForward:
		if f.held {
			return
		}
		f.leaf()
	case keyPageBack:
		f.undo()
	}
}

func (f *Floor) Step() {
	if !f.fwdDown.IsZero() && !f.held && now().Sub(f.fwdDown) > 700*time.Millisecond {
		f.held = true
		f.fwdDown = time.Time{}
		f.stop()
	}
}

// leaf: the reader turned a leaf; the next spread is open.
func (f *Floor) leaf() {
	a, b := f.a, f.a.Book
	f.fwdDown = time.Time{}
	s := a.St.S.Open
	if s == nil {
		return
	}
	last := f.cur()
	if now().Sub(last.At) < 1500*time.Millisecond && len(s.Leaves) > 1 {
		return // a bounce
	}
	i := b.PageIndex(last.Left)
	if i < 0 || i+2 >= len(b.Pages) {
		return
	}
	lv := Leaf{At: now(), Left: b.Pages[i+2]}
	// a long gap probably hides a missed click: draw this bar hollow
	if d := f.intervals(); len(d) >= 3 {
		sort.Float64s(d)
		if now().Sub(last.At).Seconds() > 2.2*d[len(d)/2] {
			lv.Gap = true
		}
	}
	s.Leaves = append(s.Leaves, lv)
	p, _ := b.PageStart(lv.Left)
	s.Fixes = append(s.Fixes, Fix{At: now(), Pos: p, Why: "leaf"})
	a.St.Save()
	a.Log("leaf", map[string]any{"left": lv.Left, "gap": lv.Gap})
	a.Redraw(kit.RefreshFast)
}

func (f *Floor) intervals() []float64 {
	var d []float64
	lv := f.leaves()
	for i := 1; i < len(lv); i++ {
		d = append(d, lv[i].At.Sub(lv[i-1].At).Seconds())
	}
	return d
}

func (f *Floor) undo() {
	s := f.a.St.S.Open
	if s == nil || len(s.Leaves) <= 1 {
		return
	}
	s.Leaves = s.Leaves[:len(s.Leaves)-1]
	if len(s.Fixes) > 0 {
		s.Fixes = s.Fixes[:len(s.Fixes)-1]
	}
	f.a.St.Save()
	f.a.Log("unleaf", nil)
	f.a.Redraw(kit.RefreshAuto)
}

func (f *Floor) Touch(t kit.Touch) bool {
	a := f.a
	if t.Pen && t.Kind == kit.TouchDown {
		f.open()
		return true
	}
	if t.Pen {
		return true
	}
	if _, _, ok := f.tap.Feed(t); ok {
		s := a.St.S.Open
		lv := &s.Leaves[len(s.Leaves)-1]
		lv.Notch = !lv.Notch
		a.St.Save()
		a.Log("flag", map[string]any{"left": lv.Left, "on": lv.Notch})
		a.Redraw(kit.RefreshFast)
		return true
	}
	return false
}

// open: the pen came down; the open spread is there to write on.
func (f *Floor) open() {
	a := f.a
	l, r := spreadOf(a, f.cur().Left)
	m := NewMirror(a, l)
	m.Only = []string{l, r}
	m.Banner = "Spread " + a.spreadLabel(l) + " · page buttons switch sides"
	m.OnClose = func() { a.Pop() }
	a.Push(m)
}

func (f *Floor) stop() {
	a, b := f.a, f.a.Book
	s := a.St.S.Open
	gaps := 0
	for _, lv := range s.Leaves {
		if lv.Gap {
			gaps++
		}
	}
	counted := f.cur().Left
	finish := func(label string) {
		p, _ := b.PageStart(label)
		a.St.EndSession(p, true)
		a.Log("session_end", map[string]any{"page": label, "corrected": label != counted})
		a.Reset(&ClickReport{a: a, s: a.St.S.Sessions[len(a.St.S.Sessions)-1]})
	}
	if gaps == 0 {
		finish(f.cur().Left)
		return
	}
	p := NewPagePicker(a, "Check the count", f.cur().Left, finish)
	p.Sub = fmt.Sprintf("%s looked long — maybe a missed click. Which page are you on?", plural(gaps, "gap", "gaps"))
	a.Push(p)
}

// ---- the report ---------------------------------------------------------------------

type ClickReport struct {
	a    *App
	s    Session
	btns Buttons
	tap  Tapper
}

type dwell struct {
	left string
	secs float64
	flag bool
}

// dwells: time spent on each spread (until the next click).
func dwells(s Session) []dwell {
	var out []dwell
	for i := 0; i < len(s.Leaves); i++ {
		end := s.End
		if i+1 < len(s.Leaves) {
			end = s.Leaves[i+1].At
		}
		out = append(out, dwell{s.Leaves[i].Left, end.Sub(s.Leaves[i].At).Seconds(), s.Leaves[i].Notch})
	}
	return out
}

func (r *ClickReport) Render(c *image.RGBA) {
	a, b, s := r.a, r.a.Book, r.s
	Header(c, "CLICKER · THE SESSION", s.End.Format("15:04"))
	ds := dwells(s)
	pages := PageNumber(b.PageAt(s.To)) - PageNumber(b.PageAt(s.From))
	words := b.WordAt(s.To) - b.WordAt(s.From)
	wpm := 0
	if s.Minutes() > 0 {
		wpm = int(float64(words) / s.Minutes())
	}
	y := 200
	row := func(k, v string) {
		kit.DrawString(c, T.UI, k, 80, y, 70)
		kit.DrawString(c, T.UIBold, v, 560, y, 0)
		y += 62
	}
	row("Read", fmt.Sprintf("pp.%s–%s  (%d pages)", a.St.PaperPage(b.PageAt(s.From)), a.St.PaperPage(b.PageAt(s.To)), pages))
	row("Time", Clock(s.Minutes()))
	row("Pace", fmt.Sprintf("%d words a minute", wpm))
	slow := -1
	for i, d := range ds {
		if slow < 0 || d.secs > ds[slow].secs {
			slow = i
		}
	}
	if slow >= 0 {
		row("Slowest spread", fmt.Sprintf("pp.%s · %s", a.spreadLabel(ds[slow].left), mmss(ds[slow].secs)))
	}
	flags := 0
	for _, d := range ds {
		if d.flag {
			flags++
		}
	}
	row("Flagged", plural(flags, "spread", "spreads"))

	// dwell chart: one bar per spread, the slowest inverted
	y += 40
	kit.DrawString(c, T.Tag, "TIME ON EACH SPREAD", 80, y, 0)
	top, bot := y+30, y+400
	most := 1.0
	for _, d := range ds {
		most = max(most, d.secs)
	}
	bw := min(80, (ScreenW-160)/max(1, len(ds)))
	for i, d := range ds {
		h := int(float64(bot-top) * d.secs / most)
		br := image.Rect(80+i*bw+4, bot-h, 80+(i+1)*bw-4, bot)
		if i == slow {
			kit.FillRect(c, br, 0)
		} else {
			kit.Frame(c, br.Min.X, br.Min.Y, br.Dx(), br.Dy(), 2, 0)
		}
		if d.flag {
			kit.DrawCentered(c, T.UIBold, "!", br.Min.X, br.Dx(), br.Min.Y-10, 0)
		}
		if bw >= 60 || i%2 == 0 {
			kit.DrawCentered(c, T.Tag, a.St.PaperPage(d.left), br.Min.X, br.Dx(), bot+34, 0)
		}
	}
	review := len(reviewSpreads(s))
	label := "Done"
	if review > 0 {
		label = fmt.Sprintf("Revisit %s", plural(review, "spread", "spreads"))
	}
	r.btns = Buttons{{R: image.Rect(ScreenW/2-260, 1380, ScreenW/2+260, 1490), Label: label, Style: BtnFilled, Act: r.next}}
	r.btns.Draw(c)
	kit.DrawCentered(c, T.UISmall, "the flagged spreads, then the slowest — anything you pencilled?", 0, ScreenW, 1550, 90)
}

func mmss(secs float64) string { return fmt.Sprintf("%d:%02d", int(secs)/60, int(secs)%60) }

// reviewSpreads: the flagged spreads, then the slowest unflagged one (≤5).
func reviewSpreads(s Session) []dwell {
	ds := dwells(s)
	var out []dwell
	for _, d := range ds {
		if d.flag {
			out = append(out, d)
		}
	}
	rest := append([]dwell(nil), ds...)
	sort.Slice(rest, func(i, j int) bool { return rest[i].secs > rest[j].secs })
	for _, d := range rest {
		if !d.flag && d.secs > 60 {
			out = append(out, d)
			break
		}
	}
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func (r *ClickReport) next() {
	a := r.a
	rs := reviewSpreads(r.s)
	var step func(i int)
	step = func(i int) {
		if i >= len(rs) {
			a.Reset(NewSentence(a, func() { a.Reset(&Bookmark{a: a}) }))
			return
		}
		d := rs[i]
		l, rt := spreadOf(a, d.left)
		m := NewMirror(a, l)
		m.Only = []string{l, rt}
		why := "flagged"
		if !d.flag {
			why = "slowest, " + mmss(d.secs)
		}
		m.Banner = fmt.Sprintf("%d of %d · pp.%s (%s) — anything pencilled?", i+1, len(rs), a.spreadLabel(l), why)
		m.CloseLabel = "next ›"
		m.Pick = func(bl int) { pickHighlight(a, m, bl) }
		m.OnClose = func() { step(i + 1) }
		a.Reset(m)
	}
	step(0)
}

func (r *ClickReport) Touch(t kit.Touch) bool {
	if x, y, ok := r.tap.Feed(t); ok {
		return r.btns.Tap(x, y)
	}
	return false
}
func (r *ClickReport) Key(code int) {
	if code > 0 {
		r.next()
	}
}
func (r *ClickReport) Step() {}

// ---- simulator scenario ----------------------------------------------------------------

func simClicker(h *Harness) {
	a := h.A
	h.Snap("open")
	h.Key(keyPageForward)
	h.Snap("floor-start")
	click := func(d time.Duration) {
		h.Wait(d)
		h.Key(keyPageForward)
		h.Key(-keyPageForward)
	}
	for i, d := range []int{150, 170, 160, 180, 155, 400, 165, 175} {
		click(time.Duration(d) * time.Second)
		if i == 3 {
			h.Tap(600, 400) // flag this spread
		}
	}
	h.Snap("floor-tally")
	h.Write(image.Pt(500, 900), Scribble(10)) // pen down: open the spread
	h.Snap("pen-opens-spread")
	h.Tap(ScreenW-80, 50)
	click(170 * time.Second)
	h.Wait(2 * time.Minute)
	h.Key(keyPageForward)
	h.Wait(time.Second) // held
	h.Snap("check-count")
	if p, ok := a.top().(*PagePicker); ok {
		p.Key(keyPageForward)
	}
	h.Snap("report")
	h.Key(keyPageForward)
	h.Snap("revisit-1")
	if m, ok := a.top().(*Mirror); ok && len(m.col.Blocks) > 2 {
		h.TapRect(m.col.Blocks[2].R)
		h.Snap("revisit-1-marked")
	}
}
