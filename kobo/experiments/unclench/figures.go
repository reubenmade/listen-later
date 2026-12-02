package main

import (
	"image"
	"image/color"
	"math"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Shared drawing for the native figures: hand-drawn-ish boxes, cubic
// arrows with open arrowheads, and the pastel fills the web modules use
// (cream / salmon / blue), desaturated on demand.

var (
	colCream  = color.RGBA{250, 240, 194, 255}
	colSalmon = color.RGBA{245, 169, 155, 255}
	colBlue   = color.RGBA{197, 218, 242, 255}
	colGreen  = color.RGBA{190, 224, 184, 255}
)

// desat mixes a colour toward its own grey by amount (0 = colour, 1 = grey).
func desat(c color.RGBA, amount float64) color.RGBA {
	if amount <= 0 {
		return c
	}
	if amount > 1 {
		amount = 1
	}
	l := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
	mix := func(v uint8) uint8 { return uint8(float64(v) + (l-float64(v))*amount + 0.5) }
	return color.RGBA{mix(c.R), mix(c.G), mix(c.B), 255}
}

// pt is a float scene point.
type pt struct{ X, Y float64 }

// cubic samples a cubic Bézier into n+1 points.
func cubic(p0, p1, p2, p3 pt, n int) []pt {
	out := make([]pt, 0, n+1)
	for k := 0; k <= n; k++ {
		t := float64(k) / float64(n)
		mt := 1 - t
		x := mt*mt*mt*p0.X + 3*mt*mt*t*p1.X + 3*mt*t*t*p2.X + t*t*t*p3.X
		y := mt*mt*mt*p0.Y + 3*mt*mt*t*p1.Y + 3*mt*t*t*p2.Y + t*t*t*p3.Y
		out = append(out, pt{x, y})
	}
	return out
}

// wobble nudges a polyline sideways with a low-frequency sine so it reads
// as ink rather than a plot line; pinned at both ends.
func wobble(ps []pt, seed float64, amp float64) []pt {
	out := make([]pt, len(ps))
	n := float64(len(ps) - 1)
	for i, p := range ps {
		t := float64(i) / n
		env := math.Min(1, math.Min(t, 1-t)*6)
		w := env * amp * (0.9*math.Sin(t*11+seed*2.39) + 0.7*math.Sin(t*4.3+seed))
		out[i] = pt{p.X, p.Y + w}
	}
	return out
}

// polyline draws the first frac (0..1) of a polyline with width w.
func polyline(c *image.RGBA, ps []pt, frac float64, w int, g uint8) {
	n := int(math.Round(frac * float64(len(ps)-1)))
	for i := 1; i <= n && i < len(ps); i++ {
		kit.ThickLine(c, int(ps[i-1].X), int(ps[i-1].Y), int(ps[i].X), int(ps[i].Y), w, g)
	}
}

// arrowhead draws an open V at p pointing along angle a.
func arrowhead(c *image.RGBA, p pt, a float64, size int, w int, g uint8) {
	s := float64(size)
	const spread = 0.5
	x1, y1 := p.X-s*math.Cos(a-spread), p.Y-s*math.Sin(a-spread)
	x2, y2 := p.X-s*math.Cos(a+spread), p.Y-s*math.Sin(a+spread)
	kit.ThickLine(c, int(x1), int(y1), int(p.X), int(p.Y), w, g)
	kit.ThickLine(c, int(x2), int(y2), int(p.X), int(p.Y), w, g)
}

func angleAtEnd(ps []pt) float64 {
	if len(ps) < 2 {
		return 0
	}
	a, b := ps[len(ps)-2], ps[len(ps)-1]
	return math.Atan2(b.Y-a.Y, b.X-a.X)
}

// box draws a filled, framed label box centred on (cx, cy). Two-line boxes
// take a second, smaller grey line.
func box(c *image.RGBA, cx, cy, w, h int, fill color.RGBA, frameW int, frameG uint8, label, note string, textG uint8) image.Rectangle {
	r := image.Rect(cx-w/2, cy-h/2, cx+w/2, cy+h/2)
	// soft shadow
	kit.FillRect(c, r.Add(image.Pt(3, 4)), 215)
	kit.FillRGB(c, r, fill)
	kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), frameW, frameG)
	f := faceBox
	if kit.Measure(f, label) > w-16 {
		f = faceSup
	}
	if note == "" {
		kit.DrawCentered(c, f, label, r.Min.X, w, cy+f.Asc/2-2, textG)
	} else {
		kit.DrawCentered(c, f, label, r.Min.X, w, cy-2, textG)
		nf := faceSup
		ng := uint8(min(int(textG)+90, 170))
		kit.DrawCentered(c, nf, note, r.Min.X, w, cy+nf.Asc+2, ng)
	}
	return r
}
