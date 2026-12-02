package main

import (
	"image"
	"log"
	"strings"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Modal UI ported from app/widgets.go: buttons, an on-screen keyboard and a
// scrolling pen pad. A modal is drawn over the page and takes every touch
// while open.

type Modal interface {
	Render(rd *Reader)
	Touch(rd *Reader, t kit.Touch)
	Rect() image.Rectangle
}

func (rd *Reader) ShowModal(m Modal) {
	rd.modal = m
	rd.Render(kit.RefreshAuto)
	// flash just the modal's footprint with the full waveform: kills the
	// ghosting a fresh panel picks up over text
	rd.refresh(m.Rect().Inset(-10), kit.RefreshFull)
}

func (rd *Reader) CloseModal() {
	rd.modal = nil
	rd.Render(kit.RefreshAuto)
}

// ------------------------------------------------------------------ button

type Button struct {
	R     image.Rectangle
	Label string
	Bold  bool
	Fill  bool // black background, white text
	OnTap func()
}

func (b *Button) Draw(c *image.RGBA) {
	f := kit.Body
	if b.Bold {
		f = kit.Bold
	}
	g := uint8(0)
	if b.Fill {
		kit.FillRect(c, b.R, 0)
		g = 255
	} else {
		kit.FillRect(c, b.R, 255)
		kit.Frame(c, b.R.Min.X, b.R.Min.Y, b.R.Dx(), b.R.Dy(), 3, 0)
	}
	tw := kit.Measure(f, b.Label)
	kit.DrawString(c, f, b.Label, b.R.Min.X+(b.R.Dx()-tw)/2, b.R.Min.Y+(b.R.Dy()+f.Asc)/2-4, g)
}

func hitButtons(rd *Reader, t kit.Touch, btns []*Button) bool {
	if t.Kind != kit.TouchUp {
		return false
	}
	for _, b := range btns {
		if b.OnTap != nil && image.Pt(t.X, t.Y).In(b.R) {
			log.Printf("ui: button %q", b.Label)
			kit.InvertRect(rd.c, b.R)
			rd.refresh(b.R, kit.RefreshFast)
			b.OnTap()
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- keyboard

type Keyboard struct {
	Title  string
	Text   string
	OnDone func(text string) // "" on cancel
	rect   image.Rectangle
	keys   []*kbKey
	caps   bool
	face   kit.Face
}

type kbKey struct {
	R     image.Rectangle
	Label string
	Code  string
}

func NewKeyboard(rd *Reader, title string, onDone func(string)) *Keyboard {
	k := &Keyboard{Title: title, OnDone: onDone, face: kit.NewFace(34, false)}
	k.rect = image.Rect(0, rd.H*45/100, rd.W, rd.H)
	rows := []string{"1234567890", "qwertyuiop", "asdfghjkl", "zxcvbnm.,?"}
	pad := 8
	kw := (rd.W - pad*11) / 10
	kh := 100
	y := k.rect.Min.Y + 140
	for _, row := range rows {
		x := (rd.W - (kw+pad)*len(row) + pad) / 2
		for _, ch := range row {
			k.keys = append(k.keys, &kbKey{R: image.Rect(x, y, x+kw, y+kh), Label: string(ch), Code: string(ch)})
			x += kw + pad
		}
		y += kh + pad
	}
	bw := (rd.W - pad*6) / 5
	x := pad
	for _, sp := range [][2]string{{"aA", "shift"}, {"space", "space"}, {"del", "bksp"}, {"cancel", "cancel"}, {"DONE", "done"}} {
		k.keys = append(k.keys, &kbKey{R: image.Rect(x, y, x+bw, y+kh), Label: sp[0], Code: sp[1]})
		x += bw + pad
	}
	return k
}

func (k *Keyboard) Rect() image.Rectangle { return k.rect }

func (k *Keyboard) fieldRect(rd *Reader) image.Rectangle {
	return image.Rect(30, k.rect.Min.Y+64, rd.W-30, k.rect.Min.Y+128)
}

func (k *Keyboard) drawField(rd *Reader) {
	fr := k.fieldRect(rd)
	kit.FillRect(rd.c, fr, 255)
	kit.Frame(rd.c, fr.Min.X, fr.Min.Y, fr.Dx(), fr.Dy(), 2, 0)
	txt := k.Text
	for kit.Measure(kit.Body, txt+"_") > fr.Dx()-20 && len(txt) > 0 {
		txt = txt[1:]
	}
	kit.DrawString(rd.c, kit.Body, txt+"_", fr.Min.X+10, fr.Min.Y+(fr.Dy()+kit.Body.Asc)/2-4, 0)
}

func (k *Keyboard) Render(rd *Reader) {
	c := rd.c
	kit.FillRect(c, k.rect, 255)
	kit.HLine(c, 0, rd.W, k.rect.Min.Y, 5, 0)
	kit.DrawStringTop(c, kit.H2, k.Title, 30, k.rect.Min.Y+16, 0)
	k.drawField(rd)
	for _, key := range k.keys {
		lbl := key.Label
		if k.caps && key.Code != "shift" && len(key.Code) == 1 {
			lbl = strings.ToUpper(lbl)
		}
		kit.Frame(c, key.R.Min.X, key.R.Min.Y, key.R.Dx(), key.R.Dy(), 2, 0)
		tw := kit.Measure(k.face, lbl)
		kit.DrawString(c, k.face, lbl, key.R.Min.X+(key.R.Dx()-tw)/2, key.R.Min.Y+(key.R.Dy()+k.face.Asc)/2-4, 0)
	}
}

// Touch fires on touch-DOWN (like a real keyboard) and issues exactly one
// e-ink refresh per keystroke so fast typing can't back up the queue.
func (k *Keyboard) Touch(rd *Reader, t kit.Touch) {
	if t.Kind != kit.TouchDown {
		return
	}
	for _, key := range k.keys {
		if !image.Pt(t.X, t.Y).In(key.R) {
			continue
		}
		switch key.Code {
		case "shift":
			k.caps = !k.caps
			k.Render(rd)
			rd.refresh(k.rect, kit.RefreshFast)
			return
		case "space":
			k.Text += " "
		case "bksp":
			if len(k.Text) > 0 {
				k.Text = k.Text[:len(k.Text)-1]
			}
		case "cancel":
			rd.CloseModal()
			k.OnDone("")
			return
		case "done":
			rd.CloseModal()
			k.OnDone(strings.TrimSpace(k.Text))
			return
		default:
			ch := key.Code
			if k.caps {
				ch = strings.ToUpper(ch)
			}
			k.Text += ch
		}
		kit.InvertRect(rd.c, key.R)
		k.drawField(rd)
		rd.refresh(k.fieldRect(rd).Union(key.R), kit.RefreshPen)
		kit.InvertRect(rd.c, key.R)
		return
	}
}

// ----------------------------------------------------------------- pen pad

// PenPad is a modal scribble area over a virtual canvas taller than the
// window (scroll with up/dn). Strokes are raw point series — what a
// server-side handwriting pass wants.
type PenPad struct {
	Title    string
	OnDone   func(strokes [][][2]int) // nil on cancel
	OnSwitch func()
	OnDelete func()
	rect     image.Rectangle
	area     image.Rectangle
	strokes  [][][2]int
	cur      [][2]int
	last     [2]int
	btns     []*Button
	dirty    image.Rectangle
	flushed  time.Time
	yOff     int
	noteH    int
}

func NewPenPad(rd *Reader, title string, initial [][][2]int, onSwitch, onDelete func(), onDone func([][][2]int)) *PenPad {
	p := &PenPad{Title: title, OnDone: onDone, OnSwitch: onSwitch, OnDelete: onDelete, strokes: initial}
	p.rect = image.Rect(0, rd.H*40/100, rd.W, rd.H)
	p.area = image.Rect(20, p.rect.Min.Y+130, rd.W-20, rd.H-140)
	p.noteH = p.area.Dy() * 3

	type action struct {
		label string
		bold  bool
		fill  bool
		fn    func()
	}
	acts := []action{
		{"Clear", false, false, func() { p.strokes = nil; p.repaint(rd) }},
		{"up", false, false, func() { p.scroll(rd, -1) }},
		{"dn", false, false, func() { p.scroll(rd, +1) }},
	}
	if onSwitch != nil {
		acts = append(acts, action{"abc", false, false, onSwitch})
	}
	if onDelete != nil {
		acts = append(acts, action{"Del", false, false, onDelete})
	}
	acts = append(acts,
		action{"Cancel", false, false, func() { rd.CloseModal(); p.OnDone(nil) }},
		action{"Save", true, true, func() { rd.CloseModal(); p.OnDone(p.strokes) }},
	)
	n := len(acts)
	bw := (rd.W - 40 - (n-1)*20) / n
	y := rd.H - 120
	for i, ac := range acts {
		x := 20 + i*(bw+20)
		p.btns = append(p.btns, &Button{R: image.Rect(x, y, x+bw, y+90), Label: ac.label, Bold: ac.bold, Fill: ac.fill, OnTap: ac.fn})
	}
	return p
}

func (p *PenPad) Rect() image.Rectangle { return p.rect }

func (p *PenPad) repaint(rd *Reader) {
	p.Render(rd)
	rd.refresh(p.rect, kit.RefreshAuto)
}

func (p *PenPad) scroll(rd *Reader, dir int) {
	p.yOff = kit.Clamp(p.yOff+dir*p.area.Dy()*2/3, 0, p.noteH-p.area.Dy())
	p.repaint(rd)
}

func (p *PenPad) Render(rd *Reader) {
	c := rd.c
	kit.FillRect(c, p.rect, 255)
	kit.HLine(c, 0, rd.W, p.rect.Min.Y, 5, 0)
	kit.DrawStringTop(c, kit.H2, p.Title, 30, p.rect.Min.Y+16, 0)
	kit.DrawStringTop(c, kit.Small, "write below · up/dn to scroll for longer notes", 30, p.rect.Min.Y+70, 0)
	kit.Frame(c, p.area.Min.X, p.area.Min.Y, p.area.Dx(), p.area.Dy(), 2, 0)
	for _, s := range p.strokes {
		for i := 1; i < len(s); i++ {
			y0 := s[i-1][1] - p.yOff
			y1 := s[i][1] - p.yOff
			if (y0 < 0 && y1 < 0) || (y0 > p.area.Dy() && y1 > p.area.Dy()) {
				continue
			}
			kit.ThickLine(c, p.area.Min.X+s[i-1][0], p.area.Min.Y+y0, p.area.Min.X+s[i][0], p.area.Min.Y+y1, 6, 0)
		}
	}
	if p.noteH > p.area.Dy() {
		track := image.Rect(p.area.Max.X-14, p.area.Min.Y, p.area.Max.X, p.area.Max.Y)
		kit.Frame(c, track.Min.X, track.Min.Y, track.Dx(), track.Dy(), 1, 120)
		th := p.area.Dy() * p.area.Dy() / p.noteH
		ty := p.area.Min.Y + p.yOff*(p.area.Dy()-th)/(p.noteH-p.area.Dy())
		kit.FillRect(c, image.Rect(track.Min.X+3, ty, track.Max.X-3, ty+th), 0)
	}
	for _, b := range p.btns {
		b.Draw(c)
	}
}

func (p *PenPad) clampToArea(x, y int) (int, int) {
	return kit.Clamp(x, p.area.Min.X+3, p.area.Max.X-18), kit.Clamp(y, p.area.Min.Y+3, p.area.Max.Y-4)
}

func (p *PenPad) Touch(rd *Reader, t kit.Touch) {
	pt := image.Pt(t.X, t.Y)
	switch t.Kind {
	case kit.TouchDown:
		if pt.In(p.area.Inset(-50)) && t.Y < p.btns[0].R.Min.Y-10 {
			x, y := p.clampToArea(t.X, t.Y)
			p.cur = [][2]int{{x - p.area.Min.X, y - p.area.Min.Y + p.yOff}}
			p.last = [2]int{x, y}
		}
	case kit.TouchMove:
		if p.cur == nil {
			return
		}
		x, y := p.clampToArea(t.X, t.Y)
		if abs(x-p.last[0])+abs(y-p.last[1]) < 3 {
			return
		}
		kit.ThickLine(rd.c, p.last[0], p.last[1], x, y, 6, 0)
		seg := image.Rect(p.last[0], p.last[1], x, y).Canon().Inset(-8)
		p.dirty = p.dirty.Union(seg)
		if time.Since(p.flushed) >= 60*time.Millisecond {
			rd.refresh(p.dirty, kit.RefreshPen)
			p.dirty = image.Rectangle{}
			p.flushed = time.Now()
		}
		p.cur = append(p.cur, [2]int{x - p.area.Min.X, y - p.area.Min.Y + p.yOff})
		p.last = [2]int{x, y}
	case kit.TouchUp:
		if p.cur != nil {
			if len(p.cur) > 1 {
				p.strokes = append(p.strokes, p.cur)
			}
			p.cur = nil
			if !p.dirty.Empty() {
				rd.refresh(p.dirty, kit.RefreshPen)
				p.dirty = image.Rectangle{}
			}
			rd.refresh(p.area, kit.RefreshAuto)
			return
		}
		hitButtons(rd, t, p.btns)
	}
}

// ------------------------------------------------------------ text popover

// TextPopover shows a block of text (a sidenote) near an anchor; any tap
// dismisses it.
type TextPopover struct {
	rect  image.Rectangle
	title string
	lines []piece
}

func NewTextPopover(rd *Reader, title string, ps []piece, anchor image.Rectangle) *TextPopover {
	const pw = 760
	h := 40 + kit.Small.Line + 16
	for _, p := range ps {
		h += p.h
	}
	h += 36
	px := kit.Clamp(anchor.Min.X-pw/2, 24, rd.W-24-pw)
	py := anchor.Max.Y + 18
	if py+h > bottomY {
		py = anchor.Min.Y - h - 18
	}
	if py < topY {
		py = topY
	}
	m := &TextPopover{rect: image.Rect(px, py, px+pw, py+h), title: title}
	y := py + 40 + kit.Small.Line + 16
	for _, p := range ps {
		p.translate(y)
		// lines were laid out at x=0; shift into the box
		for i := range p.words {
			p.words[i].R = p.words[i].R.Add(image.Pt(px+32, 0))
		}
		m.lines = append(m.lines, p)
		y += p.h
	}
	return m
}

func (m *TextPopover) Rect() image.Rectangle { return m.rect }

func (m *TextPopover) Render(rd *Reader) {
	c := rd.c
	kit.FillRect(c, m.rect.Inset(-4), 255)
	kit.Frame(c, m.rect.Min.X, m.rect.Min.Y, m.rect.Dx(), m.rect.Dy(), 4, 0)
	kit.DrawTracked(c, kit.Small, m.title, m.rect.Min.X+32, m.rect.Min.Y+28, 110, 2)
	for _, p := range m.lines {
		drawWords(c, p.words, nil, nil)
	}
}

func (m *TextPopover) Touch(rd *Reader, t kit.Touch) {
	if t.Kind == kit.TouchUp {
		rd.CloseModal()
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
