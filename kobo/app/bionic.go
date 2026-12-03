package main

import (
	"image"
	"unicode"
)

// Bionic reading: the opening letters of each word are set in bold, so the
// eye lands on a fixation point and the rest of the word is filled in.
//
// It is a way of DRAWING the text, nothing more. The stored text, the word
// list, block numbers and highlight anchors are exactly what they are with
// it off; only the pixels change (and, because a bold prefix is a little
// wider, where lines wrap, which any font change does too).
//
// Only body text gets it: headings are bold already, and note numbers,
// list bullets and margins are drawn as before.

// bionicSeg is a run of a word drawn in one weight.
type bionicSeg struct {
	S    string
	Bold bool
}

// bionicLetters is how many letters of a word of n letters go bold: about
// two fifths, at least one. Short words get one letter, so "a", "of" and
// "the" do not turn into a wall of bold.
func bionicLetters(n int) int {
	switch {
	case n <= 0:
		return 0
	case n <= 3:
		return 1
	case n == 4:
		return 2
	default:
		return (n*45 + 50) / 100
	}
}

// bionicSplit cuts a laid-out word ("“century-old,”") into runs. Each run of
// letters and digits is a word of its own ("century", "old") and gets its
// own bold opening; an apostrophe inside a run ("don't") keeps it one word
// but is not counted. Punctuation is drawn regular.
func bionicSplit(w string) []bionicSeg {
	r := []rune(w)
	isLetter := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }
	isJoin := func(i int) bool { // an apostrophe between two letters
		c := r[i]
		return (c == '\'' || c == '’') && i > 0 && i+1 < len(r) && isLetter(r[i-1]) && isLetter(r[i+1])
	}
	var segs []bionicSeg
	push := func(s string, bold bool) {
		if s == "" {
			return
		}
		if n := len(segs); n > 0 && segs[n-1].Bold == bold {
			segs[n-1].S += s
			return
		}
		segs = append(segs, bionicSeg{s, bold})
	}
	for i := 0; i < len(r); {
		if !isLetter(r[i]) {
			push(string(r[i]), false)
			i++
			continue
		}
		j, letters := i, 0
		for j < len(r) && (isLetter(r[j]) || isJoin(j)) {
			if isLetter(r[j]) {
				letters++
			}
			j++
		}
		bold := bionicLetters(letters)
		k := i
		for seen := 0; k < j && seen < bold; k++ {
			if isLetter(r[k]) {
				seen++
			}
		}
		push(string(r[i:k]), true)
		push(string(r[k:j]), false)
		i = j
	}
	return segs
}

// bionicMeasure is the width of a word drawn bionic in reg/bold.
func bionicMeasure(reg, bold Face, w string) int {
	n := 0
	for _, s := range bionicSplit(w) {
		f := reg
		if s.Bold {
			f = bold
		}
		n += Measure(f, s.S)
	}
	return n
}

// drawBionic draws a word with its opening letters in bold; returns the
// advance.
func drawBionic(c *image.RGBA, reg, bold Face, w string, x, y int, g uint8) int {
	x0 := x
	for _, s := range bionicSplit(w) {
		f := reg
		if s.Bold {
			f = bold
		}
		x += DrawString(c, f, s.S, x, y, g)
	}
	return x - x0
}

// bodyMeasure measures a word of body text as the reader will draw it.
func bodyMeasure(w string) int {
	if RS.Bionic {
		return bionicMeasure(rdBody, rdBodyBold, w)
	}
	return Measure(rdBody, w)
}

// drawBody draws a word of body text as the reader settings say.
func drawBody(c *image.RGBA, w string, x, y int, g uint8) int {
	if RS.Bionic {
		return drawBionic(c, rdBody, rdBodyBold, w, x, y, g)
	}
	return DrawString(c, rdBody, w, x, y, g)
}
