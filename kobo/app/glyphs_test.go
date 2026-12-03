package main

import (
	"testing"

	"golang.org/x/image/math/fixed"
)

func s(rs ...rune) string { return string(rs) }

// A non-breaking hyphen is missing from Literata: it must measure and draw as
// a hyphen, not a box, and the invisible characters must take no room.
func TestGlyphFallbacks(t *testing.T) {
	f := mustFace(fontBytes("literata", false), 34)
	nbh := "century" + s(0x2011) + "old"
	if a, b := Measure(f, nbh), Measure(f, "century"+s(0x2010)+"old"); a != b {
		t.Errorf("non-breaking hyphen measures %d, hyphen %d", a, b)
	}
	zw := "foo" + s(0x200B) + "bar" + s(0x00AD) + "baz" + s(0xFEFF, 0x2060)
	if a, b := Measure(f, zw), Measure(f, "foobarbaz"); a != b {
		t.Errorf("zero-width characters take room: %d vs %d", a, b)
	}
	if a, b := Measure(f, "10"+s(0x202F)+"km"), Measure(f, "10"+s(0x2009)+"km"); a != b {
		t.Errorf("narrow no-break space %d, thin space %d", a, b)
	}
	at := mustFace(fontBytes("atkinson", false), 34)
	if a, b := Measure(at, "t"+s(0x014D)+"t"+s(0x014D)), Measure(at, "toto"); a != b {
		t.Errorf("missing o-macron in Atkinson: %d vs %d", a, b)
	}
	// Every face draws something for every character in the table.
	for _, face := range []Face{f, at, mustFace(fontBytes("", false), 34)} {
		g := face.F.(*glyphFace)
		for r := range glyphFallbacks {
			if _, _, _, adv, _ := g.Glyph(fixed.Point26_6{}, r); adv == 0 {
				t.Errorf("U+%04X draws nothing", r)
			}
		}
	}
}
