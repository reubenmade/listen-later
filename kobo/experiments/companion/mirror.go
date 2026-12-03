package main

import (
	"fmt"
	"image"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Mirror is the shared "mirror page": exactly one print page per screen, the
// same words the owner has open on paper, set to fill the column so each
// paragraph sits at about the height it does on the paper. Picking "the
// paragraph I'm on" becomes tapping where it is.
//
//   - finger tap on a paragraph: select → highlight → clear
//   - pen anywhere: ink, no mode; anchored to the paragraph beside it
//   - pen side button + tap: a star on the paragraph
//   - page buttons: previous / next print page
//
// Any ink or mark is a hard position fix, reported through OnFix.
type Mirror struct {
	a      *App
	Page   string // ebook page label
	Banner string // optional line under the header ("20:31 — something here?")
	Ruled  int    // a block to rule as "this one" (−1 none)
	// TopH reserves a strip above the page drawn by DrawTop (Pad shows the
	// scribble being placed there).
	TopH    int
	DrawTop func(c *image.RGBA, r image.Rectangle)
	// Pick, if set, replaces select/highlight: a tap on a paragraph picks it.
	Pick func(block int)
	// CloseLabel replaces the × (e.g. "next").
	CloseLabel string
	// NoInk turns the pen off (when the page is only for picking).
	NoInk bool
	// extraTap sees finger taps first (controls drawn in the top strip).
	extraTap func(x, y int) bool

	OnClose func()
	OnFix   func(p Pos, why string)
	// Only, if set, limits page turns to these pages (Clicker's spread).
	Only []string
	// IdleClose closes the page by itself this long after the pen was last
	// near (Glance), 0 = never.
	IdleClose time.Duration

	col     Column
	face    kit.Face
	sel     int
	pad     *InkPad
	padDown bool
	lastPen time.Time
	turns   int
	btns    Buttons
	tap     Tapper
}

const (
	mirTop    = 120
	mirBottom = 1580
	mirX0     = 70
	mirX1     = 1000
	marginX0  = 1030
	marginX1  = 1244
)

func NewMirror(a *App, page string) *Mirror {
	m := &Mirror{a: a, Page: page, sel: -1, Ruled: -1, lastPen: now()}
	m.layout()
	return m
}

// layout sets the page at the largest size (30 → 20 px) that fits it whole.
func (m *Mirror) layout() {
	b := m.a.Book
	from, _ := b.PageStart(m.Page)
	stop := b.PageEnd(m.Page)
	top := m.pageTop()
	r := image.Rect(mirX0, top, mirX1, mirBottom)
	for px := 30; px >= 20; px-- {
		f := BodyAt(px, false)
		col := Layout(b, from, r, ColOpts{Face: f, Stop: &stop, ParaGap: f.Line / 4})
		m.col, m.face = col, f
		if col.End == stop {
			return
		}
	}
}

func (m *Mirror) pageTop() int {
	top := mirTop
	if m.Banner != "" {
		top += 70
	}
	return top + m.TopH
}

func (m *Mirror) Render(c *image.RGBA) {
	a, b := m.a, m.a.Book
	m.layout()
	from, _ := b.PageStart(m.Page)
	ch := b.ChapterOf(from.B)
	paper := a.St.PaperPage(m.Page)

	// header
	kit.DrawString(c, T.UIBold, "p."+paper, 40, 62, 0)
	hx := 40 + kit.Measure(T.UIBold, "p."+paper) + 24
	chLabel := ch.Title
	if ch.N > 0 {
		chLabel = fmt.Sprintf("%d · %s", ch.N, ch.Title)
	}
	kit.DrawString(c, T.UISmall, Clip(T.UISmall, chLabel, 560), hx, 62, 70)
	closeB := Btn{R: image.Rect(ScreenW-130, 16, ScreenW-30, 90), Label: "×", Face: &T.Big, Act: m.close}
	if m.CloseLabel != "" {
		closeB = Btn{R: image.Rect(ScreenW-230, 16, ScreenW-30, 90), Label: m.CloseLabel, Style: BtnFilled, Act: m.close}
	}
	m.btns = Buttons{{R: image.Rect(closeB.R.Min.X-150, 16, closeB.R.Min.X-20, 90), Label: "123", Act: m.keypad}, closeB}
	m.btns.Draw(c)
	kit.HLine(c, 30, ScreenW-30, 104, 2, 0)
	if m.Banner != "" {
		kit.FillRect(c, image.Rect(30, 112, ScreenW-30, 172), 0)
		kit.DrawString(c, T.UIBold, Clip(T.UIBold, m.Banner, ScreenW-100), 50, 154, 255)
	}
	if m.DrawTop != nil && m.TopH > 0 {
		y0 := m.pageTop() - m.TopH
		m.DrawTop(c, image.Rect(30, y0, ScreenW-30, y0+m.TopH-20))
		kit.HLine(c, 30, ScreenW-30, y0+m.TopH-14, 1, 150)
	}

	// the page
	m.col.Draw(c, b, DrawOpts{
		Bar: func(bl int) bool { return a.St.HasMark(bl, "highlight") || bl == m.Ruled },
	})
	for _, lb := range m.col.Blocks {
		if lb.B == m.sel {
			kit.FillRect(c, image.Rect(lb.R.Min.X-22, lb.R.Min.Y+4, lb.R.Min.X-18, lb.R.Max.Y-4), 0)
		}
		gx := lb.R.Min.X - 62
		for _, k := range []struct{ kind, glyph string }{{"star", "*"}, {"question", "?"}, {"disagree", "!"}} {
			if a.St.HasMark(lb.B, k.kind) {
				kit.DrawString(c, T.UIBold, k.glyph, gx, lb.R.Min.Y+m.face.Asc+6, 0)
				break
			}
		}
	}
	if len(m.col.Blocks) > 0 {
		first := m.col.Blocks[0]
		if len(first.Words) > 0 && first.Words[0].Off > 0 {
			kit.DrawString(c, T.UIBold, "‹", 34, first.Words[0].B, 120) // continues from the last page
		}
	}

	// the margin, with this page's earlier ink
	kit.FillRect(c, image.Rect(marginX0-16, mirTop, marginX0-14, mirBottom), 200)
	for _, lb := range m.col.Blocks {
		for _, n := range a.St.NotesFor(lb.B) {
			if n.Kind == "sentence" || (n.Kind == "pad" && !n.Placed) {
				continue
			}
			if n.Page == "" || n.Page == m.Page {
				DrawStrokes(c, n.Strokes, lb.R.Min, 1, 0)
			}
		}
	}

	// footer: this chapter's pages as ticks
	m.footer(c, ch)
}

func (m *Mirror) footer(c *image.RGBA, ch *Chapter) {
	b := m.a.Book
	first := b.PageIndex(ch.Page)
	end := b.PageIndex(b.PageAt(Pos{b.ChapterEnd(ch.N) - 1, 0}))
	if first < 0 || end < first {
		return
	}
	n := end - first + 1
	w := min(60, (ScreenW-160)/max(1, n))
	x := (ScreenW - w*n) / 2
	cur := b.PageIndex(m.Page)
	for i := 0; i < n; i++ {
		r := image.Rect(x+i*w+4, 1612, x+(i+1)*w-4, 1652)
		if first+i == cur {
			kit.FillRect(c, r, 0)
		} else {
			kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 2, 150)
		}
	}
}

