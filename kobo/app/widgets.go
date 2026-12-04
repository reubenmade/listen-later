package main

import (
	"image"
	"log"
	"strings"
	"time"
)

type Button struct {
	R     image.Rectangle
	Label string
	Bold  bool
	Fill  bool // black background, white text
	OnTap func()
}

func (b *Button) Draw(c *image.RGBA) {
	f := Body
	if b.Bold {
		f = Bold
	}
	if b.Fill {
		FillRect(c, b.R, 0)
	} else {
		FillRect(c, b.R, 255)
		StrokeRect(c, b.R, 3, 0)
	}
	g := uint8(0)
	if b.Fill {
		g = 255
	}
	tw := Measure(f, b.Label)
	DrawString(c, f, b.Label, b.R.Min.X+(b.R.Dx()-tw)/2, b.R.Min.Y+(b.R.Dy()+f.Asc)/2-4, g)
}

func hitButtons(a *App, t Touch, btns []*Button) bool {
	if t.Kind != TouchUp {
		return false
	}
	for _, b := range btns {
		if b.OnTap != nil && image.Pt(t.X, t.Y).In(b.R) {
			log.Printf("ui: button %q tapped at (%d,%d)", b.Label, t.X, t.Y)
			// Flash the button for tactile feedback on e-ink.
			InvertRect(a.D.Canvas(), b.R)
			a.D.Refresh(b.R, RefreshFast)
			b.OnTap()
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- keyboard

// Keyboard is the modal one-line text entry (a password, a reply, an
// answer): a title, a field, and the system keys (keys.go) under them.
type Keyboard struct {
	Title  string
	Text   string
	OnDone func(text string) // called with "" on cancel
	// Sentence: capitalise the start of sentences (prose, not passwords).
	Sentence bool
	rect     image.Rectangle
	keys     *Keys
	mic      dictation
	btns     []*Button
}

type kbKey struct {
	R     image.Rectangle
	Label string
	Code  string // the character, or: shift, sym, mic, space, bksp, enter
}

func NewKeyboard(a *App, title string, onDone func(string)) *Keyboard {
	k := &Keyboard{Title: title, OnDone: onDone}
	k.keys = NewKeys(a)
	k.keys.Enter = "DONE"
	k.keys.layout(a)
	k.rect = image.Rect(0, k.keys.Rect.Min.Y-136, a.W, a.H)
	k.keys.NeedSpace = func() bool { return textNeedsSpace(k.Text) }
	k.keys.Tail = func() string { return k.Text }
	k.keys.AutoCap = func() bool { return k.Sentence && capNext(k.Text) }
	k.keys.OnText = func(s string) image.Rectangle {
		k.Text += s
		return k.drawField(a)
	}
	k.keys.OnSwap = func(n int, s string) image.Rectangle {
		r := []rune(k.Text)
		k.Text = string(r[:max(len(r)-n, 0)]) + s
		return k.drawField(a)
	}
	k.keys.OnKey = func(code string) image.Rectangle {
		switch code {
		case "bksp":
			if r := []rune(k.Text); len(r) > 0 {
				k.Text = string(r[:len(r)-1])
			}
			return k.drawField(a)
		case "enter":
			k.finish(a, true)
		case "mic":
			k.mic.tap(a, func() { k.repaint(a) }, func(words string) {
				if k.Text != "" && !strings.HasSuffix(k.Text, " ") {
					k.Text += " "
				}
				k.Text += words
				k.repaint(a)
			})
		}
		return image.Rectangle{}
	}
	return k
}

func (k *Keyboard) Rect() image.Rectangle { return k.rect }

func (k *Keyboard) finish(a *App, save bool) {
	k.mic.end()
	a.CloseModal()
	if save {
		k.OnDone(strings.TrimSpace(k.Text))
	} else {
		k.OnDone("")
	}
}

func (k *Keyboard) repaint(a *App) {
	if a.modal != Modal(k) {
		return
	}
	k.Render(a)
	a.D.Refresh(k.rect, RefreshAuto)
}

func (k *Keyboard) fieldRect(a *App) image.Rectangle {
	return image.Rect(30, k.rect.Min.Y+64, a.W-30, k.rect.Min.Y+124)
}

// drawField repaints the text field and returns its area.
func (k *Keyboard) drawField(a *App) image.Rectangle {
	c := a.D.Canvas()
	fr := k.fieldRect(a)
	FillRect(c, fr, 255)
	StrokeRect(c, fr, 2, 0)
	txt := []rune(k.Text)
	for Measure(Bold, string(txt)+"_") > fr.Dx()-20 && len(txt) > 0 {
		txt = txt[1:]
	}
	DrawString(c, Bold, string(txt)+"_", fr.Min.X+10, fr.Min.Y+(fr.Dy()+Bold.Asc)/2-4, 0)
	return fr
}

func (k *Keyboard) Render(a *App) {
	c := a.D.Canvas()
	FillRect(c, k.rect, 255)
	HLine(c, 0, a.W, k.rect.Min.Y, 4, 0)
	line := k.Title
	if k.mic.status != "" {
		line = k.mic.status
	}
	if k.mic.partial != "" && k.mic.phase >= 2 { // the rough preview while speaking
		line = "… " + k.mic.partial
		for Measure(Bold, line) > a.W-260 && len(line) > 8 {
			line = "… " + line[len(line)/4:]
		}
	}
	DrawStringTop(c, Bold, fitText(Bold, line, a.W-260), 30, k.rect.Min.Y+14, 0)
	k.btns = []*Button{{R: image.Rect(a.W-30-160, k.rect.Min.Y+8, a.W-30, k.rect.Min.Y+58), Label: "cancel",
		OnTap: func() { k.finish(a, false) }}}
	for _, b := range k.btns {
		b.Draw(c)
	}
	k.drawField(a)
	k.keys.MicLive = k.mic.phase == 2
	k.keys.Render(a)
}

// Type takes a key press from an external keyboard: text goes in, Enter
// saves, Esc cancels.
func (k *Keyboard) Type(a *App, text, key string) {
	switch key {
	case "enter":
		k.finish(a, true)
		return
	case "esc":
		k.finish(a, false)
		return
	case "backspace", "delete":
		if r := []rune(k.Text); len(r) > 0 {
			k.Text = string(r[:len(r)-1])
		}
	case "tab":
		k.Text += "    "
	case "":
		k.Text += text
	default:
		return
	}
	a.D.Refresh(k.drawField(a), RefreshPen)
}

func (k *Keyboard) Touch(a *App, t Touch) {
	if hitButtons(a, t, k.btns) {
		return
	}
	k.keys.Touch(a, t)
}

// ---------------------------------------------------------------- pen pad

// PenPad is a modal scribble area. Strokes are stored as raw point series
// in a *virtual* canvas taller than the visible window (scroll with up/dn
// for long notes) — exactly what a server-side handwriting-to-text pipeline
// wants as input.
type PenPad struct {
	Title    string
	OnDone   func(strokes [][][3]int) // nil strokes on cancel
	OnSwitch func()                   // optional: switch to typed note
	OnDelete func()                   // optional: delete the parent highlight
	rect     image.Rectangle
	area     image.Rectangle // visible drawing window
	strokes  [][][3]int      // virtual coords (y includes scroll offset)
	cur      [][3]int
	last     [2]int
	nib      Nib
	pen      inkPen
	btns     []*Button
	// Refresh throttling: ink is drawn to the canvas on every move (cheap),
	// but the e-ink update ioctl (~100ms) runs at most ~16x/sec.
	dirty     image.Rectangle
	lastFlush time.Time
	yOff      int // scroll offset into the virtual canvas
	noteH     int // virtual canvas height
}

func NewPenPad(a *App, title string, initial [][][3]int, onSwitch, onDelete func(), onDone func([][][3]int)) *PenPad {
	p := &PenPad{Title: title, OnDone: onDone, OnSwitch: onSwitch, OnDelete: onDelete, strokes: initial}
	p.rect = image.Rect(0, a.H*40/100, a.W, a.H)
	p.area = image.Rect(20, p.rect.Min.Y+130, a.W-20, a.H-140)
	p.noteH = p.area.Dy() * 3

	type action struct {
		label string
		bold  bool
		fill  bool
		fn    func()
	}
	acts := []action{
		{"Clear", false, false, func() {
			p.strokes = nil
			p.repaint(a)
		}},
		{"up", false, false, func() { p.scroll(a, -1) }},
		{"dn", false, false, func() { p.scroll(a, +1) }},
	}
	if onSwitch != nil {
		acts = append(acts, action{"abc", false, false, onSwitch})
	}
	if onDelete != nil {
		acts = append(acts, action{"Del", false, false, onDelete})
	}
	acts = append(acts,
		action{"Cancel", false, false, func() { a.CloseModal(); p.OnDone(nil) }},
		action{"Save", true, true, func() { a.CloseModal(); p.OnDone(p.strokes) }},
	)
	// lay the buttons out evenly along the bottom row
	n := len(acts)
	bw := (a.W - 40 - (n-1)*20) / n
	y := a.H - 120
	for i, ac := range acts {
		x := 20 + i*(bw+20)
		p.btns = append(p.btns, &Button{
			R: image.Rect(x, y, x+bw, y+90), Label: ac.label, Bold: ac.bold, Fill: ac.fill, OnTap: ac.fn,
		})
	}
	return p
}

func (p *PenPad) Rect() image.Rectangle { return p.rect }

func (p *PenPad) repaint(a *App) {
	p.Render(a)
	a.D.Refresh(p.rect, RefreshAuto)
}

func (p *PenPad) scroll(a *App, dir int) {
	p.yOff = clamp(p.yOff+dir*p.area.Dy()*2/3, 0, p.noteH-p.area.Dy())
	p.repaint(a)
}

func (p *PenPad) Render(a *App) {
	c := a.D.Canvas()
	FillRect(c, p.rect, 255)
	HLine(c, 0, a.W, p.rect.Min.Y, 5, 0)
	DrawStringTop(c, H2, p.Title, 30, p.rect.Min.Y+16, 0)
	DrawStringTop(c, Small, "write below · up/dn to scroll for longer notes", 30, p.rect.Min.Y+70, 0)
	StrokeRect(c, p.area, 2, 0)
	// strokes intersecting the current view window
	for _, s := range p.strokes {
		InkStroke(c, s, func(q [3]int) (float64, float64) {
			return float64(p.area.Min.X + q[0]), float64(p.area.Min.Y + q[1] - p.yOff)
		}, 1, p.area)
	}
	// scroll indicator on the right edge
	if p.noteH > p.area.Dy() {
		track := image.Rect(p.area.Max.X-14, p.area.Min.Y, p.area.Max.X, p.area.Max.Y)
		StrokeRect(c, track, 1, 120)
		th := p.area.Dy() * p.area.Dy() / p.noteH
		ty := p.area.Min.Y + p.yOff*(p.area.Dy()-th)/(p.noteH-p.area.Dy())
		FillRect(c, image.Rect(track.Min.X+3, ty, track.Max.X-3, ty+th), 0)
	}
	for _, b := range p.btns {
		b.Draw(c)
	}
}

// clampToArea snaps a point into the drawing area, so strokes that graze
// the border keep inking instead of silently dying.
func (p *PenPad) clampToArea(x, y int) (int, int) {
	return clamp(x, p.area.Min.X+3, p.area.Max.X-18), clamp(y, p.area.Min.Y+3, p.area.Max.Y-4)
}

func (p *PenPad) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	switch t.Kind {
	case TouchDown:
		// Forgiving start zone: anywhere near the pad (but not the buttons).
		if pt.In(p.area.Inset(-50)) && t.Y < p.btns[0].R.Min.Y-10 {
			x, y := p.clampToArea(t.X, t.Y)
			p.nib, p.pen = Nib{}, inkPen{}
			q := p.nib.Point(x, y, t.Pressure, t.T)
			p.pen.add(a.D.Canvas(), float64(x), float64(y), inkW(q[2]), p.area)
			p.cur = [][3]int{{x - p.area.Min.X, y - p.area.Min.Y + p.yOff, q[2]}}
			p.last = [2]int{x, y}
		}
	case TouchMove:
		if p.cur != nil {
			x, y := p.clampToArea(t.X, t.Y)
			if abs(x-p.last[0])+abs(y-p.last[1]) < 3 {
				return // jitter filter
			}
			q := p.nib.Point(x, y, t.Pressure, t.T)
			p.dirty = p.dirty.Union(p.pen.add(a.D.Canvas(), float64(x), float64(y), inkW(q[2]), p.area))
			if time.Since(p.lastFlush) >= inkFlushEvery {
				a.D.Refresh(p.dirty, RefreshPen)
				p.dirty = image.Rectangle{}
				p.lastFlush = time.Now()
			}
			p.cur = append(p.cur, [3]int{x - p.area.Min.X, y - p.area.Min.Y + p.yOff, q[2]})
			p.last = [2]int{x, y}
		}
	case TouchUp:
		if p.cur != nil {
			if len(p.cur) > 1 {
				p.strokes = append(p.strokes, p.cur)
				log.Printf("pen: stroke done, %d points (%d strokes total)", len(p.cur), len(p.strokes))
			}
			p.cur = nil
			p.dirty = p.dirty.Union(p.pen.end(a.D.Canvas(), p.area))
			if !p.dirty.Empty() {
				a.D.Refresh(p.dirty, RefreshPen)
				p.dirty = image.Rectangle{}
			}
			// Settle the pad so the A2-rendered ink gets a clean grayscale pass.
			a.D.Refresh(p.area, RefreshAuto)
			return
		}
		hitButtons(a, t, p.btns)
	}
}

// ---------------------------------------------------------------- toast

func Toast(a *App, msg string) {
	c := a.D.Canvas()
	w := Measure(Body, msg) + 60
	r := image.Rect(a.W/2-w/2, a.H-90, a.W/2+w/2, a.H-20)
	FillRect(c, r, 0)
	DrawString(c, Body, msg, r.Min.X+30, r.Min.Y+(r.Dy()+Body.Asc)/2-4, 255)
	a.D.Refresh(r, RefreshAuto)
}
