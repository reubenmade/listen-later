package main

import (
	"image"
	"image/color"
	"log"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// Face bundles a font face with its line height in pixels.
type Face struct {
	F    font.Face
	Line int // baseline-to-baseline
	Asc  int // ascent above baseline
}

var (
	H1     Face // screen titles
	H2     Face // section headers
	Body   Face
	BodyIt Face
	Bold   Face
	Small  Face
	Key    Face // on-screen keyboard caps

	// The home feed's cards: a little larger than Body and set with open
	// leading, so a card reads like a paragraph, not a list of facts.
	CardText  Face
	CardIt    Face
	CardBold  Face
	CardSmall Face
)

// mustFaceLead is mustFace with the line height set to lead x the size; the
// extra leading is split above and below the text.
func mustFaceLead(ttf []byte, sizePx, lead float64) Face {
	f := mustFace(ttf, sizePx)
	line := int(sizePx*lead + 0.5)
	f.Asc += (line - f.Line) / 2
	f.Line = line
	return f
}

func mustFace(ttf []byte, sizePx float64) Face {
	f, err := opentype.Parse(ttf)
	if err != nil {
		log.Fatalf("font parse: %v", err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size: sizePx, DPI: 72, Hinting: font.HintingFull,
	})
	if err != nil {
		log.Fatalf("font face: %v", err)
	}
	m := face.Metrics()
	return Face{
		F:    newGlyphFace(f, face),
		Line: (m.Height + m.Height/6).Ceil(),
		Asc:  m.Ascent.Ceil(),
	}
}

func InitFonts() {
	// Sized for a 300ppi panel (Libra 2: 1264x1680).
	H1 = mustFace(gobold.TTF, 56)
	H2 = mustFace(gobold.TTF, 30)
	Body = mustFace(goregular.TTF, 34)
	BodyIt = mustFace(goitalic.TTF, 34)
	Bold = mustFace(gobold.TTF, 34)
	Small = mustFace(goregular.TTF, 26)
	Key = mustFace(gobold.TTF, 38)
	CardText = mustFaceLead(goregular.TTF, 36, 1.55)
	CardIt = mustFaceLead(goitalic.TTF, 36, 1.55)
	CardBold = mustFaceLead(gobold.TTF, 36, 1.4)
	CardSmall = mustFaceLead(goregular.TTF, 28, 1.45)
}

// DrawString draws s with its baseline at y, returns the advance in pixels.
func DrawString(c *image.RGBA, f Face, s string, x, y int, g uint8) int {
	d := font.Drawer{
		Dst:  c,
		Src:  image.NewUniform(color.Gray{Y: g}),
		Face: f.F,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(s)
	return (d.Dot.X - fixed.I(x)).Ceil()
}

func Measure(f Face, s string) int {
	return font.MeasureString(f.F, s).Ceil()
}

// DrawStringTop draws with the TOP of the text at y (not the baseline).
func DrawStringTop(c *image.RGBA, f Face, s string, x, y int, g uint8) int {
	return DrawString(c, f, s, x, y+f.Asc, g)
}

// Word is a laid-out word with its hit box, used for highlight selection.
type Word struct {
	S string
	R image.Rectangle // hit box (full line height)
	B int             // baseline y
}

// LayoutWords wraps text into lines of maxW starting at (x, y).
// Returns the positioned words and the y just below the last line.
func LayoutWords(f Face, text string, x, y, maxW int) ([]Word, int) {
	return LayoutWordsBy(f, text, x, y, maxW, func(w string) int { return Measure(f, w) })
}

// LayoutWordsBy is LayoutWords with the word width from measure (bionic
// reading draws a word wider than the face alone would).
func LayoutWordsBy(f Face, text string, x, y, maxW int, measure func(string) int) ([]Word, int) {
	var out []Word
	space := Measure(f, " ")
	cx, cy := x, y
	for _, w := range strings.Fields(text) {
		ww := measure(w)
		if cx+ww > x+maxW && cx > x {
			cx = x
			cy += f.Line
		}
		out = append(out, Word{
			S: w,
			R: image.Rect(cx-space/2, cy, cx+ww+space/2, cy+f.Line),
			B: cy + f.Asc,
		})
		cx += ww + space
	}
	if len(out) > 0 {
		cy += f.Line
	}
	return out, cy
}

// DrawWords renders previously laid-out words.
func DrawWords(c *image.RGBA, f Face, words []Word, g uint8) {
	for _, w := range words {
		space := Measure(f, " ")
		DrawString(c, f, w.S, w.R.Min.X+space/2, w.B, g)
	}
}

// WrapDraw is a convenience: layout + draw, returns end y.
func WrapDraw(c *image.RGBA, f Face, text string, x, y, maxW int, g uint8) int {
	words, endY := LayoutWords(f, text, x, y, maxW)
	DrawWords(c, f, words, g)
	return endY
}

// WrapDrawMax is WrapDraw limited to maxLines lines (the rest is dropped).
func WrapDrawMax(c *image.RGBA, f Face, text string, x, y, maxW int, g uint8, maxLines int) int {
	words, endY := LayoutWords(f, text, x, y, maxW)
	limit := y + maxLines*f.Line
	var kept []Word
	for _, w := range words {
		if w.R.Min.Y < limit {
			kept = append(kept, w)
		}
	}
	DrawWords(c, f, kept, g)
	return min(endY, limit)
}
