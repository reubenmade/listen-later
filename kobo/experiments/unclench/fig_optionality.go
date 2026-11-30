package main

import (
	"image"
	"math"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Optionality is the "perceived optionality" figure: a slider from clenched
// to unclenched. Clenched, one thick rigid arrow runs from "This moment" to
// "Default reaction"; as the grip releases, five alternative paths draw in
// one by one (pause, ask for help, take a breath, say no, do nothing on
// purpose), the default arrow relaxes into a sag, colour returns. Ported
// from /embeds/perceived-optionality.html — same geometry and thresholds.
//
// Interaction: drag the knob (or tap the track). Redraws are throttled to
// ~16 Hz with DU while dragging and settled with one AUTO pass on release.

const optionalityH = 660

type Optionality struct {
	V        float64 // 0 = clenched, 1 = unclenched
	dragging bool
	flushed  time.Time
	track    image.Rectangle // slider track hit area (absolute, from last Draw)
}

func NewOptionality() *Optionality { return &Optionality{} }

func (o *Optionality) State() any { return o.V }
func (o *Optionality) Restore(s any) {
	if v, ok := s.(float64); ok {
		o.V = math.Max(0, math.Min(1, v))
	}
}

type route struct {
	p0, p1, p2, p3 pt
	label          string
	boxW           float64
	threshold      float64
}

// scene coordinates: the web module's 736×330 viewBox (x from -12)
var routes = []route{
	{pt{132, 205}, pt{245, 205}, pt{355, 184}, pt{490, 184}, "Pause", 96, 0.08},
	{pt{132, 205}, pt{245, 205}, pt{340, 322}, pt{470, 322}, "Ask for help", 156, 0.24},
	{pt{132, 205}, pt{240, 205}, pt{330, 114}, pt{465, 114}, "Take a breath", 174, 0.40},
	{pt{132, 205}, pt{240, 205}, pt{335, 45}, pt{480, 45}, "Say no", 108, 0.56},
	{pt{132, 205}, pt{235, 205}, pt{325, 392}, pt{430, 392}, "Do nothing, on purpose", 266, 0.72},
}

const (
	sceneW    = 736.0
	sceneH    = 330.0
	sceneCY   = 150.0
	sceneYSc  = 0.75
	routeSprd = 0.16
)

func compactY(y float64) float64 { return sceneCY + (y-205)*sceneYSc }

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

func (o *Optionality) Draw(c *image.RGBA, r image.Rectangle) {
	kit.FillRect(c, r, 255)
	v := o.V
	s := float64(r.Dx()) / sceneW
	sx := func(x float64) float64 { return float64(r.Min.X) + (x+12)*s }
	sy := func(y float64) float64 { return float64(r.Min.Y) + y*s }
	tr := func(ps []pt) []pt {
		out := make([]pt, len(ps))
		for i, p := range ps {
			out[i] = pt{sx(p.X), sy(p.Y)}
		}
		return out
	}
	grey := 0.85 * (1 - v) // the web module's grayscale() filter

	// five alternatives: each draws in over its own window of v
	perceived := 1
	for i, rt := range routes {
		p := clamp01((v - rt.threshold) / routeSprd)
		if p == 0 {
			continue
		}
		if p > 0.55 {
			perceived++
		}
		raw := cubic(rt.p0, pt{rt.p1.X, rt.p1.Y}, rt.p2, rt.p3, 40)
		for k := range raw {
			raw[k].Y = compactY(raw[k].Y)
		}
		ps := tr(wobble(raw, float64(i+1), 1.2*s))
		g := uint8(150 - 150*p)
		polyline(c, ps, p, 3, g)
		if pop := clamp01((p - 0.82) / 0.18); pop > 0.5 {
			tip := ps[len(ps)-1]
			arrowhead(c, tip, angleAtEnd(ps), int(9*s), 3, 0)
			w := int(rt.boxW * s)
			box(c, int(tip.X)+int(10*s)+w/2, int(tip.Y), w, int(44*s), desat(colCream, grey), 2, 0, rt.label, "", 0)
		}
	}

	// the default reaction: rigid and thick when clenched, sagging as the
	// grip releases
	dp := clamp01(v / 0.18)
	y1 := sceneCY + 8*sceneYSc*dp
	y2 := sceneCY + 18*sceneYSc*dp
	y3 := sceneCY + 48*sceneYSc*dp
	raw := cubic(pt{132, sceneCY}, pt{280, y1}, pt{430, y2}, pt{516, y3}, 40)
	ps := tr(wobble(raw, 0.9, 1.0*s))
	lw := int((7-4.6*v)*s*0.9 + 0.5)
	polyline(c, ps, 1, lw, 0)
	arrowhead(c, ps[len(ps)-1], angleAtEnd(ps), int(11*s), max(2, lw*2/3), 0)
	label := "Default reaction"
	if v > 0.82 {
		label = "Still an option"
	}
	box(c, int(sx(620)), int(sy(sceneCY+36*dp)), int(188*s), int(46*s), desat(colSalmon, grey), 2, 0, label, "", 0)

	// tension marks around the origin fade as the clench releases
	if tg := clamp01(1 - v/0.35); tg > 0 {
		g := uint8(255 - 255*tg)
		for _, m := range [][4]float64{{14, 130, 4, 124}, {10, 150, -2, 150}, {14, 170, 4, 176}, {52, 125, 46, 116}, {104, 125, 110, 116}} {
			kit.ThickLine(c, int(sx(m[0])), int(sy(m[1])), int(sx(m[2])), int(sy(m[3])), 3, g)
		}
	}
	box(c, int(sx(66)), int(sy(sceneCY)), int(132*s), int(46*s), desat(colBlue, grey), 2, 0, "This moment", "", 0)

	// caption
	cy := r.Min.Y + int(sceneH*s) + 34
	state := "unclenched"
	cap := "More options.  Greater agency.  More aliveness."
	switch {
	case perceived <= 1:
		state, cap = "clenched", "Clenched: only one response feels available."
	case v < 0.82:
		state, cap = "between", "More responses become available."
	}
	_ = state
	kit.DrawCentered(c, kit.BodyIt, cap, r.Min.X, r.Dx(), cy+kit.Body.Asc, 0)

	// slider
	ty := cy + kit.Body.Line + 56
	x0, x1 := r.Min.X+200, r.Max.X-200
	kit.DrawString(c, kit.Small, "clenched", r.Min.X+40, ty+10, 60)
	kit.DrawString(c, kit.Small, "unclenched", x1+40, ty+10, 60)
	kit.HLine(c, x0, x1, ty-2, 4, 170)
	kx := x0 + int(float64(x1-x0)*v)
	kit.HLine(c, x0, kx, ty-2, 4, 0)
	kit.Stamp(c, kx, ty, 24, 255)
	kit.Circle(c, kx, ty, 24, 4, 0)
	o.track = image.Rect(x0-40, ty-70, x1+40, ty+70)
	hint := "DRAG TO UNCLENCH  →"
	if v > 0.05 {
		hint = "DRAG TO EXPLORE"
	}
	kit.DrawTracked(c, kit.Small, hint, r.Min.X+(r.Dx()-kit.MeasureTracked(kit.Small, hint, 2))/2, ty+44, 130, 2)
}

func (o *Optionality) set(x int) {
	w := o.track.Dx() - 80
	o.V = clamp01(float64(x-(o.track.Min.X+40)) / float64(w))
}

func (o *Optionality) Touch(rd *Reader, t kit.Touch, r image.Rectangle) (image.Rectangle, kit.RefreshMode, bool) {
	pt := image.Pt(t.X, t.Y)
	switch t.Kind {
	case kit.TouchDown:
		if !pt.In(o.track) {
			return image.Rectangle{}, 0, false
		}
		o.dragging = true
		o.set(t.X)
		o.Draw(rd.c, r)
		o.flushed = time.Now()
		return r, kit.RefreshFast, true
	case kit.TouchMove:
		if !o.dragging {
			return image.Rectangle{}, 0, false
		}
		o.set(t.X)
		if time.Since(o.flushed) < 60*time.Millisecond {
			return image.Rectangle{}, 0, false
		}
		o.Draw(rd.c, r)
		o.flushed = time.Now()
		return r, kit.RefreshFast, true
	case kit.TouchUp:
		if !o.dragging {
			return image.Rectangle{}, 0, false
		}
		o.dragging = false
		o.set(t.X)
		o.Draw(rd.c, r)
		return r, kit.RefreshAuto, true
	}
	return image.Rectangle{}, 0, false
}
