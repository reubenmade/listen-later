package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log"
	"math"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Drawing and touching a reactive instant (reactive.go). It is an Article:
// the pages, the footer, ink in the margins, highlights, notes and the note
// back to the sender are the reader's own. What is different is that a block
// can be something other than words — a slider, a chart, a picture, a table, a
// choice — and that some words are live values.
//
// The rules this file keeps:
//
//   - Colour means something. The accent (rxAccent) is "you can touch this": a
//     value you can scrub, a slider's knob, a choice. The chart colours are
//     others (never the accent), so a coloured thing that is not accent can
//     only be looked at. Everything else is ink.
//   - The layout does not depend on the inputs. A value reserves the width of
//     its widest possible reading (rxDoc.slotText), so scrubbing never moves a
//     word, a line or a page break.
//   - Paragraph N of the plain-text body is spec block N. A widget has no
//     words here, but its body paragraph still counts its words, so a
//     highlight anywhere means the same on every client.
//   - Never a refresh per input event (golden rule): a gesture changes a
//     value; the page is drawn at most every rxPaintEvery, only the elements
//     whose pixels changed are sent to the panel (the diff of what each
//     element looked like when last painted), and one settling pass follows
//     when the gesture ends.

var (
	rxAccent     = color.RGBA{22, 76, 200, 255}   // touchable
	rxAccentTint = color.RGBA{218, 229, 250, 255} // a touchable thing at rest, or held
	rxSeries     = []color.RGBA{{222, 118, 22, 255}, {24, 138, 92, 255}, {184, 48, 128, 255}, {176, 134, 0, 255}}
	rxTones      = map[string]color.RGBA{"note": {236, 238, 244, 255}, "warn": {252, 226, 206, 255}, "decision": {255, 241, 186, 255}}
	rxToneBar    = map[string]color.RGBA{"note": {120, 128, 150, 255}, "warn": {214, 100, 30, 255}, "decision": {214, 168, 0, 255}}
)

const (
	rxPaintEvery = 110 * time.Millisecond // between two screen updates while a value is being dragged
	rxSettleWait = 350 * time.Millisecond // quiet before the settling pass
	rxPersistAt  = 1500 * time.Millisecond
	rxSendQuiet  = 4 * time.Second
	rxPad        = 24
)

// rxPlace is a block that is not (only) words, where it sits on a page.
type rxPlace struct {
	Block int
	R     image.Rectangle
}

// rxHit is something on the page the owner can touch.
type rxHit struct {
	R     image.Rectangle
	Kind  string // tok (a value in text), slider, opt
	Key   string
	Name  string // the variable
	Opt   string // opt: the option id
	Track [2]int // slider: x of the track's ends
}

type rxSigRect struct {
	R   image.Rectangle
	Sig string
}

// rxView is the state of the gesture and of what is on the panel.
type rxView struct {
	hits         []rxHit
	cur, painted map[string]rxSigRect
	hover        string

	scrub      *rxHit
	scrubX     int
	scrubStart float64
	drag       *rxHit
	downOpt    *rxHit
	down       image.Point

	lastPaint time.Time
	needPaint bool
	settle    image.Rectangle
}

func (v *rxView) holds() bool { return v.scrub != nil || v.drag != nil }

func (v *rxView) hitAt(pt image.Point, kind string) *rxHit {
	for i := len(v.hits) - 1; i >= 0; i-- {
		h := &v.hits[i]
		if h.Kind == kind && pt.In(h.R) {
			return h
		}
	}
	return nil
}

// ------------------------------------------------------------------ drawing kit

func rxText(c *image.RGBA, f Face, s string, x, y int, col color.RGBA) int {
	d := font.Drawer{Dst: c, Src: image.NewUniform(col), Face: f.F, Dot: fixed.P(x, y)}
	d.DrawString(s)
	return (d.Dot.X - fixed.I(x)).Ceil()
}

func rxGrey(g uint8) color.RGBA { return color.RGBA{g, g, g, 255} }

// rxBlend lays col over a pixel with coverage a (0..1).
func rxBlend(c *image.RGBA, x, y int, col color.RGBA, a float64) {
	if a <= 0 || !image.Pt(x, y).In(c.Bounds()) {
		return
	}
	if a > 1 {
		a = 1
	}
	i := c.PixOffset(x, y)
	c.Pix[i] = uint8(float64(c.Pix[i])*(1-a) + float64(col.R)*a + 0.5)
	c.Pix[i+1] = uint8(float64(c.Pix[i+1])*(1-a) + float64(col.G)*a + 0.5)
	c.Pix[i+2] = uint8(float64(c.Pix[i+2])*(1-a) + float64(col.B)*a + 0.5)
	c.Pix[i+3] = 255
}

// rxLine: an anti-aliased line of width w.
func rxLine(c *image.RGBA, x0, y0, x1, y1, w float64, col color.RGBA) {
	r := w/2 + 1
	minX, maxX := int(math.Floor(math.Min(x0, x1)-r)), int(math.Ceil(math.Max(x0, x1)+r))
	minY, maxY := int(math.Floor(math.Min(y0, y1)-r)), int(math.Ceil(math.Max(y0, y1)+r))
	dx, dy := x1-x0, y1-y0
	l2 := dx*dx + dy*dy
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			t := 0.0
			if l2 > 0 {
				t = math.Max(0, math.Min(1, ((px-x0)*dx+(py-y0)*dy)/l2))
			}
			d := math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
			rxBlend(c, x, y, col, w/2+0.5-d)
		}
	}
}

