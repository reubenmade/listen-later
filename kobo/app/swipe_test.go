//go:build sim

package main

import "testing"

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
