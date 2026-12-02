package main

import (
	"image"
	"math"
	"time"
)

// The pen's line. A stroke is as wide as the hand makes it: heavier where
// the pen presses, finer where it flies, starting and ending the way the
// pressure does — which is what makes handwriting look written and not
// plotted.
//
// Two halves, kept apart on purpose:
//
//   - Nib turns what the digitizer says (pressure, time) into a width for
//     each point, as the stroke is made. That width is stored with the
//     point ([x, y, w], w in tenths of a pixel) — the ink is what was
//     written, and a later change to the nib does not rewrite old notes.
//   - inkPen draws points that carry widths. It is used live and for every
//     redraw, so a stroke looks the same while it is written, after the pen
//     lifts and on any later page: nothing changes at the moment of lifting.
//
// A point with w = 0 (ink made before this, or a device with no pressure)
// is drawn at InkWidth, as all ink used to be.

// inkSettleAfter is how long the pen must have been up before the ink just
// written gets its settling pass. Ink is put on the screen with the fast
// black-and-white waveform; the grey pass that smooths its edge takes the
// panel half a second over that area, and a stroke begun there meanwhile
// waits for it. So it is not sent between the strokes of a word.
const inkSettleAfter = 700 * time.Millisecond

// inkSoft: the line's edge is anti-aliased (greys) rather than cut clean
// (black or nothing). While the pen is down the panel shows black and white
// either way; soft ink is then smoothed by the settling pass, hard ink is
// already final and gets none. config.cfg: ink_edge = soft | hard.
var inkSoft = false

// inkFlushEvery is the least time between two screen updates while a line
// is being drawn (config.cfg: ink_flush_ms). The line is on the canvas at
// once; this is how far the screen may trail it, on top of the panel's own
// time to turn a pixel. Sending an update takes a few milliseconds here.
var inkFlushEvery = 30 * time.Millisecond

// InkWidth is the width of a line whose points carry none.
const InkWidth = 3.4

// The nib: a soft fineliner. Widths in pixels on the 300 dpi panel.
const (
	nibMin = 3.0 // the lightest touch
	nibMax = 7.4 // leaning on it
	// Raw pressure (0..4096) that counts as the lightest touch and as leaning.
	// From a recorded page of handwriting (2026-12-02): strokes land at
	// 1000-2200, write at 2500-3500 (median 3000) and reach 4096 only when
	// pressed, so ordinary writing sits in the middle of the range and has
	// room either side.
	nibPLo, nibPHi = 900.0, 4096.0
	nibCurve       = 1.0
	nibFast        = 2.2  // px per ms at which speed has thinned the line all it will
	nibThin        = 0.30 // how much of the width full speed takes away
	nibEase        = 0.45 // how fast the width follows the hand (1 = at once)
)

// Nib gives each point of a stroke its width.
type Nib struct {
	n    int
	x, y float64
	t    int64
	w    float64
	v    float64 // smoothed speed, px per ms
}

// Point takes the next sample of a stroke (the first one starts it) and
// returns it as a stored point.
func (nb *Nib) Point(x, y, pressure int, t int64) [3]int {
	if pressure <= 0 { // no pressure axis: the plain line
		nb.n++
		return [3]int{x, y, 0}
	}
	u := (float64(pressure) - nibPLo) / (nibPHi - nibPLo)
	u = math.Pow(math.Max(0, math.Min(1, u)), nibCurve)
	fx, fy := float64(x), float64(y)
	if nb.n > 0 && t > nb.t {
		v := math.Hypot(fx-nb.x, fy-nb.y) / (float64(t-nb.t) / 1000)
		nb.v += 0.5 * (v - nb.v)
	}
	target := (nibMin + (nibMax-nibMin)*u) * (1 - nibThin*math.Min(1, nb.v/nibFast))
	target = math.Max(nibMin, target)
	if nb.n == 0 {
		nb.w = target
	} else {
		nb.w += nibEase * (target - nb.w)
	}
	nb.n++
	nb.x, nb.y, nb.t = fx, fy, t
	return [3]int{x, y, int(math.Max(1, math.Min(255, nb.w*10+0.5)))}
}

// inkW is the drawn width of a stored point.
func inkW(w int) float64 {
	if w <= 0 {
		return InkWidth
	}
	return float64(w) / 10
}

// inkPen draws a stroke a point at a time. The line runs through the
// midpoints between samples, bending toward each sample, so it reads as a
// curve; it therefore trails the newest point by half a step until end.
type inkPen struct {
	n          int
	px, py, pw float64 // where the line has been drawn up to
	lx, ly, lw float64 // the last point given
}