// rxDisc: an anti-aliased filled circle.
func rxDisc(c *image.RGBA, cx, cy int, r float64, col color.RGBA) {
	n := int(r) + 2
	for y := cy - n; y <= cy+n; y++ {
		for x := cx - n; x <= cx+n; x++ {
			d := math.Hypot(float64(x-cx)+0.5, float64(y-cy)+0.5)
			rxBlend(c, x, y, col, r+0.5-d)
		}
	}
}

func rxRing(c *image.RGBA, cx, cy int, r, w float64, col color.RGBA) {
	n := int(r+w) + 2
	for y := cy - n; y <= cy+n; y++ {
		for x := cx - n; x <= cx+n; x++ {
			d := math.Hypot(float64(x-cx)+0.5, float64(y-cy)+0.5)
			rxBlend(c, x, y, col, math.Min(w/2+0.5-math.Abs(d-r), 1))
		}
	}
}

// rxBox: a rounded rectangle, filled (fill.A > 0) and/or outlined.
func rxBox(c *image.RGBA, r image.Rectangle, rad int, fill color.RGBA, line color.RGBA, lw int) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			// distance outside the rounded shape (negative inside)
			cx := math.Max(float64(r.Min.X+rad)-float64(x)-0.5, math.Max(float64(x)+0.5-float64(r.Max.X-rad), 0))
			cy := math.Max(float64(r.Min.Y+rad)-float64(y)-0.5, math.Max(float64(y)+0.5-float64(r.Max.Y-rad), 0))
			d := math.Hypot(cx, cy) - float64(rad)
			if fill.A > 0 {
				rxBlend(c, x, y, fill, 0.5-d)
			}
			if lw > 0 {
				rxBlend(c, x, y, line, math.Min(float64(lw)/2+0.5-math.Abs(d+float64(lw)/2), 1))
			}
		}
	}
}

func rxDashV(c *image.RGBA, x, y0, y1, w, on, off int, col color.RGBA) {
	for y := y0; y < y1; y += on + off {
		FillRGB(c, image.Rect(x-w/2, y, x-w/2+w, min(y+on, y1)), col)
	}
}

func rxDashH(c *image.RGBA, x0, x1, y, w, on, off int, col color.RGBA) {
	for x := x0; x < x1; x += on + off {
		FillRGB(c, image.Rect(x, y, min(x+on, x1), y+w), col)
	}
}

// ------------------------------------------------------------------ layout

func (s *Article) rxMeasure() func(string) int {
	if RS.Bionic {
		return bodyMeasure
	}
	return func(w string) int { return Measure(rdBody, w) }
}

// rxWordWidths: the placeholder text of each word of a block (literal text
// with each value at its widest) and how wide the word really is drawn.
func (s *Article) rxPlaceholders(d *rxDoc, words [][]rxSeg, widths map[string]int) string {
	var out []string
	for _, segs := range words {
		ph, w := "", 0
		base := s.rxMeasure()
		for _, seg := range segs {
			if seg.Name == "" {
				ph += seg.Lit
				w += base(seg.Lit)
				continue
			}
			t := d.slotText(seg.Name, func(x string) int { return Measure(rdBodyBold, x) })
			ph += t
			w += Measure(rdBodyBold, t)
		}
		widths[ph] = max(widths[ph], w)
		out = append(out, ph)
	}
	return strings.Join(out, " ")
}

func (s *Article) rxHeight(a *App, d *rxDoc, b *rxBlock, w int) int {
	switch b.T {
	case "slider":
		return Small.Line + 8 + 34 + 34 + Small.Line + 8
	case "options":
		v := d.vars[b.Var]
		lead := b.Prompt
		if lead == "" {
			lead = v.Label
		}
		h := len(wrapLines(rdBodyBold, lead, w))*rdBody.Line + 12
		for _, o := range v.Options {
			h += rxOptionH(o) + 12
		}
		return h
	case "chart":
		h := 0
		if b.Title != "" {
			h += Small.Line + 16
		}
		if b.Kind == "curve" {
			return h + 330 + Small.Line + 8 + Small.Line + 18
		}
		h += len(b.Items) * 62
		if b.Target != "" {
			h += 44
		} else {
			h += 10
		}
		return h
	case "image":
		return s.rxImageSize(d, b, w).Dy() + 12 + len(wrapLines(Small, b.Caption, w))*Small.Line
	case "table":
		h := 8
		if b.Title != "" {
			h += Small.Line + 14
		}
		return h + Small.Line + 20 + len(b.Rows)*(rdBody.Line+18)
	}
	return rdBody.Line
}

func rxOptionH(o rxOption) int {
	h := rdBody.Line + 30
	if o.Detail != "" {
		h += Small.Line + 8
	}
	return h
}

