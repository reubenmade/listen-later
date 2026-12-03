package main

import (
	"image"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Harness drives an App with synthetic input and a fake clock, for the
// simulator's scenarios (and tests). It lives outside the sim build tag so
// variants can declare their scenarios next to their code.
type Harness struct {
	A    *App
	Snap func(name string)
	t    time.Time
}

func (h *Harness) Clock() time.Time { return h.t }

// Wait fast-forwards the fake clock (reading time passing).
func (h *Harness) Wait(d time.Duration) {
	h.t = h.t.Add(d)
	h.A.Step()
}

func (h *Harness) Tap(x, y int) {
	h.A.Touch(kit.Touch{Kind: kit.TouchDown, X: x, Y: y, Pressure: 900})
	h.A.Touch(kit.Touch{Kind: kit.TouchUp, X: x, Y: y})
	h.A.Step()
}

func (h *Harness) TapRect(r image.Rectangle) {
	h.Tap((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
}

func (h *Harness) Key(code int) { h.A.Key(code); h.A.Step() }

// Drag is a finger drag in n steps.
func (h *Harness) Drag(x0, y0, x1, y1 int) {
	h.A.Touch(kit.Touch{Kind: kit.TouchDown, X: x0, Y: y0, Pressure: 900})
	const n = 16
	for i := 1; i <= n; i++ {
		h.A.Touch(kit.Touch{Kind: kit.TouchMove, X: x0 + (x1-x0)*i/n, Y: y0 + (y1-y0)*i/n, Pressure: 900})
	}
	h.A.Touch(kit.Touch{Kind: kit.TouchUp, X: x1, Y: y1})
	h.A.Step()
}

// Hover streams pen hover points (no contact), optionally with the side
// button held.
func (h *Harness) Hover(x0, y0, x1, y1 int, button bool) {
	const n = 16
	for i := 0; i <= n; i++ {
		h.A.Touch(kit.Touch{Kind: kit.TouchHover, X: x0 + (x1-x0)*i/n, Y: y0 + (y1-y0)*i/n, Pen: true, Button: button})
	}
	h.A.Step()
}

// Write draws pen strokes: each stroke is a polyline, offset by at.
func (h *Harness) Write(at image.Point, strokes ...[]image.Point) {
	for _, s := range strokes {
		for i, p := range s {
			k := kit.TouchMove
			if i == 0 {
				k = kit.TouchDown
			}
			h.A.Touch(kit.Touch{Kind: k, X: at.X + p.X, Y: at.Y + p.Y, Pressure: 1800, Pen: true})
		}
		last := s[len(s)-1]
		h.A.Touch(kit.Touch{Kind: kit.TouchUp, X: at.X + last.X, Y: at.Y + last.Y, Pen: true})
	}
	h.A.Step()
}

// Scribble is a fake handwritten word: a wavy line w wide.
func Scribble(w int) []image.Point {
	var pts []image.Point
	for x := 0; x <= w; x += 6 {
		y := 0
		switch (x / 6) % 6 {
		case 1, 2:
			y = -18
		case 4:
			y = 10
		}
		if (x/30)%2 == 1 {
			y = -y / 2
		}
		pts = append(pts, image.Pt(x, y))
	}
	return pts
}

// Underline is a straight-ish stroke.
func Underline(w int) []image.Point {
	var pts []image.Point
	for x := 0; x <= w; x += 10 {
		pts = append(pts, image.Pt(x, (x/40)%2))
	}
	return pts
}