// add takes the next point (canvas coordinates, width in pixels) and
// returns what it drew over.
func (k *inkPen) add(c *image.RGBA, x, y, w float64, clip image.Rectangle) image.Rectangle {
	defer func() { k.lx, k.ly, k.lw, k.n = x, y, w, k.n+1 }()
	if k.n == 0 { // where the pen lands: a dot, which a stroke of one point stays
		k.px, k.py, k.pw = x, y, w
		inkSeg(c, x, y, w, x, y, w, clip)
		return inkBox(x, y, x, y, w)
	}
	ex, ey, ew := (k.lx+x)/2, (k.ly+y)/2, (k.lw+w)/2
	dirty := inkBox(k.px, k.py, ex, ey, math.Max(k.pw, math.Max(k.lw, ew)))
	dirty = dirty.Union(inkBox(k.lx, k.ly, k.lx, k.ly, k.lw))
	steps := int(math.Max(1, math.Min(8, (math.Hypot(k.lx-k.px, k.ly-k.py)+math.Hypot(ex-k.lx, ey-k.ly))/3)))
	x0, y0, w0 := k.px, k.py, k.pw
	for s := 1; s <= steps; s++ {
		t := float64(s) / float64(steps)
		qx := (1-t)*(1-t)*k.px + 2*(1-t)*t*k.lx + t*t*ex
		qy := (1-t)*(1-t)*k.py + 2*(1-t)*t*k.ly + t*t*ey
		qw := (1-t)*(1-t)*k.pw + 2*(1-t)*t*k.lw + t*t*ew
		inkSeg(c, x0, y0, w0, qx, qy, qw, clip)
		x0, y0, w0 = qx, qy, qw
	}
	k.px, k.py, k.pw = ex, ey, ew
	return dirty
}

// end draws the last half step, up to the final point.
func (k *inkPen) end(c *image.RGBA, clip image.Rectangle) image.Rectangle {
	if k.n == 0 {
		return image.Rectangle{}
	}
	inkSeg(c, k.px, k.py, k.pw, k.lx, k.ly, k.lw, clip)
	return inkBox(k.px, k.py, k.lx, k.ly, math.Max(k.pw, k.lw))
}

func inkBox(x0, y0, x1, y1, w float64) image.Rectangle {
	r := w/2 + 2
	return image.Rect(int(math.Floor(math.Min(x0, x1)-r)), int(math.Floor(math.Min(y0, y1)-r)),
		int(math.Ceil(math.Max(x0, x1)+r)), int(math.Ceil(math.Max(y0, y1)+r)))
}

// inkSeg draws a round-ended, anti-aliased piece of line whose width runs
// from w0 to w1, only darkening what is there and only inside clip.
func inkSeg(c *image.RGBA, x0, y0, w0, x1, y1, w1 float64, clip image.Rectangle) {
	r0, r1 := w0/2, w1/2
	rm := math.Max(r0, r1)
	clip = clip.Intersect(c.Bounds())
	minX, maxX := int(math.Floor(math.Min(x0, x1)-rm-1)), int(math.Ceil(math.Max(x0, x1)+rm+1))
	minY, maxY := int(math.Floor(math.Min(y0, y1)-rm-1)), int(math.Ceil(math.Max(y0, y1)+rm+1))
	minX, minY = max(minX, clip.Min.X), max(minY, clip.Min.Y)
	maxX, maxY = min(maxX, clip.Max.X-1), min(maxY, clip.Max.Y-1)
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5-x0, float64(y)+0.5-y0
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, (px*dx+py*dy)/l2))
			}
			d := math.Hypot(px-t*dx, py-t*dy)
			cov := r0 + (r1-r0)*t + 0.5 - d // 1 inside the stroke, falling to 0 across one pixel at its edge
			if cov <= 0 {
				continue
			}
			v := uint8(0)
			if cov < 1 {
				if !inkSoft {
					if cov < 0.5 {
						continue
					}
				} else {
					v = uint8(255 * (1 - cov))
				}
			}
			i := c.PixOffset(x, y)
			if c.Pix[i] > v { // ink only ever darkens
				c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = v, v, v, 255
			}
		}
	}
}

// InkStroke draws a whole stored stroke. at maps a stored point to the
// canvas; scale is how much larger than life it is drawn (widths follow).
func InkStroke(c *image.RGBA, pts [][3]int, at func(p [3]int) (float64, float64), scale float64, clip image.Rectangle) {
	var k inkPen
	for _, p := range pts {
		x, y := at(p)
		k.add(c, x, y, inkStrokeW(p[2], scale), clip)
	}
	k.end(c, clip)
}

// inkStrokeW is a stored width at a drawing scale. A line never gets finer
// than the nib's finest: shrunk handwriting must stay readable.
func inkStrokeW(w int, scale float64) float64 {
	if w <= 0 {
		return InkWidth
	}
	return math.Max(nibMin, inkW(w)*scale)
}