// rxImageSize: the picture's size on the page (width up to the column, never
// taller than most of a page); a placeholder's when it has not arrived.
func (s *Article) rxImageSize(d *rxDoc, b *rxBlock, w int) image.Rectangle {
	maxH := (s.bottom - s.top) * 3 / 4
	iw, ih := imageSize(d.Images[b.Image])
	if iw == 0 {
		return image.Rect(0, 0, w, 220)
	}
	fw := min(w, iw)
	fh := ih * fw / iw
	if fh > maxH {
		fh = maxH
		fw = iw * fh / ih
	}
	return image.Rect(0, 0, fw, fh)
}

// paginateRx flows a reactive instant's blocks into pages, as paginate does a
// document's paragraphs: words get their global index and paragraph number
// (so ink, highlights and notes anchor as in any document), and a block of
// another kind takes a rectangle.
func (s *Article) paginateRx(a *App) {
	d := s.def.Reactive
	d.slot = nil
	s.pages = nil
	cur := page{}
	y := s.top
	s.titleLines = nil
	if !s.opensWithTitle() {
		s.titleLines = wrapLines(rdHeads[1], s.def.Title, s.textW)
		y += len(s.titleLines)*rdHeads[1].Line + Small.Line + rdBody.Line
		s.sentNote = nil
		if s.def.AddedNote != "" {
			s.sentNote = wrapLines(Small, authorName(s.def.AddedBy)+": "+s.def.AddedNote, s.textW)
			if len(s.sentNote) > 4 {
				s.sentNote = s.sentNote[:4]
			}
			y += len(s.sentNote)*Small.Line + 8
		}
	}
	gw := 0
	empty := func() bool { return len(cur.words)+len(cur.figs)+len(cur.rx) == 0 }
	newPage := func() {
		s.pages = append(s.pages, cur)
		cur = page{}
		y = s.top
	}
	for pi, b := range d.Spec.Blocks {
		para := ""
		if pi < len(s.def.Paras) {
			para = s.def.Paras[pi]
		}
		sl, sr := s.shift(pi)
		x, w := s.m+sl*tabW, s.textW-(sl+sr)*tabW
		switch b.T {
		case "heading":
			level := clamp(b.Level, 1, 3)
			face := rdHeads[level]
			if !empty() {
				y += rdBody.Line / 3
			}
			if y+face.Line*2+rdBody.Line*2 > s.bottom && !empty() {
				newPage()
			}
			words, endY := LayoutWords(face, para, x, y, w)
			if endY > s.bottom && !empty() {
				newPage()
				words, endY = LayoutWords(face, para, x, y, w)
			}
			for _, wd := range words {
				cur.words = append(cur.words, pageWord{Word: wd, Idx: gw, Para: pi, Style: 1, HL: uint8(level)})
				gw++
			}
			y = endY + face.Line/2
		case "prose", "callout":
			inset := 0
			if b.T == "callout" {
				inset = rxPad
			}
			widths := map[string]int{}
			text := s.rxPlaceholders(d, b.words, widths)
			measure := func(wd string) int {
				if v, ok := widths[wd]; ok {
					return v
				}
				return s.rxMeasure()(wd)
			}
			layout := func(y int) ([]Word, int) {
				return LayoutWordsBy(rdBody, text, x+inset, y+inset, w-2*inset, measure)
			}
			words, endY := layout(y)
			if endY+inset > s.bottom && !empty() {
				newPage()
				words, endY = layout(y)
			}
			if b.T == "callout" {
				cur.rx = append(cur.rx, rxPlace{Block: pi, R: image.Rect(x, y, x+w, endY+inset)})
			}
			for i, wd := range words {
				pw := pageWord{Word: wd, Idx: gw, Para: pi}
				if i < len(b.words) && rxHasName(b.words[i]) {
					pw.Rx = b.words[i]
				}
				cur.words = append(cur.words, pw)
				gw++
			}
			if n := len(strings.Fields(para)); n != len(words) {
				log.Printf("reactive: block %d has %d words here but %d in the plain text: highlights after it will be off", pi, len(words), n)
				gw += n - len(words)
			}
			y = endY + inset + rdBody.Line/2
		default:
			h := s.rxHeight(a, d, b, w)
			if y+h > s.bottom && !empty() {
				newPage()
			}
			cur.rx = append(cur.rx, rxPlace{Block: pi, R: image.Rect(x, y, x+w, y+h)})
			y += h + rdBody.Line/2
			gw += len(strings.Fields(para)) // the plain text's words: the numbering must agree
		}
	}
	if len(cur.words)+len(cur.rx) > 0 {
		s.pages = append(s.pages, cur)
	}
	if len(s.pages) == 0 {
		s.pages = []page{{}}
	}
	s.nWords = gw
}

// ------------------------------------------------------------------ drawing

// rxBegin starts a drawing of the page: what is touchable and what each
// element looks like are collected as it is drawn.
func (s *Article) rxBegin() {
	s.rxv.hits = s.rxv.hits[:0]
	s.rxv.cur = map[string]rxSigRect{}
}

func (s *Article) rxNote(key string, r image.Rectangle, sig string) {
	s.rxv.cur[key] = rxSigRect{r, sig}
}

