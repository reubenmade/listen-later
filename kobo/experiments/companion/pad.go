package main

import (
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Pad — write first, locate later. While reading, the Kobo is a blank pad:
// scribble whenever a thought comes, no finding the page, no choosing a
// paragraph. Each scribble is stamped with the time. At the end, say where
// you got to, and each scribble is placed: the time it was written puts it
// on a likely page, and if that page isn't obviously it, a few "had you read
// this yet?" questions bisect down to the paragraph.

func init() {
	register(Variant{
		ID:      "pad",
		Name:    "Pad",
		Tagline: "Scribble whenever. Afterwards it works out where each note belongs.",
		Pitch:   "No locating to write. At the end, each note lands on its paragraph from when you wrote it, or a few “read this yet?” questions narrow it down.",
		Open:    func(a *App) Screen { return &PadOpen{a: a} },
		Sim:     simPad,
	})
}

// unplaced: this book's pad notes not yet put on a paragraph.
func unplaced(a *App) []int {
	var out []int
	for i, n := range a.St.S.Notes {
		if n.Kind == "pad" && !n.Placed {
			out = append(out, i)
		}
	}
	return out
}

// ---- opening ------------------------------------------------------------------------

type PadOpen struct {
	a    *App
	btns Buttons
	tap  Tapper
}

func (s *PadOpen) Render(c *image.RGBA) {
	a := s.a
	Header(c, "PAD", now().Format("Mon 2 Jan · 15:04"))
	kit.DrawString(c, T.UI, LastSession(a), 80, 200, 70)
	y := ResumeCard(c, a, 300)
	if n := len(unplaced(a)); n > 0 {
		y += 60
		kit.DrawString(c, T.UIBold, plural(n, "note", "notes")+" from earlier still to place", 80, y, 0)
		s.btns = append(s.btns[:0], Btn{R: image.Rect(80, y+30, 520, y+120), Label: "Place them now", Act: func() { placeAll(a, unplaced(a), func() { a.Reset(&PadOpen{a: a}) }) }})
	} else {
		s.btns = s.btns[:0]
	}
	s.btns = append(s.btns,
		Btn{R: image.Rect(80, ScreenH-260, ScreenW/2+60, ScreenH-140), Label: "Begin reading", Style: BtnFilled, Act: s.begin},
		Btn{R: image.Rect(ScreenW/2+100, ScreenH-260, ScreenW-80, ScreenH-140), Label: "Different page", Act: s.other},
		Btn{R: image.Rect(80, ScreenH-110, 300, ScreenH-40), Label: "‹ doors", Style: BtnBare, Act: a.Home},
	)
	s.btns.Draw(c)
}

func (s *PadOpen) begin() {
	a := s.a
	a.St.StartSession("pad")
	a.Log("session_start", map[string]any{"page": a.Book.PageAt(a.St.S.Pos)})
	a.Reset(&Bench{a: a})
}

func (s *PadOpen) other() {
	a := s.a
	a.Push(NewPagePicker(a, "Where are you starting?", a.Book.PageAt(a.St.S.Pos), func(label string) {
		p, _ := a.Book.PageStart(label)
		a.St.SetPos(p, true)
		a.Pop()
	}))
}

func (s *PadOpen) Touch(t kit.Touch) bool {
	if x, y, ok := s.tap.Feed(t); ok {
		return s.btns.Tap(x, y)
	}
	return false
}
func (s *PadOpen) Key(code int) {
	if code > 0 {
		s.begin()
	}
}
func (s *PadOpen) Step() {}

// ---- the bench (the session) ------------------------------------------------------------

// Bench is a blank, faintly ruled pad. Strokes written within a few seconds
// of each other are one note, stamped with when it was begun. Three stamps on
// the right tag the latest note (or stand alone): ! push back, ? query,
// + yes.
type Bench struct {
	a      *App
	sheet  int
	pad    *InkPad
	down   bool
	began  time.Time // first stroke of the note being written
	lastUp time.Time
	btns   Buttons
	tap    Tapper
}

var (
	padArea  = image.Rect(40, 130, 1120, 1560)
	padStamp = []string{"!", "?", "+"}
)

func (b *Bench) Render(c *image.RGBA) {
	a := b.a
	s := a.St.S.Open
	Header(c, fmt.Sprintf("PAD · began %s · sheet %d", s.Start.Format("15:04"), b.sheet+1), "page button: done")
	for y := padArea.Min.Y + 96; y < padArea.Max.Y; y += 96 {
		kit.HLine(c, padArea.Min.X+20, padArea.Max.X-20, y, 1, 215)
	}
	for _, n := range a.St.S.Notes {
		if n.Kind == "pad" && !n.Placed && n.Sheet == b.sheet && !n.At.Before(s.Start) {
			DrawStrokes(c, n.Strokes, image.Pt(0, 0), 1, 0)
			if n.Tag != "" {
				bb := StrokesBounds(n.Strokes)
				x, y := padArea.Max.X-60, bb.Min.Y+30
				if bb.Empty() {
					y = n.tagY()
				}
				kit.DrawString(c, T.Big, n.Tag, x, y+40, 0)
			}
		}
	}
	b.btns = nil
	for i, t := range padStamp {
		t := t
		r := image.Rect(1150, 200+i*160, 1240, 330+i*160)
		b.btns = append(b.btns, Btn{R: r, Label: t, Face: &T.Big, Act: func() { b.stamp(t) }})
	}
	b.btns = append(b.btns, Btn{R: image.Rect(1150, 1400, 1240, 1540), Label: "new", Face: &T.UISmall, Act: b.newSheet})
	b.btns.Draw(c)
	kit.FillRect(c, image.Rect(1130, 130, 1132, 1560), 180)
	kit.DrawString(c, T.UISmall, "write anywhere · ! push back  ? query  + yes · new: a fresh sheet", 60, 1620, 80)
}

// tagY places a stand-alone stamp: a fresh line below the sheet's ink.
func (n InkNote) tagY() int { return padArea.Min.Y + 40 }

func (b *Bench) Touch(t kit.Touch) bool {
	a := b.a
	if t.Pen && t.Kind != kit.TouchHover {
		if b.pad == nil {
			b.pad = NewInkPad(a, padArea)
			b.began = now()
		}
		b.down = t.Kind != kit.TouchUp
		if t.Kind == kit.TouchUp {
			b.lastUp = now()
		}
		return b.pad.Touch(t)
	}
	if x, y, ok := b.tap.Feed(t); ok {
		return b.btns.Tap(x, y)
	}
	return false
}

// commit files the note being written (if any) with the time it was begun.
func (b *Bench) commit() *InkNote {
	if b.pad == nil || b.pad.Empty() {
		b.pad = nil
		return nil
	}
	a := b.a
	n := InkNote{ID: a.St.ID("pad"), B: -1, Strokes: b.pad.Relative(image.Pt(0, 0)), At: b.began, Variant: a.Variant, Kind: "pad", Sheet: b.sheet}
	a.St.S.Notes = append(a.St.S.Notes, n)
	a.St.Save()
	a.Log("pad_note", map[string]any{"strokes": len(n.Strokes), "sheet": b.sheet})
	b.pad = nil
	return &a.St.S.Notes[len(a.St.S.Notes)-1]
}

func (b *Bench) stamp(tag string) {
	a := b.a
	n := b.commit()
	if n == nil {
		// tag the latest note if it's under a minute old, else a bare stamp
		for i := len(a.St.S.Notes) - 1; i >= 0; i-- {
			m := &a.St.S.Notes[i]
			if m.Kind == "pad" && !m.Placed && now().Sub(m.At) < time.Minute {
				n = m
			}
			break
		}
	}
	if n == nil {
		a.St.S.Notes = append(a.St.S.Notes, InkNote{ID: a.St.ID("pad"), B: -1, At: now(), Variant: a.Variant, Kind: "pad", Sheet: b.sheet})
		n = &a.St.S.Notes[len(a.St.S.Notes)-1]
	}
	n.Tag = tag
	a.St.Save()
	a.Log("stamp", map[string]any{"tag": tag})
	a.Redraw(kit.RefreshAuto)
}

func (b *Bench) newSheet() {
	b.commit()
	b.sheet++
	b.a.Redraw(kit.RefreshFull)
}

func (b *Bench) Key(code int) {
	if code <= 0 {
		return
	}
	a, bk := b.a, b.a.Book
	b.commit()
	s := a.St.S.Open
	guess := bk.PageAt(a.St.Guess(bk))
	p := NewPagePicker(a, "Where did you get to?", guess, func(label string) {
		pos, _ := bk.PageStart(label)
		a.St.EndSession(pos, true)
		a.Log("session_end", map[string]any{"page": label, "guess": guess})
		var mine []int
		for i, n := range a.St.S.Notes {
			if n.Kind == "pad" && !n.Placed && !n.At.Before(s.Start) {
				mine = append(mine, i)
			}
		}
		placeAll(a, mine, func() { a.Reset(NewSentence(a, func() { a.Reset(&Bookmark{a: a}) })) })
	})
	a.Push(p)
}

// Step: a pause of 2.5 s after a pen-up closes the note.
func (b *Bench) Step() {
	if b.pad != nil && !b.down && !b.lastUp.IsZero() && now().Sub(b.lastUp) > 2500*time.Millisecond {
		b.commit()
	}
}

// ---- placing ------------------------------------------------------------------------------

// sessionAt finds the session a moment belongs to.
func sessionAt(a *App, t time.Time) (Session, bool) {
	for _, s := range a.St.S.Sessions {
		if !t.Before(s.Start) && !t.After(s.End) {
			return s, true
		}
	}
	return Session{}, false
}

// placeAll walks the notes one by one: likely page first, bisection on
// request.
func placeAll(a *App, idx []int, done func()) {
	var step func(i int)
	step = func(i int) {
		if i >= len(idx) {
			done()
			return
		}
		ni := idx[i]
		head := fmt.Sprintf("Note %d of %d", i+1, len(idx))
		next := func() { step(i + 1) }
		n := a.St.S.Notes[ni]
		s, ok := sessionAt(a, n.At)
		guess := a.St.S.Pos
		if ok {
			guess = Interp(a.Book, s, n.At)
		}
		a.Reset(placePage(a, ni, head, a.Book.PageAt(guess), s, next))
	}
	step(0)
}

// placePage shows the note above its likely page: tap the paragraph it's
// about.
func placePage(a *App, ni int, head, page string, s Session, next func()) *Mirror {
	n := a.St.S.Notes[ni]
	m := NewMirror(a, page)
	m.NoInk = true
	m.TopH = 200
	m.Banner = fmt.Sprintf("%s · written %s — tap the paragraph it's about", head, n.At.Format("15:04"))
	m.CloseLabel = "skip ›"
	m.DrawTop = func(c *image.RGBA, r image.Rectangle) {
		if n.Tag != "" {
			kit.DrawString(c, T.Big, n.Tag, r.Min.X+10, r.Min.Y+90, 0)
		}
		DrawInkIn(c, n.Strokes, image.Rect(r.Min.X+90, r.Min.Y+10, r.Max.X-300, r.Max.Y-10))
		b := Btn{R: image.Rect(r.Max.X-270, r.Min.Y+40, r.Max.X-10, r.Min.Y+140), Label: "Not sure?"}
		b.Draw(c)
	}
	m.Pick = func(bl int) {
		place(a, ni, bl, m.Page)
		next()
	}
	m.OnClose = func() {
		a.Log("place_skip", map[string]any{"note": n.ID})
		next()
	}
	// "Not sure?" lives in the top strip: route taps there before the page
	notSure := func() { a.Reset(NewBisect(a, ni, head, s, next)) }
	m.extraTap = func(x, y int) bool {
		top := m.pageTop() - m.TopH
		r := image.Rect(ScreenW-30-270, top+40, ScreenW-30-10, top+140)
		if image.Pt(x, y).In(r.Inset(-12)) {
			notSure()
			return true
		}
		return false
	}
	return m
}

// place pins a pad note to a paragraph: the ink is scaled to fit the margin
// beside it.
func place(a *App, ni, bl int, page string) {
	n := &a.St.S.Notes[ni]
	if len(n.Strokes) > 0 {
		bb := StrokesBounds(n.Strokes)
		w, h := float64(marginX1-marginX0-10), 260.0
		sc := min(1.0, w/float64(max(1, bb.Dx())), h/float64(max(1, bb.Dy())))
		ox := marginX0 + 6 - mirX0
		var out [][]kit.InkPt
		for _, st := range n.Strokes {
			var rs []kit.InkPt
			for _, p := range st {
				rs = append(rs, kit.InkPt{X: ox + int(float64(p.X-bb.Min.X)*sc), Y: int(float64(p.Y-bb.Min.Y) * sc), R: max(1, int(float64(p.R)*sc+0.5))})
			}
			out = append(out, rs)
		}
		n.Strokes = out
	}
	n.B, n.Page, n.Placed = bl, page, true
	if n.Tag != "" {
		kind := map[string]string{"!": "disagree", "?": "question", "+": "star"}[n.Tag]
		a.St.S.Marks = append(a.St.S.Marks, Mark{ID: a.St.ID("m"), B: bl, Kind: kind, At: now(), Variant: a.Variant})
	}
	a.St.Save()
	a.Log("place", map[string]any{"note": n.ID, "b": bl, "page": page})
}

// ---- bisection --------------------------------------------------------------------------

// Bisect narrows down where a note was written by recognition: show a line
// from the middle of the window — "when you wrote this, had you read this
// yet?" — and halve. The first probe is at the time-based guess, not the
// middle, so a good guess ends it in one or two questions.
type Bisect struct {
	a     *App
	ni    int
	head  string
	s     Session
	next  func()
	lo    int // words: read before the note
	hi    int // words: not yet read
	probe int
	asked int
	btns  Buttons
	tap   Tapper
}

const bisectDone = 450 // about a page

func NewBisect(a *App, ni int, head string, s Session, next func()) *Bisect {
	b := a.Book
	n := a.St.S.Notes[ni]
	x := &Bisect{a: a, ni: ni, head: head, s: s, next: next}
	if s.Start.IsZero() {
		x.lo, x.hi = 0, b.TotalWords()
		x.probe = b.WordAt(a.St.S.Pos)
	} else {
		x.lo, x.hi = b.WordAt(s.From), b.WordAt(s.To)+bisectDone
		x.probe = b.WordAt(Interp(b, s, n.At))
	}
	x.snapProbe()
	return x
}

// snapProbe moves the probe to the start of a sentence in a text paragraph,
// so what's shown reads as a recognisable line.
func (x *Bisect) snapProbe() {
	b := x.a.Book
	x.probe = clamp(x.probe, x.lo+1, max(x.lo+1, x.hi-1))
	p := b.PosAtWord(x.probe)
	for p.B < len(b.Blocks)-1 && !b.IsText(p.B) {
		p = Pos{p.B + 1, 0}
	}
	t := b.Blocks[p.B].T
	off := p.Off
	if i := strings.LastIndex(t[:clamp(off, 0, len(t))], ". "); i >= 0 {
		off = i + 2
	} else {
		off = 0
	}
	x.probe = b.WordAt(Pos{p.B, off})
}

func (x *Bisect) Render(c *image.RGBA) {
	a, b := x.a, x.a.Book
	n := a.St.S.Notes[x.ni]
	Header(c, x.head+" · narrowing it down", fmt.Sprintf("within %s", plural(max(1, (x.hi-x.lo)/385), "page", "pages")))
	DrawInkIn(c, n.Strokes, image.Rect(80, 140, ScreenW-80, 400))
	kit.DrawString(c, T.UI, "When you wrote this, had you already read…", 80, 500, 0)
	p := b.PosAtWord(x.probe)
	y := Wrap(c, T.Body, "“"+b.Words(p, 45)+"…”", 120, 560, ScreenW-240, 0)
	kit.DrawString(c, T.UISmall, "p."+a.St.PaperPage(b.PageAt(p)), 120, y+30, 100)
	bw := (ScreenW - 160 - 40) / 3
	x.btns = Buttons{
		{R: image.Rect(80, 1250, 80+bw, 1380), Label: "Read it", Style: BtnFilled, Act: func() { x.answer(true) }},
		{R: image.Rect(100+bw, 1250, 100+2*bw, 1380), Label: "Not yet", Style: BtnFilled, Act: func() { x.answer(false) }},
		{R: image.Rect(120+2*bw, 1250, ScreenW-80, 1380), Label: "Show page", Act: x.show},
	}
	x.btns.Draw(c)
	kit.DrawCentered(c, T.UISmall, fmt.Sprintf("%s so far · back button: skip this note", plural(x.asked, "question", "questions")), 0, ScreenW, 1460, 100)
}

func (x *Bisect) answer(read bool) {
	x.asked++
	if read {
		x.lo = x.probe
	} else {
		x.hi = x.probe
	}
	x.a.Log("bisect", map[string]any{"read": read, "lo": x.lo, "hi": x.hi})
	if x.hi-x.lo <= bisectDone {
		x.show()
		return
	}
	x.probe = (x.lo + x.hi) / 2
	x.snapProbe()
	x.a.Redraw(kit.RefreshAuto)
}

// show: the window is small enough — the page where it ends (the note was
// written just after reading up to there) is shown to pick from.
func (x *Bisect) show() {
	a, b := x.a, x.a.Book
	at := b.PosAtWord(x.lo + (x.hi-x.lo)/2)
	if x.hi-x.lo <= bisectDone {
		at = b.PosAtWord(x.lo)
	}
	m := placePage(a, x.ni, x.head, b.PageAt(at), x.s, x.next)
	a.Reset(m)
}

func (x *Bisect) Touch(t kit.Touch) bool {
	if px, py, ok := x.tap.Feed(t); ok {
		return x.btns.Tap(px, py)
	}
	return false
}

func (x *Bisect) Key(code int) {
	if code == keyPageBack {
		x.next()
	}
}
func (x *Bisect) Step() {}

// ---- simulator scenario ---------------------------------------------------------------------

func simPad(h *Harness) {
	a := h.A
	h.Snap("open")
	h.Key(keyPageForward)
	h.Snap("bench")
	h.Wait(9 * time.Minute)
	h.Write(image.Pt(100, 260), Scribble(520), Scribble(300))
	h.Write(image.Pt(100, 360), Scribble(380))
	h.Wait(3 * time.Second)
	h.Tap(1195, 425) // ? on that note
	h.Wait(16 * time.Minute)
	h.Write(image.Pt(100, 560), Scribble(700))
	h.Write(image.Pt(100, 650), Scribble(450))
	h.Wait(3 * time.Second)
	h.Snap("bench-notes")
	h.Wait(11 * time.Minute)
	h.Key(keyPageForward)
	h.Snap("where-to")
	h.Key(keyPageForward)
	h.Snap("place-1")
	if m, ok := a.top().(*Mirror); ok && len(m.col.Blocks) > 2 {
		h.TapRect(m.col.Blocks[2].R)
	}
	h.Snap("place-2")
	// not sure: bisect
	h.Tap(ScreenW-30-140, mirTop+70+90)
	h.Snap("bisect-1")
	h.Tap(250, 1310) // read it
	h.Snap("bisect-2")
	h.Tap(ScreenW/2, 1310) // not yet
	h.Snap("bisect-3")
	for i := 0; i < 6; i++ {
		if _, ok := a.top().(*Bisect); !ok {
			break
		}
		h.Tap(250, 1310)
	}
	h.Snap("bisect-landed")
	if m, ok := a.top().(*Mirror); ok && len(m.col.Blocks) > 1 {
		h.TapRect(m.col.Blocks[1].R)
	}
	h.Snap("sentence")
	h.Key(keyPageForward)
	// the placed notes on their page
	for _, n := range a.St.S.Notes {
		if n.Kind == "pad" && n.Placed {
			m := NewMirror(a, n.Page)
			a.Reset(m)
			h.Snap("placed-on-page")
			break
		}
	}
}

// Busy: a note is being written.
func (b *Bench) Busy() bool { return b.pad != nil }