func (m *Mirror) close() {
	m.commitInk()
	if m.OnClose != nil {
		m.OnClose()
		return
	}
	m.a.Pop()
}

func (m *Mirror) keypad() {
	m.commitInk()
	m.a.Push(NewPagePicker(m.a, "Which page?", m.Page, func(label string) {
		m.Page = label
		m.sel = -1
		m.a.Pop()
	}))
}

func (m *Mirror) Touch(t kit.Touch) bool {
	pen := t.Pen && !t.Button
	if t.Kind == kit.TouchHover {
		m.lastPen = now()
		return true
	}
	if m.NoInk {
		pen = false
	}
	if pen || (m.padDown && t.Kind != kit.TouchDown) {
		if t.Kind == kit.TouchDown && t.Y < mirTop {
			return m.fingerTap(t) // the pen can press buttons too
		}
		if m.pad == nil {
			m.pad = NewInkPad(m.a, image.Rect(0, m.pageTop(), ScreenW, mirBottom))
		}
		m.lastPen = now()
		m.padDown = t.Kind != kit.TouchUp
		return m.pad.Touch(t)
	}
	if t.Pen && t.Button && t.Kind == kit.TouchUp {
		if bl, _ := m.col.Hit(t.X, t.Y); bl >= 0 {
			m.a.St.ToggleMark(bl, "star", m.a.Variant)
			m.a.Log("mark", map[string]any{"kind": "star", "b": bl})
			m.fix(bl, "star")
			m.repaint(kit.RefreshAuto)
		}
		return true
	}
	return m.fingerTap(t)
}

