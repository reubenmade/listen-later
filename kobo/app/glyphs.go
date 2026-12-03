package main

import (
	"image"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Characters a font has no glyph for would print as a box (tofu): web text
// is full of non-breaking hyphens, narrow no-break spaces and joiners that
// Literata and Atkinson leave out. Every face is wrapped so such a character
// is drawn as the nearest one the font does have, and the invisible ones are
// drawn as nothing.
//
// The substitution happens only at the glyph: the text itself is untouched,
// so byte offsets, highlights and quote anchors stay exactly where they were,
// and a non-breaking character still does not break a line.

// zeroWidth characters take no room and draw nothing, whatever the font says.
// The soft hyphen is here too: Literata has a visible glyph for it, but it
// only means "you may break here", and the reader never hyphenates.
var zeroWidth = map[rune]bool{
	0x00AD: true, // soft hyphen
	0x200B: true, // zero width space
	0x200C: true, // zero width non-joiner
	0x200D: true, // zero width joiner
	0x200E: true, // left-to-right mark
	0x200F: true, // right-to-left mark
	0x2060: true, // word joiner
	0xFEFF: true, // zero width no-break space (BOM)
}

// glyphFallbacks lists stand-ins for a missing character, best first; the
// first one the font has is used.
var glyphFallbacks = map[rune][]rune{
	// hyphens and dashes
	0x2010: {'-'},                 // hyphen
	0x2011: {0x2010, '-'},         // non-breaking hyphen ("century‑old")
	0x2012: {0x2013, '-'},         // figure dash
	0x2015: {0x2014, 0x2013, '-'}, // horizontal bar
	0x2212: {0x2013, '-'},         // minus sign
	0x2043: {0x2022, '-'},         // hyphen bullet
	0x2E3A: {0x2014},              // two-em dash
	// spaces: each still keeps its line from breaking, as before
	0x00A0: {' '},
	0x2000: {' '}, 0x2001: {' '}, 0x2002: {' '}, 0x2003: {' '},
	0x2004: {' '}, 0x2005: {' '}, 0x2006: {' '}, 0x2007: {' '},
	0x2008: {' '}, 0x2009: {' '}, 0x200A: {' '},
	0x202F: {0x2009, ' '}, // narrow no-break space
	0x205F: {0x2009, ' '}, // medium mathematical space
	0x3000: {' '},         // ideographic space
	// quotes, primes and apostrophes
	0x2018: {'\''}, 0x2019: {'\''}, 0x201A: {','},
	0x201C: {'"'}, 0x201D: {'"'}, 0x201E: {'"'},
	0x2039: {'<'}, 0x203A: {'>'},
	0x2032: {0x2019, '\''}, // prime
	0x2033: {0x201D, '"'},  // double prime
	0x02BC: {0x2019, '\''}, // modifier apostrophe
	0x02BB: {0x2018, '\''}, // ʻokina
	0x00B4: {0x2019, '\''}, // acute accent used as apostrophe
	0x2027: {0x00B7, '.'},  // hyphenation point
	0x2026: {'.'},          // ellipsis (rare: every font has it)
	// bullets and marks
	0x2022: {0x00B7, '*'},
	0x25CF: {0x2022, 0x00B7, '*'}, // black circle
	0x25E6: {0x2022, 0x00B7, 'o'}, // white bullet
	0x25AA: {0x2022, 0x00B7, '*'}, // black small square
	0x25A0: {0x2022, 0x00B7, '*'},
	0x2219: {0x2022, 0x00B7}, // bullet operator
	0x2713: {0x221A, 'v'},    // check mark
	0x2714: {0x221A, 'v'},
	0x2717: {0x00D7, 'x'}, // ballot x
	0x2718: {0x00D7, 'x'},
	// arrows and maths
	0x2192: {'>'},
	0x2190: {'<'},
	0x21D2: {0x2192, '>'},
	0x21D0: {0x2190, '<'},
	0x2264: {'<'},
	0x2265: {'>'},
	0x2044: {'/'}, // fraction slash
	0x2215: {'/'}, // division slash
	// macron vowels (te reo Māori), which Atkinson only partly has
	0x0100: {'A'}, 0x0101: {'a'}, 0x0112: {'E'}, 0x0113: {'e'},
	0x012A: {'I'}, 0x012B: {'i'}, 0x014C: {'O'}, 0x014D: {'o'},
	0x016A: {'U'}, 0x016B: {'u'},
}

// glyphFace is a font face whose missing characters are drawn as stand-ins.
// The substitution table is worked out once, when the face is made, so
// drawing never writes to shared state.
type glyphFace struct {
	font.Face
	sub map[rune]rune // missing character -> the stand-in the font has
}

func newGlyphFace(f *sfnt.Font, face font.Face) font.Face {
	var buf sfnt.Buffer
	has := func(r rune) bool {
		i, err := f.GlyphIndex(&buf, r)
		if err != nil || i == 0 {
			return false
		}
		// A glyph with no advance is a combining mark: Literata's U+02BB
		// (the okina) is one, and would sit on top of the next letter.
		a, ok := face.GlyphAdvance(r)
		return ok && a > 0
	}
	sub := map[rune]rune{}
	for r, alts := range glyphFallbacks {
		if has(r) {
			continue
		}
		for _, a := range alts {
			if has(a) {
				sub[r] = a
				break
			}
		}
	}
	return &glyphFace{Face: face, sub: sub}
}

func (g *glyphFace) rune(r rune) rune {
	if s, ok := g.sub[r]; ok {
		return s
	}
	return r
}

func (g *glyphFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	if zeroWidth[r] {
		return image.Rectangle{}, nil, image.Point{}, 0, true
	}
	return g.Face.Glyph(dot, g.rune(r))
}

func (g *glyphFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	if zeroWidth[r] {
		return fixed.Rectangle26_6{}, 0, true
	}
	return g.Face.GlyphBounds(g.rune(r))
}

func (g *glyphFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) {
	if zeroWidth[r] {
		return 0, true
	}
	return g.Face.GlyphAdvance(g.rune(r))
}

func (g *glyphFace) Kern(r0, r1 rune) fixed.Int26_6 {
	if zeroWidth[r0] || zeroWidth[r1] {
		return 0
	}
	return g.Face.Kern(g.rune(r0), g.rune(r1))
}
