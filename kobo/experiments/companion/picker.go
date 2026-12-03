package main

import (
	"fmt"
	"image"
	"strconv"

	"github.com/reubenmade/kobo-pkm/kit"
)

// PagePicker is the one "where are you" screen every variant uses: the guess
// in big type (a page button accepts it), a dial of the pages around it (one
// tap corrects), and a keypad already holding the guess's leading digits
// (usually one more tap). Pages are shown as the owner's paper copy numbers
// them; callers get ebook labels back.
type PagePicker struct {
	a      *App
	Prompt string
	Guess  string // ebook label
	Sub    string // a line under the guess (e.g. the page's first words)
	Lead   string // above the guess (default "I think you're on")
	Done   func(label string)
	Spread int // tiles either side (default 6)

	kp   Keypad
	btns Buttons
	tap  Tapper
}

func NewPagePicker(a *App, prompt, guess string, done func(string)) *PagePicker {
	p := &PagePicker{a: a, Prompt: prompt, Guess: guess, Done: done, Spread: 6}
	p.kp.Hint = "or type the page"
	paper := a.St.PaperPage(guess)
	if len(paper) >= 2 && PageNumber(paper) > 0 {
		p.kp.Value = paper[:len(paper)-1] // "17_": one digit to go
	}
	p.kp.OnDone = func(n int) {
		label := a.St.EbookPage(n)
		if _, ok := a.Book.PageStart(label); ok {
			p.finish(label)
		} else {
			p.kp.Value = ""
			p.kp.Hint = fmt.Sprintf("no page %d — try again", n)
			a.Redraw(kit.RefreshAuto)
		}
	}
	return p
}

func (p *PagePicker) finish(label string) {
	p.a.Log("locate", map[string]any{"guess": p.Guess, "page": label})
	p.Done(label)
}

func (p *PagePicker) Render(c *image.RGBA) {
	a, b := p.a, p.a.Book
	y := Header(c, p.Prompt, "")
	paper := a.St.PaperPage(p.Guess)
	lead := p.Lead
	if lead == "" {
		lead = "I think you're on"
	}
	kit.DrawCentered(c, T.UI, lead, 0, ScreenW, y+70, 60)
	kit.DrawCentered(c, T.Huge, "p."+paper, 0, ScreenW, y+230, 0)
	sub := p.Sub
	if sub == "" {
		if pos, ok := b.PageStart(p.Guess); ok {
			sub = "which begins “" + b.Words(pos, 7) + "…”"
		}
	}
	if kit.Measure(T.SmallIt, sub) <= ScreenW-120 {
		kit.DrawCentered(c, T.SmallIt, sub, 0, ScreenW, y+300, 60)
	} else {
		ey := Wrap(c, T.SmallIt, sub, 100, y+268, ScreenW-200, 60)
		y += ey - (y + 268) - T.SmallIt.Line
	}
	p.btns = Buttons{{R: image.Rect(ScreenW/2-200, y+330, ScreenW/2+200, y+420), Label: "Yes, p." + paper, Style: BtnFilled, Act: func() { p.finish(p.Guess) }}}

	// the dial
	dy := y + 470
	i := b.PageIndex(p.Guess)
	n := 2*p.Spread + 1
	tw := (ScreenW - 80) / n
	for k := 0; k < n; k++ {
		j := i - p.Spread + k
		if j < 0 || j >= len(b.Pages) || j == i {
			continue
		}
		label := b.Pages[j]
		r := image.Rect(40+k*tw+3, dy, 40+(k+1)*tw-3, dy+90)
		f := T.UIBold
		if len(label) > 3 {
			f = T.Tag
		}
		p.btns = append(p.btns, Btn{R: r, Label: a.St.PaperPage(label), Face: &f, Act: func() { p.finish(label) }})
	}
	p.btns.Draw(c)

	p.kp.R = image.Rect(250, dy+150, ScreenW-250, min(ScreenH-60, dy+150+1000))
	p.kp.Draw(c)
}

func (p *PagePicker) Touch(t kit.Touch) bool {
	x, y, ok := p.tap.Feed(t)
	if !ok {
		return false
	}
	if p.btns.Tap(x, y) {
		return true
	}
	if p.kp.Tap(x, y) {
		if p.a.top() == Screen(p) { // still here: show the digit
			kit.FillRect(p.a.C, p.kp.R, 255)
			p.kp.Draw(p.a.C)
			p.a.RefreshRect(p.kp.R, kit.RefreshAuto)
		}
		return true
	}
	return false
}

// Key: a page button accepts the guess.
func (p *PagePicker) Key(code int) {
	if code == keyPageForward || code == keyPageBack {
		p.finish(p.Guess)
	}
}
func (p *PagePicker) Step() {}

// ---- calibration ---------------------------------------------------------------

// Calibrate checks the owner's paper copy against the ebook's page numbers
// once: "open to where chapter 2 starts — what page is that?". Any difference
// becomes a constant shift.
func Calibrate(a *App, then func()) Screen {
	b := a.Book
	ch := b.Chapters[min(2, len(b.Chapters)-1)]
	p := NewPagePicker(a, "First, your copy", ch.Page, func(label string) {
		a.St.S.PageShift = PageNumber(label) - PageNumber(ch.Page)
		a.St.S.Calibrated = true
		a.St.Save()
		a.Log("calibrate", map[string]any{"shift": a.St.S.PageShift})
		then()
	})
	p.Lead = "In the ebook it starts on"
	p.Sub = fmt.Sprintf("Open your paper copy to where “%s” starts. Same page? Tap yes — or tap or type the page your copy shows.", ch.Title)
	p.kp.Value = ""
	p.Spread = 6
	return p
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }
