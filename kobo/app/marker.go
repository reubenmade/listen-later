package main

import (
	"hash/fnv"
	"image"
	"image/color"
	"math"
)

// A highlight is drawn the way a highlighter pen leaves it: one stroke per
// line of text, each a little off level, with edges that wander, ends that
// overshoot the words by a different amount each time, and the colour
// doubled where one line's stroke runs into the next.
//
// Every stroke takes its shape from a seed, and the seed belongs to the line
// of text (the article and the first word on that line), not to the
// highlight. The edges are a function of where on the page they are, so a
// stroke that is extended — a finger still dragging — keeps every pixel it
// already had and only grows at the end. That is what lets the selection be
// drawn as the highlight itself while it is being made: lifting the finger
// changes nothing on the screen.

// hlBand is one stroke: the words it covers on one line.
type hlBand struct {
	R    image.Rectangle // the union of the word boxes
	Seed uint32
	Col  color.RGBA
}

// markerSeed is the seed for the line of a page beginning with word first.
func markerSeed(article string, first int) uint32 {
	h := fnv.New32a()
	h.Write([]byte(article))
	h.Write([]byte{byte(first), byte(first >> 8), byte(first >> 16), byte(first >> 24)})
	return h.Sum32()
}

// markerRand is a small deterministic generator (xorshift) giving [0,1).
type markerRand uint32

func (m *markerRand) next() float64 {
	x := uint32(*m)
	if x == 0 {
		x = 0x9e3779b9
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	*m = markerRand(x)
	return float64(x>>8) / float64(1<<24)
}

// markerOver is how far a stroke can reach outside its word boxes in any
// direction: what to add around a band when working out what to repaint.
const markerOver = 18

// markerStroke lays one stroke over the canvas, multiplying (ink over paper,
// and over ink already there). pageW anchors the tilt to the page.
func markerStroke(c *image.RGBA, b hlBand, pageW int) {
	if b.R.Empty() {
		return
	}
	rnd := markerRand(b.Seed)
	for i := 0; i < 4; i++ {
		rnd.next()
	}
	slope := (rnd.next() - 0.5) * 0.014 // a few pixels' rise across a full line
	lift := (rnd.next() - 0.5) * 4
	half := float64(b.R.Dy())/2 + 2.5 + rnd.next()*2.5 // a little taller than the line: strokes overlap
	type wave struct{ amp, k, ph float64 }
	waves := func() [2]wave {
		return [2]wave{
			{0.9 + rnd.next()*1.3, 2 * math.Pi / (150 + rnd.next()*170), rnd.next() * 2 * math.Pi},
			{0.4 + rnd.next()*0.7, 2 * math.Pi / (45 + rnd.next()*50), rnd.next() * 2 * math.Pi},
		}
	}
	topW, botW := waves(), waves()
	wob := func(w [2]wave, x float64) float64 {
		return w[0].amp*math.Sin(x*w[0].k+w[0].ph) + w[1].amp*math.Sin(x*w[1].k+w[1].ph)
	}
	// The ends belong to this stroke's extent, not to the line: seeded by
	// where they fall, so two highlights on a line end differently.
	end := func(x int) (over, slant float64) {
		e := markerRand(b.Seed ^ uint32(x)*2654435761)
		e.next()
		e.next()
		return 1 + e.next()*8, (e.next() - 0.5) * 12
	}
	overL, slantL := end(b.R.Min.X)
	overR, slantR := end(b.R.Max.X)
	xL, xR := float64(b.R.Min.X)-overL, float64(b.R.Max.X)+overR
	cy := float64(b.R.Min.Y+b.R.Max.Y) / 2
	mid := func(x float64) float64 { return cy + lift + slope*(x-float64(pageW)/2) }

	const corner = 7.0
	inv := [3]float64{255 - float64(b.Col.R), 255 - float64(b.Col.G), 255 - float64(b.Col.B)}
	clip := c.Bounds()
	x0, x1 := int(math.Floor(xL-7)), int(math.Ceil(xR+7))
	for x := max(x0, clip.Min.X); x < min(x1, clip.Max.X); x++ {
		fx := float64(x) + 0.5
		m := mid(fx)
		top, bot := m-half+wob(topW, fx), m+half+wob(botW, fx)
		for y := max(int(math.Floor(top)), clip.Min.Y); y < min(int(math.Ceil(bot)), clip.Max.Y); y++ {
			fy := float64(y) + 0.5
			cov := clamp01(fy-top+0.5) * clamp01(bot-fy+0.5)
			// the ends: slanted, with the corners taken off
			t := (fy - m) / half // -1 at the top edge .. 1 at the bottom
			in := 0.0
			if d := math.Max(half-math.Abs(fy-m), 0); d < corner {
				in = corner - math.Sqrt(corner*corner-(corner-d)*(corner-d))
			}
			cov *= clamp01(fx-(xL+slantL*t/2+in)+0.5) * clamp01((xR+slantR*t/2-in)-fx+0.5)
			if cov <= 0 {
				continue
			}
			i := c.PixOffset(x, y)
			for k := 0; k < 3; k++ {
				c.Pix[i+k] = uint8(float64(c.Pix[i+k])*(255-cov*inv[k])/255 + 0.5)
			}
		}
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// bandsDiffer is the area to repaint going from one set of strokes to
// another, with room for the overshoot. A stroke that only grew or shrank
// along its line costs just the stretch that changed: the rest of it is
// pixel for pixel what it was.
func bandsDiffer(old, new []hlBand) image.Rectangle {
	var r image.Rectangle
	same := func(a, b hlBand) bool {
		return a.Seed == b.Seed && a.Col == b.Col && a.R.Min.Y == b.R.Min.Y && a.R.Max.Y == b.R.Max.Y &&
			a.R.Min.X < b.R.Max.X && b.R.Min.X < a.R.Max.X
	}
	span := func(y0, y1, xa, xb int) {
		if xa != xb {
			r = r.Union(image.Rect(min(xa, xb), y0, max(xa, xb), y1).Inset(-markerOver))
		}
	}
	matched := make([]bool, len(new))
	for _, o := range old {
		found := false
		for i, n := range new {
			if !matched[i] && same(o, n) {
				matched[i], found = true, true
				span(o.R.Min.Y, o.R.Max.Y, o.R.Min.X, n.R.Min.X)
				span(o.R.Min.Y, o.R.Max.Y, o.R.Max.X, n.R.Max.X)
				break
			}
		}
		if !found {
			r = r.Union(o.R.Inset(-markerOver))
		}
	}
	for i, n := range new {
		if !matched[i] {
			r = r.Union(n.R.Inset(-markerOver))
		}
	}
	return r
}
