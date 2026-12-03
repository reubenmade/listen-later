package main

import (
	"fmt"
	"image"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Pieces every variant shows: the book as a strip, the resume card, and the
// "one sentence for next time" pad.

// BookStrip draws the whole book as a bar: chapters as ticks, what has been
// read solid, tonight's span hatched, and dots above it at given positions.
func BookStrip(c *image.RGBA, a *App, r image.Rectangle, tonight [2]Pos, dots []Pos) {
	b := a.Book
	total := float64(max(1, b.TotalWords()))
	xAt := func(p Pos) int { return r.Min.X + int(float64(r.Dx())*float64(b.WordAt(p))/total) }
	kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 2, 0)
	read := a.St.S.Pos
	if a.St.S.Open != nil {
		read = a.St.S.Open.From
	}
	kit.FillRect(c, image.Rect(r.Min.X, r.Min.Y, xAt(read), r.Max.Y), 0)
	if tonight[1].B > 0 {
		x0, x1 := xAt(tonight[0]), xAt(tonight[1])
		for x := x0; x < x1; x++ {
			for y := r.Min.Y; y < r.Max.Y; y++ {
				if (x+y)%10 < 4 {
					kit.PutPx(c, x, y, 0)
				}
			}
		}
	}
	for _, ch := range b.Chapters {
		x := xAt(Pos{ch.First, 0})
		kit.FillRect(c, image.Rect(x, r.Max.Y, x+2, r.Max.Y+14), 0)
	}
	for _, d := range dots {
		x := xAt(d)
		kit.FillRect(c, image.Rect(x-6, r.Min.Y-24, x+6, r.Min.Y-12), 0)
	}
}

// ResumeCard: where to pick up, in the book's own words. Returns y below.
func ResumeCard(c *image.RGBA, a *App, y int) int {
	b := a.Book
	p := a.St.S.Pos
	label := b.PageAt(p)
	kit.DrawString(c, T.Tag, "RESUME AT", 80, y, 0)
	kit.DrawString(c, T.Huge, "p."+a.St.PaperPage(label), 70, y+150, 0)
	ch := b.ChapterOf(p.B)
	kit.DrawString(c, T.UIBold, Clip(T.UIBold, ch.Label(), ScreenW-160), 80, y+215, 0)
	y = Wrap(c, T.BodyIt, "“"+b.Words(p, 26)+"…”", 80, y+250, ScreenW-160, 60)
	return y
}

// LastSession is a one-line account of the previous session.
func LastSession(a *App) string {
	ss := a.St.S.Sessions
	if len(ss) == 0 {
		return "First session."
	}
	s := ss[len(ss)-1]
	b := a.Book
	day := s.End.Format("Monday")
	if now().Sub(s.End) < 20*time.Hour {
		day = "earlier today"
	}
	return fmt.Sprintf("Last time, %s: %s, pp.%s–%s.", day, Clock(s.Minutes()),
		a.St.PaperPage(b.PageAt(s.From)), a.St.PaperPage(b.PageAt(s.To)))
}

// LastSentence returns the latest "one sentence for next time", if any.
func LastSentence(a *App) *InkNote {
	for i := len(a.St.S.Notes) - 1; i >= 0; i-- {
		if a.St.S.Notes[i].Kind == "sentence" {
			return &a.St.S.Notes[i]
		}
	}
	return nil
}

// DrawInkIn fits strokes inside r (scaling down only), top-left aligned.
func DrawInkIn(c *image.RGBA, strokes [][]kit.InkPt, r image.Rectangle) {
	bb := StrokesBounds(strokes)
	if bb.Empty() {
		return
	}
	sc := 1.0
	if bb.Dx() > r.Dx() {
		sc = float64(r.Dx()) / float64(bb.Dx())
	}
	if float64(bb.Dy())*sc > float64(r.Dy()) {
		sc = float64(r.Dy()) / float64(bb.Dy())
	}
	at := image.Pt(r.Min.X-int(float64(bb.Min.X)*sc), r.Min.Y-int(float64(bb.Min.Y)*sc))
	DrawStrokes(c, strokes, at, sc, 0)
}

// Sentence is the closing pad: one handwritten sentence that opens the next
// session. A page button (or Done) finishes, ink or not.
type Sentence struct {
	a    *App
	pad  *InkPad
	Then func()
	btns Buttons
	tap  Tapper
}

func NewSentence(a *App, then func()) *Sentence {
	return &Sentence{a: a, Then: then, pad: NewInkPad(a, image.Rect(60, 320, ScreenW-60, 1200))}
}

func (s *Sentence) Render(c *image.RGBA) {
	Header(c, "BEFORE YOU GO", "")
	kit.DrawString(c, T.Head, "One sentence for next time", 80, 230, 0)
	kit.DrawString(c, T.UISmall, "What you're carrying away, or what to look for. It opens the next session.", 80, 285, 80)
	for y := 440; y < 1200; y += 120 {
		kit.HLine(c, 80, ScreenW-80, y, 1, 190)
	}
	s.btns = Buttons{{R: image.Rect(ScreenW/2-180, 1300, ScreenW/2+180, 1400), Label: "Done", Style: BtnFilled, Act: s.done}}
	s.btns.Draw(c)
	kit.DrawCentered(c, T.UISmall, "or press a page button · skip by leaving it blank", 0, ScreenW, 1460, 100)
}

func (s *Sentence) done() {
	if !s.pad.Empty() {
		s.a.St.S.Notes = append(s.a.St.S.Notes, InkNote{ID: s.a.St.ID("s"), B: s.a.St.S.Pos.B, Strokes: s.pad.Relative(image.Pt(0, 0)), At: now(), Variant: s.a.Variant, Kind: "sentence"})
		s.a.St.Save()
		s.a.Log("sentence", nil)
	}
	s.Then()
}

func (s *Sentence) Touch(t kit.Touch) bool {
	if t.Pen && s.pad.Touch(t) {
		return true
	}
	if x, y, ok := s.tap.Feed(t); ok {
		return s.btns.Tap(x, y)
	}
	return false
}
func (s *Sentence) Key(code int) {
	if code > 0 {
		s.done()
	}
}
func (s *Sentence) Step() {}

// Bookmark is the closing screen that stays on the table (and the sleep
// screen): where you are, and your sentence. Any tap goes home.
type Bookmark struct {
	a   *App
	tap Tapper
}

func (k *Bookmark) Render(c *image.RGBA) { k.a.SleepScreen(c) }
func (k *Bookmark) Touch(t kit.Touch) bool {
	if _, _, ok := k.tap.Feed(t); ok {
		k.a.Home()
		return true
	}
	return false
}
func (k *Bookmark) Key(code int) {
	if code > 0 {
		k.a.Home()
	}
}
func (k *Bookmark) Step() {}

// SleepScreen marks the bookmark screen as its own sleep screen.
func (k *Bookmark) SleepScreen(c *image.RGBA) bool { return false }
