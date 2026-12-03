package main

import (
	"fmt"
	"image"
	"strconv"

	"github.com/reubenmade/kobo-pkm/kit"
)

// ---- page keypad ------------------------------------------------------------

// Keypad is a big-digit number entry ("which page are you on?"). Laid out for
// a thumb while the other hand holds a book.
type Keypad struct {
	R      image.Rectangle
	Value  string
	Hint   string // shown when empty
	OnDone func(n int)
	btns   Buttons
}

func (k *Keypad) Draw(c *image.RGBA) {
	r := k.R
	kit.FillRect(c, r, 255)
	// the display
	disp := image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+190)
	kit.Frame(c, disp.Min.X, disp.Min.Y, disp.Dx(), disp.Dy(), 3, 0)
	if k.Value == "" {
		kit.DrawCentered(c, T.UI, k.Hint, disp.Min.X, disp.Dx(), disp.Min.Y+110, 120)
	} else {
		kit.DrawCentered(c, T.Huge, "p."+k.Value, disp.Min.X, disp.Dx(), disp.Min.Y+150, 0)
	}
	k.btns = nil
	gy := disp.Max.Y + 24
	cw := (r.Dx() - 2*20) / 3
	ch := (r.Max.Y - gy - 3*20) / 4
	keys := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "del", "0", "OK"}
	for i, s := range keys {
		s := s
		x := r.Min.X + (i%3)*(cw+20)
		y := gy + (i/3)*(ch+20)
		b := Btn{R: image.Rect(x, y, x+cw, y+ch), Label: s, Face: &T.Big}
		if s == "OK" {
			b.Style = BtnFilled
		}
		if s == "del" {
			b.Face = &T.UIBold
		}
		b.Act = func() { k.press(s) }
		k.btns = append(k.btns, b)
	}
	k.btns.Draw(c)
}

func (k *Keypad) press(s string) {
	switch s {
	case "del":
		if k.Value != "" {
			k.Value = k.Value[:len(k.Value)-1]
		}
	case "OK":
		if n, err := strconv.Atoi(k.Value); err == nil && k.OnDone != nil {
			k.OnDone(n)
		}
	default:
		if len(k.Value) < 3 {
			k.Value += s
		}
	}
}

func (k *Keypad) Tap(x, y int) bool { return k.btns.Tap(x, y) }

// ---- pen ink ------------------------------------------------------------------

// InkPad captures pen writing inside a region. Strokes are kept in screen
// coordinates; the caller anchors them to a block when it saves.
type InkPad struct {
	R       image.Rectangle
	a       *App
	ink     *kit.Ink
	erasing bool
	Used    bool
}

func NewInkPad(a *App, r image.Rectangle) *InkPad {
	return &InkPad{R: r, a: a, ink: kit.NewInk()}
}

func penRadius(p int) int { return 2 + clamp(p, 0, 4096)/1400 }

// Touch takes pen contact inside R; returns true if it was ink.
func (p *InkPad) Touch(t kit.Touch) bool {
	in := image.Pt(t.X, t.Y).In(p.R)
	switch t.Kind {
	case kit.TouchDown, kit.TouchMove:
		if !in {
			return false
		}
		if t.Eraser {
			p.erasing = true
			p.a.InkDirty(p.ink.ErasePoint(p.a.C, t.X, t.Y, 26))
			return true
		}
		p.a.InkDirty(p.ink.PenPoint(p.a.C, t.X, t.Y, penRadius(t.Pressure)))
		p.Used = true
		return true
	case kit.TouchUp:
		p.ink.PenUp()
		p.erasing = false
		return in
	}
	return false
}

func (p *InkPad) Strokes() kit.Strokes { return p.ink.StrokeList() }
func (p *InkPad) Empty() bool          { return p.ink.IsEmpty() }

// Relative returns the strokes shifted so origin is (0,0).
func (p *InkPad) Relative(origin image.Point) [][]kit.InkPt {
	var out [][]kit.InkPt
	for _, s := range p.ink.StrokeList() {
		var rs []kit.InkPt
		for _, pt := range s {
			rs = append(rs, kit.InkPt{X: pt.X - origin.X, Y: pt.Y - origin.Y, R: pt.R})
		}
		out = append(out, rs)
	}
	return out
}

// DrawStrokes paints saved strokes with an offset and a scale (1 = as written).
func DrawStrokes(c *image.RGBA, strokes [][]kit.InkPt, at image.Point, scale float64, g uint8) {
	for _, s := range strokes {
		for i, pt := range s {
			x := at.X + int(float64(pt.X)*scale)
			y := at.Y + int(float64(pt.Y)*scale)
			r := max(1, int(float64(pt.R)*scale))
			if i == 0 {
				kit.Stamp(c, x, y, r, g)
				continue
			}
			q := s[i-1]
			kit.BrushLine(c, at.X+int(float64(q.X)*scale), at.Y+int(float64(q.Y)*scale), x, y, r, g)
		}
	}
}

// StrokesBounds is the bounding box of strokes.
func StrokesBounds(strokes [][]kit.InkPt) image.Rectangle {
	r := image.Rectangle{}
	first := true
	for _, s := range strokes {
		for _, pt := range s {
			pr := image.Rect(pt.X-pt.R, pt.Y-pt.R, pt.X+pt.R+1, pt.Y+pt.R+1)
			if first {
				r, first = pr, false
			} else {
				r = r.Union(pr)
			}
		}
	}
	return r
}

// ---- misc -----------------------------------------------------------------------

// Pill draws a small rounded-ish tag (inverted text box).
func Pill(c *image.RGBA, s string, x, y int, inverted bool) int {
	w := kit.Measure(T.Tag, s) + 28
	r := image.Rect(x, y, x+w, y+44)
	if inverted {
		kit.FillRect(c, r, 0)
		kit.DrawString(c, T.Tag, s, x+14, y+32, 255)
	} else {
		kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 2, 0)
		kit.DrawString(c, T.Tag, s, x+14, y+32, 0)
	}
	return w
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
