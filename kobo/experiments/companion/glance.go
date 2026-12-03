package main

import (
	"fmt"
	"image"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Glance — locate first, by inference. The device is furniture: position is
// worked out from time and pace, never asked during the session. Bring the
// pen and the page you're probably on is already there to write beside. A
// finger tap anywhere is a "knock": something here, deal with it later. At
// the end, one tap confirms the page; knocks are then placed by
// interpolation and offered back.

func init() {
	register(Variant{
		ID:      "glance",
		Name:    "Glance",
		Tagline: "Never asks where you are. Bring the pen and your page is there.",
		Pitch:   "Works out your page from time and pace. Tap to knock (something here), pick it up at the end. One tap to confirm the page when you stop.",
		Open:    func(a *App) Screen { return &GlanceOpen{a: a} },
		Sim:     simGlance,
	})
}

// ---- G1: the opening ----------------------------------------------------------

type GlanceOpen struct {
	a    *App
	btns Buttons
	tap  Tapper
}

func (g *GlanceOpen) Render(c *image.RGBA) {
	a := g.a
	Header(c, "GLANCE", now().Format("Mon 2 Jan · 15:04"))
	y := 170
	if n := LastSentence(a); n != nil {
		kit.DrawString(c, T.Tag, "YOU WROTE, LAST TIME", 80, y, 0)
		DrawInkIn(c, n.Strokes, image.Rect(80, y+20, ScreenW-80, y+400))
		y += 450
	}
	kit.DrawString(c, T.UI, LastSession(a), 80, y, 70)
	y = ResumeCard(c, a, y+80)
	g.btns = Buttons{
		{R: image.Rect(80, ScreenH-260, ScreenW/2+60, ScreenH-140), Label: "Begin reading", Style: BtnFilled, Act: g.begin},
		{R: image.Rect(ScreenW/2+100, ScreenH-260, ScreenW-80, ScreenH-140), Label: "Different page", Act: g.other},
		{R: image.Rect(80, ScreenH-110, 300, ScreenH-40), Label: "‹ doors", Style: BtnBare, Act: g.a.Home},
	}
	g.btns.Draw(c)
	kit.DrawString(c, T.UISmall, "or press a page button to begin", ScreenW/2+100, ScreenH-60, 100)
}

func (g *GlanceOpen) begin() {
	g.a.St.StartSession("glance")
	g.a.Log("session_start", map[string]any{"page": g.a.Book.PageAt(g.a.St.S.Pos)})
	g.a.Replace(&GlanceFace{a: g.a})
}

func (g *GlanceOpen) other() {
	a := g.a
	a.Push(NewPagePicker(a, "Where are you starting?", a.Book.PageAt(a.St.S.Pos), func(label string) {
		p, _ := a.Book.PageStart(label)
		a.St.SetPos(p, true)
		a.Pop()
	}))
}

func (g *GlanceOpen) Touch(t kit.Touch) bool {
	if x, y, ok := g.tap.Feed(t); ok {
		return g.btns.Tap(x, y)
	}
	return false
}
func (g *GlanceOpen) Key(code int) {
	if code > 0 {
		g.begin()
	}
}
func (g *GlanceOpen) Step() {}

// ---- G2: the face (the whole session) -----------------------------------------

// GlanceFace is drawn once and is then true until the session ends: a start
// time and a timetable, never a counter, so it stays right while the device
// sleeps.
type GlanceFace struct {
	a     *App
	tap   Tapper
	hover time.Time // when the pen came into range
	knock image.Rectangle
}

const faceRows = 6

func (g *GlanceFace) Render(c *image.RGBA) {
	a, b := g.a, g.a.Book
	s := a.St.S.Open
	if s == nil {
		return
	}
	Header(c, "GLANCE · SESSION "+fmt.Sprint(len(a.St.S.Sessions)+1), "")
	kit.DrawString(c, T.UI, "began", 80, 200, 80)
	kit.DrawString(c, T.Big, s.Start.Format("15:04"), 190, 210, 0)

	// the timetable: clock time → where you'll probably be
	kit.DrawString(c, T.Tag, "IF YOU KEEP READING", 80, 320, 0)
	y := 350
	prevCh := b.ChapterOf(s.From.B).N
	for i := 1; i <= faceRows; i++ {
		t := s.Start.Add(time.Duration(i*15) * time.Minute)
		p := a.St.GuessAt(b, t)
		kit.DrawString(c, T.Big, t.Format("15:04"), 80, y+80, 0)
		kit.DrawString(c, T.Big, "p."+a.St.PaperPage(b.PageAt(p)), 420, y+80, 0)
		if ch := b.ChapterOf(p.B); ch.N != prevCh {
			kit.DrawString(c, T.UI, fmt.Sprintf("ch.%d starts p.%s", ch.N, a.St.PaperPage(ch.Page)), 760, y+72, 60)
			prevCh = ch.N
		}
		kit.HLine(c, 80, ScreenW-80, y+110, 1, 200)
		y += 120
	}

	// the book, with tonight's likely span and the knocks so far
	var dots []Pos
	for _, k := range s.Knocks {
		dots = append(dots, k.Guess)
	}
	end := a.St.GuessAt(b, s.Start.Add(faceRows*15*time.Minute))
	BookStrip(c, a, image.Rect(80, 1200, ScreenW-80, 1250), [2]Pos{s.From, end}, dots)
	kit.DrawString(c, T.UISmall, plural(len(s.Knocks), "knock", "knocks")+" so far", 80, 1320, 80)

	kit.HLine(c, 80, ScreenW-80, 1500, 1, 0)
	kit.DrawString(c, T.UISmall, "finger: knock (something here)   ·   pen: write on your page", 80, 1560, 0)
	kit.DrawString(c, T.UISmall, "page button: done", 80, 1610, 0)
}

func (g *GlanceFace) Touch(t kit.Touch) bool {
	a := g.a
	if t.Pen {
		if t.Kind == kit.TouchHover {
			if g.hover.IsZero() {
				g.hover = now()
			}
			if now().Sub(g.hover) < 300*time.Millisecond {
				return true
			}
		}
		g.hover = time.Time{}
		g.openPage()
		return true
	}
	x, y, ok := g.tap.Feed(t)
	if !ok {
		return false
	}
	_ = x
	_ = y
	// a knock: logged at the guessed position; a dot is the only feedback
	s := a.St.S.Open
	p := a.St.Guess(a.Book)
	s.Knocks = append(s.Knocks, Knock{At: now(), Guess: p})
	a.St.Save()
	a.Log("knock", map[string]any{"guess": a.Book.PageAt(p)})
	kit.FillRect(a.C, image.Rect(80, 1150, ScreenW-80, 1190), 255)
	kit.FillRect(a.C, image.Rect(80, 1290, 600, 1340), 255)
	a.Redraw(kit.RefreshFast)
	return true
}

func (g *GlanceFace) openPage() {
	a := g.a
	p := a.St.Guess(a.Book)
	m := NewMirror(a, a.Book.PageAt(p))
	m.IdleClose = 25 * time.Second
	m.Banner = fmt.Sprintf("Probably p.%s — page buttons if not", a.St.PaperPage(m.Page))
	m.OnClose = func() { a.Pop() }
	a.Log("open_page", map[string]any{"guess": m.Page})
	a.Push(m)
}

func (g *GlanceFace) Key(code int) {
	if code > 0 {
		g.end()
	}
}

func (g *GlanceFace) end() {
	a, b := g.a, g.a.Book
	guess := b.PageAt(a.St.Guess(b))
	a.Push(NewPagePicker(a, "Done reading", guess, func(label string) {
		p, _ := b.PageStart(label)
		a.St.EndSession(p, true)
		a.Log("session_end", map[string]any{"page": label, "guess": guess})
		s := a.St.S.Sessions[len(a.St.S.Sessions)-1]
		next := func() { a.Reset(NewSentence(a, func() { a.Reset(&Bookmark{a: a}) })) }
		reviewKnocks(a, s, 0, next)
	}))
}

func (g *GlanceFace) Step() {
	if !g.hover.IsZero() && now().Sub(g.hover) >= 300*time.Millisecond {
		g.hover = time.Time{}
		g.openPage()
	}
}

// reviewKnocks offers each knock back on its interpolated page (at most six):
// tap the paragraph it was about to highlight it, or write beside it.
func reviewKnocks(a *App, s Session, i int, done func()) {
	if i >= len(s.Knocks) || i >= 6 {
		done()
		return
	}
	k := s.Knocks[i]
	p := Interp(a.Book, s, k.At)
	m := NewMirror(a, a.Book.PageAt(p))
	m.Banner = fmt.Sprintf("Knock %d of %d · %s — tap what it was about", i+1, min(6, len(s.Knocks)), k.At.Format("15:04"))
	m.CloseLabel = "next ›"
	m.Pick = func(bl int) { pickHighlight(a, m, bl) }
	m.OnClose = func() { reviewKnocks(a, s, i+1, done) }
	a.Reset(m)
}

// pickHighlight: in a review, one tap marks the paragraph (a second clears it).
func pickHighlight(a *App, m *Mirror, bl int) {
	on := a.St.ToggleMark(bl, "highlight", a.Variant)
	a.Log("mark", map[string]any{"kind": "highlight", "b": bl, "on": on, "review": true})
	m.Ruled = -1
	a.Redraw(kit.RefreshAuto)
}

// ---- simulator scenario -----------------------------------------------------------

func simGlance(h *Harness) {
	a := h.A
	// a sentence from last time, so the opening shows one
	pad := NewInkPad(a, image.Rect(0, 0, ScreenW, ScreenH))
	_ = pad
	a.St.S.Notes = append(a.St.S.Notes, InkNote{ID: "s0", Kind: "sentence", Strokes: fakeHandwriting(3, 700)})
	a.Redraw(kit.RefreshFull)
	h.Snap("open")
	h.Key(keyPageForward)
	h.Snap("face")
	h.Wait(12 * time.Minute)
	h.Tap(600, 800) // knock
	h.Snap("face-knocked")
	h.Wait(9 * time.Minute)
	// the pen comes near: hover, then the page opens
	h.Hover(900, 900, 910, 905, false)
	h.Wait(400 * time.Millisecond)
	h.Snap("pen-opens-page")
	// write in the margin beside the third paragraph
	m := a.top().(*Mirror)
	if len(m.col.Blocks) > 2 {
		r := m.col.Blocks[2].R
		h.Write(image.Pt(marginX0+10, r.Min.Y+30), Scribble(300), Scribble(240))
		h.Write(image.Pt(r.Min.X, r.Min.Y+m.face.Line-6), Underline(500))
	}
	h.Wait(time.Second)
	h.Snap("page-inked")
	h.Wait(30 * time.Second) // pen gone: back to the face by itself
	h.Snap("face-again")
	h.Wait(14 * time.Minute)
	h.Tap(600, 800)
	h.Wait(5 * time.Minute)
	h.Key(keyPageForward)
	h.Snap("end-picker")
	h.Key(keyPageForward) // accept the guess
	h.Snap("knock-1")
	if m, ok := a.top().(*Mirror); ok && len(m.col.Blocks) > 3 {
		h.TapRect(m.col.Blocks[3].R)
		h.Snap("knock-1-picked")
	}
	h.Tap(ScreenW-130, 50)
	h.Snap("knock-2")
	h.Tap(ScreenW-130, 50)
	h.Snap("sentence")
	h.Write(image.Pt(120, 500), Scribble(500), Scribble(300))
	h.Write(image.Pt(120, 620), Scribble(700))
	h.Tap(ScreenW/2, 1350)
	h.Snap("bookmark")
}

// fakeHandwriting is n lines of scribble w wide, for the simulator.
func fakeHandwriting(lines, w int) [][]kit.InkPt {
	var out [][]kit.InkPt
	for l := 0; l < lines; l++ {
		x := 0
		for x < w-80 {
			ww := 60 + (x*7+l*13)%140
			var s []kit.InkPt
			for _, p := range Scribble(ww) {
				s = append(s, kit.InkPt{X: x + p.X, Y: l*110 + 60 + p.Y, R: 3})
			}
			out = append(out, s)
			x += ww + 30
		}
	}
	return out
}