// rxDrawPlaces draws a page's callout boxes and widgets (before its words).
func (s *Article) rxDrawPlaces(a *App, p page) {
	d := s.def.Reactive
	c := a.D.Canvas()
	for _, pl := range p.rx {
		b := d.Spec.Blocks[pl.Block]
		switch b.T {
		case "callout":
			rxBox(c, pl.R, 10, rxTones[b.Tone], color.RGBA{}, 0)
			FillRGB(c, image.Rect(pl.R.Min.X, pl.R.Min.Y+6, pl.R.Min.X+7, pl.R.Max.Y-6), rxToneBar[b.Tone])
		case "slider":
			s.rxSlider(a, d, b, pl)
		case "options":
			s.rxOptions(a, d, b, pl)
		case "chart":
			if b.Kind == "curve" {
				s.rxCurve(a, d, b, pl)
			} else {
				s.rxBars(a, d, b, pl)
			}
		case "image":
			s.rxImage(a, d, b, pl)
		case "table":
			s.rxTable(a, d, b, pl)
		}
	}
}

func (s *Article) rxSlider(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	v := d.vars[b.Var]
	r := pl.R
	x0, x1 := r.Min.X+rxPad, r.Max.X-rxPad
	DrawStringTop(c, Small, v.Label, r.Min.X, r.Min.Y, 70)
	val := d.text(b.Var)
	vw := Measure(rdBodyBold, val)
	rxText(c, rdBodyBold, val, r.Max.X-vw, r.Min.Y+rdBodyBold.Asc-6, rxAccent)
	ty := r.Min.Y + Small.Line + 8 + 34
	frac := (d.num(b.Var) - v.Min) / (v.Max - v.Min)
	kx := x0 + int(frac*float64(x1-x0)+0.5)
	rxLine(c, float64(x0), float64(ty), float64(x1), float64(ty), 6, rxGrey(200))
	rxLine(c, float64(x0), float64(ty), float64(kx), float64(ty), 6, rxAccent)
	held := s.rxv.drag != nil && s.rxv.drag.Name == b.Var
	if held {
		rxDisc(c, kx, ty, 34, rxAccentTint)
	}
	rxDisc(c, kx, ty, 22, rxAccent)
	rxDisc(c, kx, ty, 9, color.RGBA{255, 255, 255, 255})
	lo, hi := v.rxFmt.text(v.Min), v.rxFmt.text(v.Max)
	DrawStringTop(c, Small, lo, x0-8, ty+34, 120)
	DrawStringTop(c, Small, hi, x1+8-Measure(Small, hi), ty+34, 120)
	zone := image.Rect(r.Min.X-10, r.Min.Y, r.Max.X+10, r.Max.Y+10)
	s.rxv.hits = append(s.rxv.hits, rxHit{R: zone, Kind: "slider", Key: fmt.Sprintf("b%d", pl.Block), Name: b.Var, Track: [2]int{x0, x1}})
	s.rxNote(fmt.Sprintf("b%d", pl.Block), r.Inset(-14), fmt.Sprintf("%s|%v", val, held))
}

func (s *Article) rxOptions(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	v := d.vars[b.Var]
	r := pl.R
	lead := b.Prompt
	if lead == "" {
		lead = v.Label
	}
	y := r.Min.Y
	for _, ln := range wrapLines(rdBodyBold, lead, r.Dx()) {
		DrawStringTop(c, rdBodyBold, ln, r.Min.X, y, 0)
		y += rdBody.Line
	}
	y += 12
	sel, _ := d.State[b.Var].(string)
	for _, o := range v.Options {
		row := image.Rect(r.Min.X, y, r.Max.X, y+rxOptionH(o))
		on := o.ID == sel
		if on {
			rxBox(c, row, 12, rxAccentTint, rxAccent, 4)
		} else {
			rxBox(c, row, 12, color.RGBA{}, rxGrey(170), 2)
		}
		cx, cy := row.Min.X+36, row.Min.Y+rdBody.Line/2+15
		rxRing(c, cx, cy, 15, 4, rxAccent)
		if on {
			rxDisc(c, cx, cy, 8, rxAccent)
		}
		DrawStringTop(c, rdBody, o.Label, row.Min.X+72, row.Min.Y+15, 0)
		if o.Detail != "" {
			DrawStringTop(c, Small, fitText(Small, o.Detail, row.Dx()-100), row.Min.X+72, row.Min.Y+15+rdBody.Line+2, 90)
		}
		s.rxv.hits = append(s.rxv.hits, rxHit{R: row, Kind: "opt", Key: fmt.Sprintf("o%d.%s", pl.Block, o.ID), Name: b.Var, Opt: o.ID})
		y += rxOptionH(o) + 12
	}
	s.rxNote(fmt.Sprintf("b%d", pl.Block), r.Inset(-14), sel)
}

// rxSeriesOf: the colour of series i.
func rxSeriesOf(i int) color.RGBA { return rxSeries[clamp(i, 0, len(rxSeries)-1)] }

func (s *Article) rxBars(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	r := pl.R
	y := r.Min.Y
	if b.Title != "" {
		DrawStringTop(c, Small, b.Title, r.Min.X, y, 70)
		y += Small.Line + 16
	}
	vals := make([]float64, len(b.Items))
	lo, hi := 0.0, 0.0
	labelW := 0
	for i, it := range b.Items {
		vals[i] = rxEval(it.tree, d.Env)
		if !math.IsNaN(vals[i]) {
			lo, hi = math.Min(lo, vals[i]), math.Max(hi, vals[i])
		}
		labelW = max(labelW, Measure(Small, it.Label))
	}
	tgt := math.NaN()
	if b.targetTree != nil {
		if tgt = rxEval(b.targetTree, d.Env); !math.IsNaN(tgt) {
			lo, hi = math.Min(lo, tgt), math.Max(hi, tgt)
		}
	}
	if hi == lo {
		hi = lo + 1
	}
	labelW = min(labelW+20, r.Dx()*2/5)
	valW := Measure(Small, b.text(hi)) + 24
	ax0, ax1 := r.Min.X+labelW, r.Max.X-valW
	at := func(v float64) int { return ax0 + int((v-lo)/(hi-lo)*float64(ax1-ax0)+0.5) }
	zero := at(0)
	sig := ""
	for i, it := range b.Items {
		ry := y + i*62
		DrawStringTop(c, Small, fitText(Small, it.Label, labelW-12), r.Min.X, ry+14, 40)
		txt := b.text(vals[i])
		sig += txt + "|"
		if math.IsNaN(vals[i]) {
			DrawStringTop(c, Small, "—", zero+10, ry+14, 90)
			continue
		}
		x0, x1 := zero, at(vals[i])
		if x1 < x0 {
			x0, x1 = x1, x0
		}
		FillRGB(c, image.Rect(x0, ry+6, max(x1, x0+3), ry+6+40), rxSeriesOf(it.Series))
		if vals[i] >= 0 {
			DrawStringTop(c, Small, txt, x1+12, ry+14, 0)
		} else {
			DrawStringTop(c, Small, txt, x0-12-Measure(Small, txt), ry+14, 0)
		}
	}
	VLine(c, zero, y, y+len(b.Items)*62-8, 2, 150)
	if !math.IsNaN(tgt) {
		tx := at(tgt)
		rxDashV(c, tx, y-2, y+len(b.Items)*62-4, 4, 12, 8, color.RGBA{60, 60, 60, 255})
		lbl := b.TargetLabel
		if lbl == "" {
			lbl = b.text(tgt)
		}
		lw := Measure(Small, lbl)
		DrawStringTop(c, Small, lbl, min(max(tx-lw/2, r.Min.X), r.Max.X-lw), y+len(b.Items)*62, 60)
		sig += lbl + b.text(tgt)
	}
	s.rxNote(fmt.Sprintf("b%d", pl.Block), r.Inset(-14), sig)
}

// text writes a chart's number the way the block says (prefix, decimals…).
func (b *rxBlock) text(v float64) string { return b.rxFmt.text(v) }

func (s *Article) rxCurve(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	r := pl.R
	y := r.Min.Y
	if b.Title != "" {
		DrawStringTop(c, Small, b.Title, r.Min.X, y, 70)
		y += Small.Line + 16
	}
	const n = 64
	type pt struct{ v float64 }
	ys := make([][n + 1]float64, len(b.Lines))
	lo, hi := math.Inf(1), math.Inf(-1)
	env := map[string]float64{}
	for k, v := range d.Env {
		env[k] = v
	}
	for li, ln := range b.Lines {
		for i := 0; i <= n; i++ {
			env["x"] = b.XMin + (b.XMax-b.XMin)*float64(i)/n
			v := rxEval(ln.tree, env)
			ys[li][i] = v
			if !math.IsNaN(v) {
				lo, hi = math.Min(lo, v), math.Max(hi, v)
			}
		}
	}
	if math.IsInf(lo, 0) {
		lo, hi = 0, 1
	}
	if lo > 0 && lo < hi/3 {
		lo = 0 // a curve that starts near zero is drawn from zero
	}
	if hi <= lo {
		hi = lo + 1
	}
	pad := (hi - lo) * 0.06
	hi += pad
	yw := Measure(Small, b.text(hi)) + 16
	px0, px1 := r.Min.X+yw, r.Max.X-16
	py0, py1 := y+8, y+330-8
	X := func(x float64) float64 { return float64(px0) + (x-b.XMin)/(b.XMax-b.XMin)*float64(px1-px0) }
	Y := func(v float64) float64 { return float64(py1) - (v-lo)/(hi-lo)*float64(py1-py0) }
	for g := 0; g <= 3; g++ { // faint grid
		gy := py0 + (py1-py0)*g/3
		rxDashH(c, px0, px1, gy, 1, 8, 8, rxGrey(215))
	}
	VLine(c, px0, py0, py1, 2, 120)
	HLine(c, px0, px1, py1, 2, 120)
	DrawStringTop(c, Small, b.text(hi), r.Min.X, py0-4, 110)
	DrawStringTop(c, Small, b.text(lo), r.Min.X, py1-Small.Line+6, 110)
	xl0, xl1 := fmt.Sprintf("%g", b.XMin), fmt.Sprintf("%g", b.XMax)
	DrawStringTop(c, Small, xl0, px0, y+330, 110)
	DrawStringTop(c, Small, xl1, px1-Measure(Small, xl1), y+330, 110)
	if b.XLabel != "" {
		DrawStringTop(c, Small, b.XLabel, (px0+px1)/2-Measure(Small, b.XLabel)/2, y+330, 110)
	}
	sig := ""
	for li := range b.Lines {
		col := rxSeriesOf(li)
		for i := 0; i < n; i++ {
			a0, a1 := ys[li][i], ys[li][i+1]
			if math.IsNaN(a0) || math.IsNaN(a1) {
				continue
			}
			rxLine(c, X(b.XMin+(b.XMax-b.XMin)*float64(i)/n), Y(a0), X(b.XMin+(b.XMax-b.XMin)*float64(i+1)/n), Y(a1), 5, col)
		}
		sig += fmt.Sprintf("%.2f,%.2f,%.2f|", ys[li][0], ys[li][n/2], ys[li][n])
	}
	if b.markTree != nil {
		if m := rxEval(b.markTree, d.Env); !math.IsNaN(m) && m >= b.XMin && m <= b.XMax {
			mx := int(X(m) + 0.5)
			rxDashV(c, mx, py0, py1, 4, 12, 8, rxAccent)
			e := map[string]float64{}
			for k, v := range d.Env {
				e[k] = v
			}
			e["x"] = m
			for li, ln := range b.Lines {
				if v := rxEval(ln.tree, e); !math.IsNaN(v) {
					rxDisc(c, mx, int(Y(v)+0.5), 11, color.RGBA{255, 255, 255, 255})
					rxDisc(c, mx, int(Y(v)+0.5), 8, rxSeriesOf(li))
				}
			}
			sig += fmt.Sprintf("m%.3f", m)
		}
	}
	lx := r.Min.X
	for li, ln := range b.Lines { // the key
		rxLine(c, float64(lx), float64(y+330+Small.Line+8+Small.Line/2+10), float64(lx+36), float64(y+330+Small.Line+8+Small.Line/2+10), 6, rxSeriesOf(li))
		DrawStringTop(c, Small, ln.Label, lx+46, y+330+Small.Line+8+8, 40)
		lx += 46 + Measure(Small, ln.Label) + 36
	}
	s.rxNote(fmt.Sprintf("b%d", pl.Block), r.Inset(-14), sig)
}

