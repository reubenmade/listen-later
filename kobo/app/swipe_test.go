//go:build sim

package main

import (
	"math"
	"math/rand"
	"testing"
)

// A path drawn straight through the centres of a word's keys must decode to
// that word, on the real key layout.
func TestSwipeDecode(t *testing.T) {
	InitFonts()
	d := NewSimDisplay(t.TempDir(), 1264, 1680)
	a := NewApp(d, OpenStore(t.TempDir()))
	k := NewKeys(a)
	cen, kw := k.centres()
	for _, word := range []string{"hello", "paper", "because", "the", "practice", "obstacle", "reading", "this", "would", "work"} {
		var path [][2]int
		var prev fpt
		for i := 0; i < len(word); i++ {
			c := cen[word[i]]
			if i > 0 {
				for s := 1; s < 6; s++ {
					path = append(path, [2]int{int(prev.x + (c.x-prev.x)*float64(s)/6), int(prev.y + (c.y-prev.y)*float64(s)/6)})
				}
			}
			path = append(path, [2]int{int(c.x), int(c.y)})
			prev = c
		}
		got := swipeDecode(path, cen, kw)
		if len(got) == 0 || got[0] != word {
			t.Errorf("%q decoded as %v", word, got)
		}
	}
}

// swipeTrial draws a word the way a hand does: each key missed by a little
// (sigma, in key widths), corners cut, and now and then (slip) the stroke
// ending on a neighbouring key.
func swipeTrial(r *rand.Rand, word string, cen map[byte]fpt, kw float64, sigma, slip float64) [][2]int {
	var stops []fpt
	for i := 0; i < len(word); i++ {
		if i > 0 && word[i] == word[i-1] {
			continue
		}
		c := cen[word[i]]
		stops = append(stops, fpt{c.x + r.NormFloat64()*sigma*kw, c.y + r.NormFloat64()*sigma*kw})
	}
	if r.Float64() < slip {
		a := r.Float64() * 2 * math.Pi
		l := &stops[len(stops)-1]
		l.x += math.Cos(a) * kw
		l.y += math.Sin(a) * kw * 0.6
	}
	var path [][2]int
	for i, s := range stops {
		if i > 0 {
			p := stops[i-1]
			for k := 1; k < 8; k++ {
				path = append(path, [2]int{int(p.x + (s.x-p.x)*float64(k)/8), int(p.y + (s.y-p.y)*float64(k)/8)})
			}
		}
		path = append(path, [2]int{int(s.x), int(s.y)})
	}
	// cut the corners: a moving average along the path, ends kept
	out := make([][2]int, len(path))
	for i := range path {
		x, y, n := 0, 0, 0
		for j := max(i-3, 0); j <= min(i+3, len(path)-1); j++ {
			x, y, n = x+path[j][0], y+path[j][1], n+1
		}
		out[i] = [2]int{x / n, y / n}
	}
	out[0], out[len(out)-1] = path[0], path[len(path)-1]
	return out
}

// swipeAccuracy swipes words drawn in proportion to how often they are used
// and says how often the right one came first, and how often it was offered.
func swipeAccuracy(k *Keys, sigma, slip float64, trials int) (top1, top4 float64) {
	cen, kw := k.centres()
	r := rand.New(rand.NewSource(7))
	swipeInit()
	byRank := map[int]string{}
	total := 0
	for _, ws := range swipeByFirst {
		for _, w := range ws {
			byRank[w.rank] = w.w
			total = max(total, w.rank)
		}
	}
	n1, n4, n := 0, 0, 0
	for n < trials {
		rank := int(math.Exp(r.Float64()*math.Log(float64(total)+3))) - 3 // Zipf
		w, ok := byRank[rank]
		if !ok {
			continue
		}
		n++
		got := swipeDecode(swipeTrial(r, w, cen, kw, sigma, slip), cen, kw)
		for i, g := range got {
			if g == w {
				if i == 0 {
					n1++
				}
				n4++
			}
		}
	}
	return float64(n1) / float64(n), float64(n4) / float64(n)
}

// Strokes drawn with a hand's error must still mostly decode, and a stroke
// for "to" that stops a key short, on "i", is still "to".
func TestSwipeSloppy(t *testing.T) {
	InitFonts()
	d := NewSimDisplay(t.TempDir(), 1264, 1680)
	a := NewApp(d, OpenStore(t.TempDir()))
	k := NewKeys(a)
	cen, kw := k.centres()
	pt := func(c fpt) [2]int { return [2]int{int(c.x), int(c.y)} }
	mid := fpt{(cen['t'].x + cen['i'].x) / 2, cen['t'].y}
	if got := swipeDecode([][2]int{pt(cen['t']), pt(mid), pt(cen['i'])}, cen, kw); len(got) == 0 || got[0] != "to" {
		t.Errorf("t to i decoded as %v, want to first", got)
	}
	for _, c := range []struct {
		name        string
		sigma, slip float64
		top1, top4  float64
	}{{"exact", 0, 0, 0.80, 0.94}, {"noisy", 0.25, 0.15, 0.68, 0.86}, {"sloppy", 0.35, 0.3, 0.53, 0.75}} {
		a1, a4 := swipeAccuracy(k, c.sigma, c.slip, 2000)
		t.Logf("%s: first %.3f, offered %.3f", c.name, a1, a4)
		if a1 < c.top1 || a4 < c.top4 {
			t.Errorf("%s strokes: first %.3f (want %.2f), offered %.3f (want %.2f)", c.name, a1, c.top1, a4, c.top4)
		}
	}
}