func (m *Mirror) fingerTap(t kit.Touch) bool {
	x, y, ok := m.tap.Feed(t)
	if !ok {
		return false
	}
	if m.btns.Tap(x, y) {
		return true
	}
	if m.extraTap != nil && m.extraTap(x, y) {
		return true
	}
	bl, _ := m.col.Hit(x, y)
	if bl < 0 || !m.a.Book.IsText(bl) {
		return false
	}
	if m.Pick != nil {
		m.Ruled = bl
		m.Pick(bl)
		return true
	}
	switch {
	case m.a.St.HasMark(bl, "highlight"):
		m.a.St.ToggleMark(bl, "highlight", m.a.Variant)
		m.sel = -1
	case m.sel == bl:
		m.a.St.ToggleMark(bl, "highlight", m.a.Variant)
		m.a.Log("mark", map[string]any{"kind": "highlight", "b": bl})
		m.fix(bl, "highlight")
	default:
		m.sel = bl
	}
	m.repaint(kit.RefreshAuto)
	return true
}

func (m *Mirror) fix(bl int, why string) {
	if m.OnFix != nil {
		m.OnFix(Pos{bl, 0}, why)
		return
	}
	m.a.St.AddFix(Pos{bl, 0}, why)
}

// commitInk files the ink written since the last commit: each stroke goes to
// the paragraph whose vertical span holds its first point (margin strokes
// included), stored relative to that paragraph's top-left.
func (m *Mirror) commitInk() {
	if m.pad == nil || m.pad.Empty() {
		m.pad = nil
		return
	}
	groups := map[int][][]kit.InkPt{}
	var order []int
	for _, s := range m.pad.Strokes() {
		if len(s) == 0 {
			continue
		}
		bl := m.blockAtY(s[0].Y)
		if bl < 0 {
			continue
		}
		if _, ok := groups[bl]; !ok {
			order = append(order, bl)
		}
		groups[bl] = append(groups[bl], s)
	}
	for _, bl := range order {
		r, _ := m.col.BlockRect(bl)
		var rel [][]kit.InkPt
		for _, s := range groups[bl] {
			var rs []kit.InkPt
			for _, p := range s {
				rs = append(rs, kit.InkPt{X: p.X - r.Min.X, Y: p.Y - r.Min.Y, R: p.R})
			}
			rel = append(rel, rs)
		}
		m.a.St.S.Notes = append(m.a.St.S.Notes, InkNote{ID: m.a.St.ID("ink"), B: bl, Strokes: rel, At: now(), Variant: m.a.Variant, Kind: "margin", Page: m.Page})
		m.a.Log("ink", map[string]any{"b": bl, "page": m.Page, "strokes": len(rel)})
		m.fix(bl, "ink")
	}
	m.a.St.Save()
	m.pad = nil
}

// blockAtY is the paragraph beside y (nearest by vertical distance).
func (m *Mirror) blockAtY(y int) int {
	best, bestD := -1, 1<<30
	for _, lb := range m.col.Blocks {
		d := 0
		if y < lb.R.Min.Y {
			d = lb.R.Min.Y - y
		} else if y > lb.R.Max.Y {
			d = y - lb.R.Max.Y
		}
		if d < bestD && m.a.Book.IsText(lb.B) {
			best, bestD = lb.B, d
		}
	}
	return best
}

func (m *Mirror) repaint(mode kit.RefreshMode) {
	m.commitInk()
	m.a.Redraw(mode)
}

func (m *Mirror) Key(code int) {
	b := m.a.Book
	i := b.PageIndex(m.Page)
	switch code {
	case keyPageForward:
		i++
	case keyPageBack:
		i--
	default:
		return
	}
	if i < 0 || i >= len(b.Pages) {
		return
	}
	next := b.Pages[i]
	if len(m.Only) > 0 && !contains(m.Only, next) {
		return
	}
	m.commitInk()
	m.Page, m.sel = next, -1
	m.turns++
	mode := kit.RefreshAuto
	if m.turns%8 == 0 {
		mode = kit.RefreshFull
	}
	m.a.Redraw(mode)
}

func (m *Mirror) Step() {
	if m.pad != nil && !m.padDown && !m.pad.Empty() && now().Sub(m.lastPen) > 800*time.Millisecond {
		r := StrokesBounds(m.pad.Strokes())
		m.commitInk()
		m.a.RefreshRect(r.Inset(-8), kit.RefreshAuto)
	}
	if m.IdleClose > 0 && m.pad == nil && now().Sub(m.lastPen) > m.IdleClose {
		m.lastPen = now()
		m.close()
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Busy: ink is waiting to be filed, or the pen is close (stay awake).
func (m *Mirror) Busy() bool { return m.pad != nil || now().Sub(m.lastPen) < 10*time.Second }