func (s *Article) rxImage(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	r := pl.R
	sz := s.rxImageSize(d, b, r.Dx())
	box := image.Rect(r.Min.X+(r.Dx()-sz.Dx())/2, r.Min.Y, r.Min.X+(r.Dx()+sz.Dx())/2, r.Min.Y+sz.Dy())
	if path := d.Images[b.Image]; path != "" {
		if img := s.figure(figPlace{R: box, Path: path}); img != nil {
			draw.Draw(c, box, img, image.Point{}, draw.Src)
		}
	} else {
		StrokeRect(c, box, 2, 190)
		msg := "picture on its way"
		DrawStringTop(c, Small, msg, box.Min.X+(box.Dx()-Measure(Small, msg))/2, box.Min.Y+box.Dy()/2-Small.Line/2, 120)
	}
	y := box.Max.Y + 12
	for _, ln := range wrapLines(Small, b.Caption, r.Dx()) {
		DrawStringTop(c, Small, ln, r.Min.X, y, 90)
		y += Small.Line
	}
	s.rxNote(fmt.Sprintf("b%d", pl.Block), r, "img")
}

// rxSegsWidth is how wide a run of text and values is, drawn.
func (s *Article) rxSegsWidth(d *rxDoc, segs []rxSeg) int {
	w := 0
	for _, sg := range segs {
		if sg.Name == "" {
			w += Measure(rdBody, sg.Lit)
		} else {
			w += Measure(rdBodyBold, d.text(sg.Name))
		}
	}
	return w
}

// rxDrawSegs draws a run of text and values from x with its baseline at base,
// returns where it ended. A number input is drawn as the touchable thing it is
// (accent, underlined, a hit); a computed value is bold ink. key names the
// run for the repaint diff.
func (s *Article) rxDrawSegs(a *App, d *rxDoc, segs []rxSeg, x, base int, lineTop, lineBot int, key string) int {
	c := a.D.Canvas()
	for i, sg := range segs {
		if sg.Name == "" {
			x += rxText(c, rdBody, sg.Lit, x, base, rxGrey(0))
			continue
		}
		txt := d.text(sg.Name)
		sw := Measure(rdBodyBold, txt)
		tx := x
		k := fmt.Sprintf("%s.%d", key, i)
		if d.isScrub(sg.Name) {
			hot := s.rxv.hover == k || (s.rxv.scrub != nil && s.rxv.scrub.Key == k)
			rect := image.Rect(x-5, lineTop+3, x+sw+5, lineBot-3)
			if hot {
				rxBox(c, rect, 8, rxAccentTint, color.RGBA{}, 0)
			}
			rxText(c, rdBodyBold, txt, tx, base, rxAccent)
			th := 3
			if hot {
				th = 5
			}
			rxDashH(c, x, x+sw, base+9, th, 9, 5, rxAccent)
			s.rxv.hits = append(s.rxv.hits, rxHit{R: image.Rect(x-14, lineTop, x+sw+14, lineBot), Kind: "tok", Key: k, Name: sg.Name})
			s.rxNote(k, rect.Inset(-4), fmt.Sprintf("%s|%v", txt, hot))
		} else {
			rxText(c, rdBodyBold, txt, tx, base, rxGrey(0))
			s.rxNote(k, image.Rect(x-4, lineTop, x+sw+4, lineBot), txt)
		}
		x += sw
	}
	return x
}

