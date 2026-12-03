package main

import (
	"embed"
	"fmt"
	"image"
	"log"
	"strings"
	"unicode/utf8"

	"github.com/reubenmade/kobo-pkm/kit"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
)

//go:embed fonts/*.ttf
var fontFS embed.FS

// The companion's type: Literata for the book (it should feel like the page
// in your hands), Atkinson for the companion's own voice, so the two never
// blur.
type typeSet struct {
	Body, BodyIt, BodyBold   kit.Face // the book's text
	Small, SmallIt           kit.Face // the book's text, compact (snippets, lists)
	Title, Head              kit.Face // book headings
	UI, UIBold, UISmall, Tag kit.Face // the companion talking
	Huge, Big                kit.Face // numbers: page, clock
}

var T typeSet

func face(file string, px float64) kit.Face {
	raw, err := fontFS.ReadFile("fonts/" + file)
	if err != nil {
		log.Fatal(err)
	}
	f, err := opentype.Parse(raw)
	if err != nil {
		log.Fatal(err)
	}
	fc, err := opentype.NewFace(f, &opentype.FaceOptions{Size: px, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		log.Fatal(err)
	}
	m := fc.Metrics()
	return kit.Face{F: fc, Line: (m.Height + m.Height/5).Ceil(), Asc: m.Ascent.Ceil()}
}

func initType() {
	kit.InitFonts()
	T = typeSet{
		Body:     face("Literata-Regular.ttf", 36),
		BodyIt:   face("Literata-Italic.ttf", 36),
		BodyBold: face("Literata-Bold.ttf", 36),
		Small:    face("Literata-Regular.ttf", 30),
		SmallIt:  face("Literata-Italic.ttf", 30),
		Title:    face("Literata-Bold.ttf", 56),
		Head:     face("Literata-Bold.ttf", 40),
		UI:       face("AtkinsonHyperlegible-Regular.ttf", 34),
		UIBold:   face("AtkinsonHyperlegible-Bold.ttf", 34),
		UISmall:  face("AtkinsonHyperlegible-Regular.ttf", 27),
		Tag:      face("AtkinsonHyperlegible-Bold.ttf", 24),
		Huge:     face("Literata-Bold.ttf", 150),
		Big:      face("AtkinsonHyperlegible-Bold.ttf", 64),
	}
}

// ---- layout -----------------------------------------------------------------

// LWord is one laid-out word of the book, with its byte offset in its block so
// a tap or a stroke can be anchored to the text.
type LWord struct {
	S   string
	R   image.Rectangle
	B   int // baseline
	Off int
}

// LBreak is a print page boundary inside the laid-out text.
type LBreak struct {
	Page string
	X, Y int // where the new page starts (top-left of its first word)
}

type LBlock struct {
	B      int
	R      image.Rectangle // the block's box (column width)
	Words  []LWord
	Breaks []LBreak
	Face   kit.Face
}

// Column is a stretch of the book laid out into a rectangle.
type Column struct {
	Blocks []LBlock
	From   Pos
	End    Pos // first position not shown
	R      image.Rectangle
}

type ColOpts struct {
	Face     kit.Face // body face (default T.Body)
	Gutter   int      // left margin reserved for page labels
	ParaGap  int
	MaxH     int  // 0 = the rect's height
	NoTitles bool // skip chapter/part titles
	Stop     *Pos // stop here (exclusive), e.g. the next print page
}

// Layout sets the book from 'from' into r until it is full.
func Layout(b *Book, from Pos, r image.Rectangle, o ColOpts) Column {
	if o.Face.F == nil {
		o.Face = T.Body
	}
	if o.ParaGap == 0 {
		o.ParaGap = o.Face.Line / 3
	}
	col := Column{From: from, R: r}
	y := r.Min.Y
	maxY := r.Max.Y
	if o.MaxH > 0 {
		maxY = r.Min.Y + o.MaxH
	}
	x0 := r.Min.X + o.Gutter
	w := r.Max.X - x0
	for bi := from.B; bi < len(b.Blocks); bi++ {
		bl := b.Blocks[bi]
		if o.NoTitles && (bl.K == "h" || bl.K == "part") {
			continue
		}
		start := 0
		if bi == from.B {
			start = clamp(from.Off, 0, len(bl.T))
		}
		if o.Stop != nil && !(Pos{bi, start}).Less(*o.Stop) {
			col.End = *o.Stop
			return col
		}
		stopAt := -1
		if o.Stop != nil && o.Stop.B == bi {
			stopAt = o.Stop.Off
		}
		lb, h, cut := layBlock(b, bi, start, stopAt, x0, y, w, maxY-y, o)
		if stopAt >= 0 && cut < 0 {
			col.Blocks = append(col.Blocks, lb)
			col.End = *o.Stop
			return col
		}
		if len(lb.Words) == 0 && bl.K != "break" {
			col.End = Pos{bi, start}
			return col
		}
		col.Blocks = append(col.Blocks, lb)
		if cut >= 0 {
			col.End = Pos{bi, cut}
			return col
		}
		y += h + o.ParaGap
		if y >= maxY {
			col.End = Pos{bi + 1, 0}
			return col
		}
	}
	col.End = Pos{len(b.Blocks), 0}
	return col
}

// layBlock lays one block out from byte offset start. It returns the block,
// its height, and the offset it was cut at for lack of room (-1 if whole).
func layBlock(b *Book, bi, start, stopAt, x, y, w, room int, o ColOpts) (LBlock, int, int) {
	bl := b.Blocks[bi]
	f := o.Face
	indent := 0
	switch bl.K {
	case "h":
		f = T.Title
	case "part":
		f = T.UIBold
	case "sub":
		f = T.Head
	case "quote", "caption":
		f = faceLike(o.Face, true)
		indent = 50
	case "li":
		indent = 50
	case "break":
		h := f.Line
		if h > room {
			return LBlock{B: bi}, 0, 0
		}
		return LBlock{B: bi, R: image.Rect(x, y, x+w, y+h), Face: f}, h, -1
	}
	lb := LBlock{B: bi, Face: f}
	space := kit.Measure(f, " ")
	cx, cy := x+indent, y
	if bl.K == "h" {
		cy += f.Line / 2
	}
	brk := 0
	for brk < len(bl.Pg) && bl.Pg[brk].At < start {
		brk++
	}
	if start > 0 && brk > 0 && bl.Pg[brk-1].At == start {
		brk--
	}
	cut := -1
	for _, wd := range wordsFrom(bl.T, start) {
		if stopAt >= 0 && wd.Off >= stopAt {
			break
		}
		ww := kit.Measure(f, wd.S)
		if cx+ww > x+w && cx > x+indent {
			cx = x + indent
			cy += f.Line
		}
		if cy+f.Line > y+room {
			cut = wd.Off
			break
		}
		for brk < len(bl.Pg) && bl.Pg[brk].At <= wd.Off {
			lb.Breaks = append(lb.Breaks, LBreak{Page: bl.Pg[brk].Page, X: cx, Y: cy})
			brk++
		}
		lb.Words = append(lb.Words, LWord{S: wd.S, R: image.Rect(cx-space/2, cy, cx+ww+space/2, cy+f.Line), B: cy + f.Asc, Off: wd.Off})
		cx += ww + space
	}
	h := 0
	if len(lb.Words) > 0 {
		h = lb.Words[len(lb.Words)-1].R.Max.Y - y
	}
	if bl.K == "h" {
		h += f.Line / 2
	}
	lb.R = image.Rect(x, y, x+w, y+h)
	return lb, h, cut
}

var faceCache = map[string]kit.Face{}

// BodyAt is the book face at a pixel size (cached).
func BodyAt(px int, italic bool) kit.Face {
	file := "Literata-Regular.ttf"
	if italic {
		file = "Literata-Italic.ttf"
	}
	key := fmt.Sprint(file, px)
	if f, ok := faceCache[key]; ok {
		return f
	}
	f := face(file, float64(px))
	faceCache[key] = f
	faceSize[f.F] = px
	return f
}

var faceSize = map[font.Face]int{}

func faceLike(f kit.Face, italic bool) kit.Face {
	if px, ok := faceSize[f.F]; ok {
		return BodyAt(px, italic)
	}
	if f == T.Small || f == T.SmallIt {
		if italic {
			return T.SmallIt
		}
		return T.Small
	}
	if italic {
		return T.BodyIt
	}
	return T.Body
}

type wordAt struct {
	S   string
	Off int
}

func wordsFrom(t string, start int) []wordAt {
	var out []wordAt
	i := start
	for i < len(t) {
		for i < len(t) && t[i] == ' ' {
			i++
		}
		j := i
		for j < len(t) && t[j] != ' ' {
			_, sz := utf8.DecodeRuneInString(t[j:])
			j += sz
		}
		if j > i {
			out = append(out, wordAt{t[i:j], i})
		}
		i = j
	}
	return out
}

// ---- drawing ----------------------------------------------------------------

type DrawOpts struct {
	Gray       func(p Pos) uint8 // text colour per word (nil = black)
	PageLabels bool              // print page numbers in the gutter
	Gutter     int
	Fill       func(block int) uint8 // background behind a block (255 = none)
	Bar        func(block int) bool  // a bar in the gutter beside a block
}

func (col Column) Draw(c *image.RGBA, b *Book, o DrawOpts) {
	for _, lb := range col.Blocks {
		if o.Fill != nil {
			if g := o.Fill(lb.B); g < 255 {
				kit.FillRect(c, lb.R.Inset(-8), g)
			}
		}
		if o.Bar != nil && o.Bar(lb.B) {
			kit.FillRect(c, image.Rect(lb.R.Min.X-22, lb.R.Min.Y+4, lb.R.Min.X-14, lb.R.Max.Y-4), 0)
		}
		bl := b.Blocks[lb.B]
		if bl.K == "break" {
			kit.DrawCentered(c, T.UI, "*   *   *", lb.R.Min.X, lb.R.Dx(), lb.R.Min.Y+lb.Face.Asc, 90)
			continue
		}
		space := kit.Measure(lb.Face, " ")
		if bl.K == "li" && len(lb.Words) > 0 && lb.Words[0].Off == 0 {
			kit.DrawString(c, lb.Face, "•", lb.R.Min.X+12, lb.Words[0].B, 0)
		}
		for _, w := range lb.Words {
			g := uint8(0)
			if o.Gray != nil {
				g = o.Gray(Pos{lb.B, w.Off})
			}
			kit.DrawString(c, lb.Face, w.S, w.R.Min.X+space/2, w.B, g)
		}
		if o.PageLabels {
			for _, br := range lb.Breaks {
				drawPageBreak(c, br, lb.Face, col.R.Min.X, o.Gutter)
			}
		}
	}
}

// drawPageBreak marks where a printed page begins: a hairline caret before
// the word and the page number in the gutter — the bridge between the paper
// in your hand and the screen.
func drawPageBreak(c *image.RGBA, br LBreak, f kit.Face, colX, gutter int) {
	kit.FillRect(c, image.Rect(br.X-6, br.Y+6, br.X-3, br.Y+f.Line-6), 0)
	if gutter > 0 {
		s := br.Page
		w := kit.Measure(T.Tag, s)
		kit.DrawString(c, T.Tag, s, colX+gutter-24-w, br.Y+f.Asc, 0)
	}
}

// Hit returns the block and word under (x, y).
func (col Column) Hit(x, y int) (int, *LWord) {
	pt := image.Pt(x, y)
	for i := range col.Blocks {
		lb := &col.Blocks[i]
		if !pt.In(lb.R.Inset(-10)) {
			continue
		}
		for j := range lb.Words {
			if pt.In(lb.Words[j].R) {
				return lb.B, &lb.Words[j]
			}
		}
		return lb.B, nil
	}
	return -1, nil
}

// BlockRect returns where a block landed in the column.
func (col Column) BlockRect(block int) (image.Rectangle, bool) {
	for _, lb := range col.Blocks {
		if lb.B == block {
			return lb.R, true
		}
	}
	return image.Rectangle{}, false
}

// ---- small helpers for the companion's own text ------------------------------

// Wrap draws UI text wrapped to w and returns the y below it.
func Wrap(c *image.RGBA, f kit.Face, s string, x, y, w int, g uint8) int {
	for _, para := range strings.Split(s, "\n") {
		y = kit.WrapDraw(c, f, para, x, y, w, g)
	}
	return y
}

// Clip shortens s to fit w with an ellipsis.
func Clip(f kit.Face, s string, w int) string {
	if kit.Measure(f, s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && kit.Measure(f, string(r)+"…") > w {
		r = r[:len(r)-1]
	}
	return strings.TrimRight(string(r), " ,;:") + "…"
}
