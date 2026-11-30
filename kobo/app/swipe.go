package main

import (
	_ "embed"
	"math"
	"sort"
	"strings"
)

// Swipe typing: drag across the letters of a word instead of tapping them.
// The path is matched against a list of common words by shape — each word
// has an ideal path through the centres of its keys, and the closest ideal
// path wins, with a small preference for commoner words.

//go:embed assets/words.txt
var swipeWordList string // one word per line, commonest first

type swipeWord struct {
	w    string
	rank int
}

var swipeByFirst map[byte][]swipeWord

func swipeInit() {
	if swipeByFirst != nil {
		return
	}
	swipeByFirst = map[byte][]swipeWord{}
	for i, w := range strings.Split(swipeWordList, "\n") {
		if len(w) >= 2 {
			swipeByFirst[w[0]] = append(swipeByFirst[w[0]], swipeWord{w, i})
		}
	}
}

type fpt struct{ x, y float64 }

func fdist(a, b fpt) float64 { return math.Hypot(a.x-b.x, a.y-b.y) }

// resample returns n points evenly spaced along the polyline.
func resample(p []fpt, n int) []fpt {
	if len(p) == 0 {
		return nil
	}
	total := 0.0
	for i := 1; i < len(p); i++ {
		total += fdist(p[i-1], p[i])
	}
	out := make([]fpt, 0, n)
	if total == 0 {
		for i := 0; i < n; i++ {
			out = append(out, p[0])
		}
		return out
	}
	step := total / float64(n-1)
	out = append(out, p[0])
	acc, target := 0.0, step
	for i := 1; i < len(p) && len(out) < n; i++ {
		seg := fdist(p[i-1], p[i])
		for seg > 0 && acc+seg >= target && len(out) < n {
			t := (target - acc) / seg
			out = append(out, fpt{p[i-1].x + (p[i].x-p[i-1].x)*t, p[i-1].y + (p[i].y-p[i-1].y)*t})
			target += step
		}
		acc += seg
	}
	for len(out) < n {
		out = append(out, p[len(p)-1])
	}
	return out
}

// swipeDecode turns a path over the keyboard into candidate words, best
// first. centres maps each letter to the middle of its key; keyW is a key's
// width (the unit distances are measured in).
func swipeDecode(path [][2]int, centres map[byte]fpt, keyW float64) []string {
	swipeInit()
	if len(path) < 2 || keyW <= 0 {
		return nil
	}
	user := make([]fpt, len(path))
	length := 0.0
	for i, p := range path {
		user[i] = fpt{float64(p[0]), float64(p[1])}
		if i > 0 {
			length += fdist(user[i-1], user[i])
		}
	}
	const n = 32
	u := resample(user, n)
	start, end := user[0], user[len(user)-1]

	type cand struct {
		w     string
		score float64
	}
	var cands []cand
	for first, words := range swipeByFirst {
		c0, ok := centres[first]
		if !ok || fdist(c0, start) > keyW*1.3 { // must begin on or beside its first letter
			continue
		}
		for _, sw := range words {
			w := sw.w
			cl, ok := centres[w[len(w)-1]]
			if !ok || fdist(cl, end) > keyW*1.3 {
				continue
			}
			ideal := make([]fpt, 0, len(w))
			ilen := 0.0
			for i := 0; i < len(w); i++ {
				if i > 0 && w[i] == w[i-1] {
					continue // a doubled letter is one stop
				}
				c, ok := centres[w[i]]
				if !ok {
					ideal = nil
					break
				}
				if len(ideal) > 0 {
					ilen += fdist(ideal[len(ideal)-1], c)
				}
				ideal = append(ideal, c)
			}
			if len(ideal) < 2 {
				continue
			}
			// the drawn path can cut corners or overshoot, but not by this much
			if ilen < length*0.55-keyW || ilen > length*1.6+keyW {
				continue
			}
			v := resample(ideal, n)
			d := 0.0
			for i := range u {
				d += fdist(u[i], v[i])
			}
			d = d / float64(n) / keyW
			// where the stroke starts and ends says most about which word it is
			ends := (fdist(c0, start) + fdist(cl, end)) / keyW
			cands = append(cands, cand{w, d + 0.5*ends + 0.02*math.Log(float64(sw.rank)+2)})
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].score < cands[j].score })
	var out []string
	for i := 0; i < len(cands) && i < 4; i++ {
		if cands[i].score > cands[0].score+0.6 { // far worse than the best: not worth offering
			break
		}
		out = append(out, cands[i].w)
	}
	return out
}