// rxDrawWord draws a body word that carries values (rendered where the reader
// draws its words).
func (s *Article) rxDrawWord(a *App, d *rxDoc, w *pageWord) {
	space := Measure(rdBody, " ")
	s.rxDrawSegs(a, d, w.Rx, w.R.Min.X+space/2, w.B, w.R.Min.Y, w.R.Max.Y, fmt.Sprintf("t%d", w.Idx))
}

func (s *Article) rxTable(a *App, d *rxDoc, b *rxBlock, pl rxPlace) {
	c := a.D.Canvas()
	r := pl.R
	y := r.Min.Y + 8
	if b.Title != "" {
		DrawStringTop(c, Small, b.Title, r.Min.X, y, 70)
		y += Small.Line + 14
	}
	// the first column is the widest; the rest share what is left
	n := len(b.Columns)
	cw := make([]int, n)
	first := r.Dx() * 2 / (n + 1)
	if n == 1 {
		first = r.Dx()
	}
	for i := range cw {
		cw[i] = (r.Dx() - first) / max(n-1, 1)
	}
	cw[0] = first
	colX := func(i int) int {
		x := r.Min.X
		for j := 0; j < i; j++ {
			x += cw[j]
		}
		return x
	}
	for i, col := range b.Columns {
		x := colX(i)
		if col.Align == "right" {
			x += cw[i] - Measure(Small, col.Label) - 8
		} else {
			x += 8
		}
		DrawStringTop(c, Small, col.Label, x, y, 100)
	}
	y += Small.Line + 6
	HLine(c, r.Min.X, r.Max.X, y, 2, 60)
	y += 12
	sig := ""
	for ri, row := range b.cells {
		top, bot := y, y+rdBody.Line+18
		for ci, segs := range row {
			tw := s.rxSegsWidth(d, segs)
			x := colX(ci) + 8
			if b.Columns[ci].Align == "right" {
				x = colX(ci) + cw[ci] - tw - 8
			}
			s.rxDrawSegs(a, d, segs, x, top+8+rdBody.Asc, top, bot, fmt.Sprintf("c%d.%d.%d", pl.Block, ri, ci))
			for _, sg := range segs {
				if sg.Name != "" {
					sig += d.text(sg.Name) + "|"
				}
			}
		}
		y = bot
		HLine(c, r.Min.X, r.Max.X, y-4, 1, 215)
	}
	s.rxNote(fmt.Sprintf("b%d", pl.Block), image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Max.Y), "tbl"+sig[:0])
}

// pageHasRx says how hard a reactive page is on the panel: 2 pictures and
// charts (colour), 1 values and widgets, 0 text.
func (s *Article) rxPageWeight(pg int) int {
	d := s.def.Reactive
	w := 0
	for _, pl := range s.pages[pg].rx {
		switch d.Spec.Blocks[pl.Block].T {
		case "image", "chart":
			return 2
		default:
			w = 1
		}
	}
	for _, wd := range s.pages[pg].words {
		if wd.Rx != nil {
			w = 1
		}
	}
	return w
}

// ------------------------------------------------------------------ touching

// rxPxPerStep: how far the pen travels for one step of a value, so the whole
// range takes about 560 px, and no step is under 5 px or over 48.
func rxPxPerStep(v *rxVar) float64 {
	steps := (v.Max - v.Min) / v.Step
	return math.Min(math.Max(560/steps, 5), 48)
}

// rxTouch handles what is special about a reactive page; true = consumed.
func (s *Article) rxTouch(a *App, t Touch) bool {
	d := s.def.Reactive
	v := &s.rxv
	pt := image.Pt(t.X, t.Y)

	// a value being scrubbed: pen hovering (or touching) with the side button held
	if v.scrub != nil {
		if t.Button && t.Kind != TouchUp {
			pv := d.vars[v.scrub.Name]
			steps := math.Round(float64(t.X-v.scrubX) / rxPxPerStep(pv))
			if d.setNum(v.scrub.Name, v.scrubStart+steps*pv.Step) {
				v.needPaint = true
			}
			s.rxPaint(a, false, RefreshFast)
			return true
		}
		s.rxEnd(a)
		return true
	}
	if t.Button && t.Kind != TouchUp && !t.Eraser {
		if h := v.hitAt(pt, "tok"); h != nil && d.isScrub(h.Name) {
			hh := *h
			v.scrub, v.scrubX, v.scrubStart = &hh, t.X, d.num(h.Name)
			v.hover = h.Key
			s.rxPaint(a, true, RefreshFast)
			return true
		}
	}

	// a slider being dragged
	if v.drag != nil {
		switch t.Kind {
		case TouchMove, TouchDown:
			s.rxSlide(a, t.X)
		case TouchUp:
			s.rxEnd(a)
		}
		return true
	}
	// hover: the value under the pen shows it can be scrubbed
	if t.Kind == TouchHover && !t.Button {
		k := ""
		if h := v.hitAt(pt, "tok"); h != nil && d.isScrub(h.Name) {
			k = h.Key
		}
		if k != v.hover {
			v.hover = k
			s.rxPaint(a, false, RefreshFast)
		}
		return false
	}
	if t.Button || t.Eraser {
		return false
	}
	switch t.Kind {
	case TouchDown:
		v.downOpt = nil
		if h := v.hitAt(pt, "slider"); h != nil {
			// a finger takes the slider anywhere on it; the pen only by the knob (anywhere else it writes)
			kx := h.Track[0] + int((d.num(h.Name)-d.vars[h.Name].Min)/(d.vars[h.Name].Max-d.vars[h.Name].Min)*float64(h.Track[1]-h.Track[0]))
			if !t.Pen || (abs(t.X-kx) < 46 && abs(t.Y-(h.R.Min.Y+Small.Line+8+34)) < 46) {
				hh := *h
				v.drag = &hh
				s.rxSlide(a, t.X)
				return true
			}
		}
		if h := v.hitAt(pt, "opt"); h != nil {
			hh := *h
			v.downOpt, v.down = &hh, pt
		}
	case TouchUp:
		if o := v.downOpt; o != nil {
			v.downOpt = nil
			if abs(pt.X-v.down.X)+abs(pt.Y-v.down.Y) < 30 && pt.In(o.R) {
				s.inkCur = nil // a tap with the pen is not ink
				if d.setChoice(o.Name, o.Opt) {
					s.rxPaint(a, true, RefreshGC16Part)
					rxPersist(a.Store.dir, d)
					log.Printf("reactive: %s: %s -> %s", d.ID, o.Name, o.Opt)
				}
				return true
			}
		}
	}
	return false
}

// rxSlide sets a slider from the pen or finger's x.
func (s *Article) rxSlide(a *App, x int) {
	d, v := s.def.Reactive, &s.rxv
	pv := d.vars[v.drag.Name]
	f := float64(x-v.drag.Track[0]) / float64(v.drag.Track[1]-v.drag.Track[0])
	if d.setNum(v.drag.Name, pv.Min+math.Min(math.Max(f, 0), 1)*(pv.Max-pv.Min)) {
		v.needPaint = true
	}
	s.rxPaint(a, false, RefreshFast)
}

// rxPaint draws the page again into the canvas and sends the panel only what
// changed since it was last painted (the elements whose look differs). Not
// more often than rxPaintEvery unless forced; a change held back is painted by
// rxTick, so the last value is never lost.
func (s *Article) rxPaint(a *App, force bool, mode RefreshMode) {
	v := &s.rxv
	if !force && time.Since(v.lastPaint) < rxPaintEvery {
		v.needPaint = true
		return
	}
	old := v.painted
	c := a.D.Canvas()
	FillRect(c, a.D.Bounds(), 255)
	s.Render(a)
	s.drawFoot(a)
	var dirty image.Rectangle
	for k, n := range v.cur {
		if o, ok := old[k]; !ok || o.Sig != n.Sig {
			dirty = dirty.Union(n.R)
			if ok {
				dirty = dirty.Union(o.R)
			}
		}
	}
	for k, o := range old {
		if _, ok := v.cur[k]; !ok {
			dirty = dirty.Union(o.R)
		}
	}
	v.painted = v.cur
	v.lastPaint, v.needPaint = time.Now(), false
	if dirty.Empty() {
		return
	}
	dirty = dirty.Inset(-6).Intersect(a.D.Bounds())
	a.D.Refresh(dirty, mode)
	v.settle = v.settle.Union(dirty)
}

// rxEnd finishes a gesture: the inputs go to the card at once (queued for the
// server a few seconds later, or when leaving), the last value is painted, and
// the settling pass comes in rxTick once the pen is quiet.
func (s *Article) rxEnd(a *App) {
	d, v := s.def.Reactive, &s.rxv
	v.scrub, v.drag = nil, nil
	s.rxPaint(a, true, RefreshFast)
	rxPersist(a.Store.dir, d)
	log.Printf("reactive: %s: inputs now %v", d.ID, d.State)
}

// rxTick: what waits for time to pass — a held-back repaint, the settling
// pass, saving to the card, and queueing for the server.
func (s *Article) rxTick(a *App) {
	d, v := s.def.Reactive, &s.rxv
	if v.needPaint && time.Since(v.lastPaint) >= rxPaintEvery {
		s.rxPaint(a, true, RefreshFast)
	}
	if !v.holds() && !v.settle.Empty() && time.Since(v.lastPaint) >= rxSettleWait {
		a.D.Refresh(v.settle.Intersect(a.D.Bounds()), RefreshGC16Part)
		v.settle = image.Rectangle{}
	}
	if !d.persisted && !v.holds() && time.Since(d.changed) >= rxPersistAt {
		rxPersist(a.Store.dir, d)
	}
	if d.pending && !v.holds() && time.Since(d.changed) >= rxSendQuiet {
		rxSend(a.Store, d)
	}
}
