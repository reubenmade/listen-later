package main

import (
	"fmt"
	"image"
	"strings"

	"github.com/reubenmade/kobo-pkm/kit"

	"unclench/doc"
)

// Page geometry for the Libra Colour panel (1264×1680 portrait). The text
// column and wide-figure width are mirrored in prep/main.go, where images
// are pre-scaled to them.
const (
	ScreenW = 1264
	ScreenH = 1680

	marginL = 64
	textW   = 900
	wideW   = 1136
	gutterX = marginL + textW + 20 // margin-ink gutter starts here
	topY    = 136                  // content top (below the running head)
	bottomY = ScreenH - 104        // content bottom (above the folio)

	boxInset = 40 // callout blocks are inset this much, with a bar beside them
)

// Faces beyond the kit defaults, built once in initFaces.
var (
	faceTitle   kit.Face // essay title page
	faceH2      kit.Face // Parts
	faceH3      kit.Face
	faceSmallIt kit.Face
	faceSmallB  kit.Face
	faceSup     kit.Face // sidenote superscripts
	faceBox     kit.Face // labels inside figure boxes
	faceBoxB    kit.Face
)

func initFaces() {
	kit.InitFonts()
	faceTitle = kit.NewFace(80, true)
	faceH2 = kit.NewFace(54, true)
	faceH3 = kit.NewFace(44, true)
	faceSmallIt = kit.NewStyledFace(28, false, true)
	faceSmallB = kit.NewStyledFace(28, true, false)
	faceSup = kit.NewFace(24, false)
	faceBox = kit.NewFace(26, false)
	faceBoxB = kit.NewFace(26, true)
}

// Frag is one styled fragment of a laid-out word ("word" = whitespace-
// delimited token; a token can change style mid-way, e.g. “<em>the”).
type Frag struct {
	S    string
	F    kit.Face
	Sup  bool   // sidenote superscript
	Note string // sidenote id (Sup frags)
	Link bool
	G    uint8 // ink grey
	W    int   // measured advance
}

// LWord is a positioned token carrying its index in the flow (so highlight
// ranges survive re-pagination) — the unit of selection.
type LWord struct {
	Frags []Frag
	R     image.Rectangle // hit box, full line height, absolute coords
	B     int             // baseline
	Idx   int             // -1 for non-selectable (markers)
	brk   bool            // forced line break after this word
}

// Hit is a tappable region on a page.
type Hit struct {
	R    image.Rectangle
	Kind string // "flow" (descend), "widget", "note"
	ID   string
}

type deco struct {
	R image.Rectangle
	G uint8
	// kind: "fill" | "frame"
	Kind string
	W    int
}

type imgRef struct {
	Src string
	R   image.Rectangle
}

// piece is an atomic vertical unit produced from a block: a text line, an
// image, a card, a widget area. Pagination stacks pieces; nothing inside a
// piece is ever split.
type piece struct {
	h          int
	after      int  // spacing below (dropped at a page bottom)
	keepNext   bool // never end a page after this piece (headings)
	pageBefore bool
	box        bool
	words      []LWord
	imgs       []imgRef
	decos      []deco
	hits       []Hit
	widget     string
	head       string // running-head text this piece starts (headings)
}

func (p *piece) translate(dy int) {
	for i := range p.words {
		p.words[i].R = p.words[i].R.Add(image.Pt(0, dy))
		p.words[i].B += dy
	}
	for i := range p.imgs {
		p.imgs[i].R = p.imgs[i].R.Add(image.Pt(0, dy))
	}
	for i := range p.decos {
		p.decos[i].R = p.decos[i].R.Add(image.Pt(0, dy))
	}
	for i := range p.hits {
		p.hits[i].R = p.hits[i].R.Add(image.Pt(0, dy))
	}
}

// Page is one screenful of placed pieces.
type Page struct {
	Words  []LWord
	Imgs   []imgRef
	Decos  []deco
	Hits   []Hit
	Widget *Hit // the widget on this page, if any (its area)
	Head   string
}

// Flow is a laid-out reading surface: the main essay or one of its
// sub-levels (detours, practice cards, carousel levels).
type Flow struct {
	ID    string
	Title string
	Pages []Page
	words []string // token text by Idx, for highlight export
}

func (f *Flow) Text(lo, hi int) string {
	lo = max(lo, 0)
	hi = min(hi, len(f.words)-1)
	if lo > hi {
		return ""
	}
	return strings.Join(f.words[lo:hi+1], " ")
}

// ------------------------------------------------------------- text layout

// style picks the body face for a run.
func style(r doc.Run, base kit.Face, b, i bool) kit.Face {
	b = b || r.B
	i = i || r.I
	switch {
	case base.F == kit.Body.F:
		switch {
		case b && i:
			return kit.BoldIt
		case b:
			return kit.Bold
		case i:
			return kit.BodyIt
		}
		return kit.Body
	case base.F == kit.Small.F:
		switch {
		case b:
			return faceSmallB
		case i:
			return faceSmallIt
		}
		return kit.Small
	}
	return base // headings keep their face
}

type lb struct {
	d     *doc.Doc
	flow  *Flow
	nextI int
}

// tokens splits runs into styled words. Sidenote refs attach to the
// preceding token as a superscript fragment.
func (l *lb) tokens(runs []doc.Run, base kit.Face, g uint8, forceB, forceI bool) []LWord {
	var out []LWord
	var cur *LWord
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, r := range runs {
		if r.Note != "" {
			f := Frag{S: fmt.Sprint(l.d.NoteNumber(r.Note)), F: faceSup, Sup: true, Note: r.Note, G: 0}
			f.W = kit.Measure(f.F, f.S) + 6
			if cur == nil {
				cur = &LWord{}
			}
			cur.Frags = append(cur.Frags, f)
			continue
		}
		if r.T == "\n" {
			flush()
			if len(out) > 0 {
				out[len(out)-1].brk = true
			}
			continue
		}
		face := style(r, base, forceB, forceI)
		startsSp := strings.HasPrefix(r.T, " ")
		endsSp := strings.HasSuffix(r.T, " ")
		for i, p := range strings.Fields(r.T) {
			f := Frag{S: p, F: face, Link: r.Link != "", G: g}
			f.W = kit.Measure(face, p)
			if i == 0 && !startsSp && cur != nil {
				cur.Frags = append(cur.Frags, f)
			} else {
				flush()
				cur = &LWord{Frags: []Frag{f}}
			}
		}
		if endsSp {
			flush()
		}
	}
	flush()
	return out
}

func wordW(w LWord) int {
	n := 0
	for _, f := range w.Frags {
		n += f.W
	}
	return n
}

// lines breaks tokens into lines of maxW, assigning Idx and absolute x /
// relative y (top of first line = 0). Returns the pieces (one per line).
func (l *lb) lines(words []LWord, base kit.Face, x, maxW int, selectable bool) []piece {
	space := kit.Measure(base, " ")
	var out []piece
	var line []LWord
	cx := x
	emit := func() {
		p := piece{h: base.Line}
		for _, w := range line {
			p.words = append(p.words, w)
		}
		out = append(out, p)
		line = nil
		cx = x
	}
	for _, w := range words {
		ww := wordW(w)
		if cx+ww > x+maxW && len(line) > 0 {
			emit()
		}
		w.R = image.Rect(cx-space/2, 0, cx+ww+space/2, base.Line)
		w.B = base.Asc
		if selectable {
			w.Idx = l.nextI
			l.nextI++
			var sb strings.Builder
			for _, f := range w.Frags {
				if !f.Sup {
					sb.WriteString(f.S)
				}
			}
			l.flow.words = append(l.flow.words, sb.String())
		} else {
			w.Idx = -1
		}
		line = append(line, w)
		cx += ww + space
		if w.brk {
			emit()
		}
	}
	if len(line) > 0 {
		emit()
	}
	return out
}

// text lays a text block out as line pieces.
func (l *lb) text(runs []doc.Run, base kit.Face, g uint8, x, maxW int, b, i, selectable bool) []piece {
	return l.lines(l.tokens(runs, base, g, b, i), base, x, maxW, selectable)
}

// ------------------------------------------------------------ block layout

// layoutFlow turns a flow's blocks into pages.
func layoutFlow(d *doc.Doc, id string, blocks []doc.Block, title string) *Flow {
	f := &Flow{ID: id, Title: title}
	l := &lb{d: d, flow: f}
	var pieces []piece
	body := kit.Body
	para := body.Line / 2

	for bi, b := range blocks {
		x, w := marginL, textW
		if b.Box {
			x += boxInset
			w -= boxInset
		}
		var ps []piece
		switch b.Type {
		case doc.H1:
			ps = l.text(b.Runs, faceTitle, 0, x, w, false, false, false)
			for i := range ps {
				ps[i].h = faceTitle.Line
			}
			ps = markHead(ps, plain(b.Runs), 40)
		case doc.H2:
			ps = l.text(b.Runs, faceH2, 0, x, w, false, false, false)
			ps = markHead(ps, plain(b.Runs), 36)
			if bi > 0 {
				ps[0].pageBefore = true
			}
		case doc.H3:
			ps = l.text(b.Runs, faceH3, 0, x, w, false, false, false)
			ps = markHead(ps, plain(b.Runs), 24)
			pieces = append(pieces, piece{h: 30}) // breathing room above
		case doc.H4:
			ps = l.text(b.Runs, body, 0, x, w, true, false, false)
			for i := range ps {
				ps[i].keepNext = true
			}
			ps[len(ps)-1].after = 8
			pieces = append(pieces, piece{h: 16})
		case doc.P:
			ps = l.text(b.Runs, body, 0, x, w, false, false, true)
			ps[len(ps)-1].after = para
		case doc.Pullout:
			pieces = append(pieces, piece{h: 12})
			ps = l.text(b.Runs, body, 0, x+48, w-96, false, false, true)
			ps[len(ps)-1].after = para + 12
		case doc.Quote:
			ps = l.text(b.Runs, body, 30, x+52, w-72, false, false, true)
			for i := range ps {
				ps[i].decos = append(ps[i].decos, deco{Kind: "fill", R: image.Rect(x+8, 0, x+14, ps[i].h), G: 170})
			}
			ps[len(ps)-1].after = para
		case doc.Meta:
			ps = l.text(b.Runs, kit.Small, 90, x, w, false, false, false)
			ps[len(ps)-1].after = para
		case doc.Li:
			ind := 44 * b.Indent
			ps = l.text(b.Runs, body, 0, x+ind+52, w-ind-52, false, false, true)
			if b.Marker != "" {
				m := LWord{Frags: []Frag{{S: b.Marker, F: kit.Body, W: kit.Measure(kit.Body, b.Marker)}}, Idx: -1}
				m.R = image.Rect(x+ind, 0, x+ind+52, body.Line)
				m.B = body.Asc
				ps[0].words = append(ps[0].words, m)
			}
			ps[len(ps)-1].after = para / 2
		case doc.Rule:
			ps = []piece{{h: 60, decos: []deco{{Kind: "fill", R: image.Rect(x+w/2-60, 28, x+w/2+60, 31), G: 0}}}}
		case doc.Img:
			ps = l.image(b, x, w)
		case doc.Video:
			ps = l.video(b, x, w)
		case doc.Table:
			ps = l.table(b, x, w)
		case doc.Detour:
			ps = l.detour(b, x, w)
		case doc.Carousel:
			ps = l.carousel(b, x, w)
		case doc.Deck:
			ps = l.deck(b, x, w)
		case doc.Timeline:
			ps = l.tnode(b, x, w)
		case doc.Widget:
			h := widgetHeight(b.ID)
			ps = []piece{{h: h, widget: b.ID, hits: []Hit{{R: image.Rect(x, 0, x+w, h), Kind: "widget", ID: b.ID}}, after: para}}
		default:
			continue
		}
		if b.Box {
			for i := range ps {
				ps[i].box = true
			}
		}
		pieces = append(pieces, ps...)
	}
	f.Pages = paginate(pieces)
	return f
}

func plain(runs []doc.Run) string {
	var sb strings.Builder
	for _, r := range runs {
		sb.WriteString(r.T)
	}
	return strings.TrimSpace(sb.String())
}

func markHead(ps []piece, head string, after int) []piece {
	for i := range ps {
		ps[i].keepNext = true
	}
	ps[0].head = head
	ps[len(ps)-1].after = after
	return ps
}

func (l *lb) caption(runs []doc.Run, x, w int) []piece {
	if len(runs) == 0 {
		return nil
	}
	ps := l.text(runs, kit.Small, 80, x, w, false, true, false)
	ps[len(ps)-1].after = kit.Body.Line / 2
	return ps
}

func (l *lb) image(b doc.Block, x, w int) []piece {
	if b.Src == "" || b.W == 0 {
		return nil
	}
	iw, ih := b.W, b.H
	ix := x
	if iw > w { // wide figure: let it run into the gutter margin, centred
		ix = marginL + (wideW-iw)/2
		if b.Box {
			ix = x
		}
	} else {
		ix = x + (w-iw)/2
	}
	if iw > wideW { // never wider than the page
		ih = ih * wideW / iw
		iw = wideW
		ix = marginL
	}
	p := piece{h: ih + 16, imgs: []imgRef{{Src: b.Src, R: image.Rect(ix, 8, ix+iw, 8+ih)}}}
	ps := []piece{p}
	if cap := l.caption(b.Caption, x, w); cap != nil {
		ps[0].keepNext = true
		ps = append(ps, cap...)
	} else {
		ps[0].after = kit.Body.Line / 2
	}
	return ps
}

func (l *lb) video(b doc.Block, x, w int) []piece {
	var ps []piece
	if b.Src != "" {
		iw, ih := b.W, b.H
		ix := x + (w-iw)/2
		p := piece{h: ih + 16, keepNext: true, imgs: []imgRef{{Src: b.Src, R: image.Rect(ix, 8, ix+iw, 8+ih)}}}
		// a play badge, so it reads as "this was a video"
		p.decos = append(p.decos, deco{Kind: "fill", R: image.Rect(ix+iw/2-44, 8+ih/2-44, ix+iw/2+44, 8+ih/2+44), G: 0})
		p.decos = append(p.decos, deco{Kind: "play", R: image.Rect(ix+iw/2-18, 8+ih/2-24, ix+iw/2+26, 8+ih/2+24), G: 255})
		ps = append(ps, p)
	}
	label := "Video — not playable on the device"
	if b.Title != "" {
		label = "Video: " + b.Title + " — not playable on the device"
	}
	meta := l.text([]doc.Run{{T: label}}, kit.Small, 90, x, w, false, false, false)
	meta[len(meta)-1].after = 6
	ps = append(ps, meta...)
	if cap := l.caption(b.Caption, x, w); cap != nil {
		ps = append(ps, cap...)
	} else {
		ps[len(ps)-1].after = kit.Body.Line / 2
	}
	return ps
}

func (l *lb) table(b doc.Block, x, w int) []piece {
	var ps []piece
	c1 := w * 34 / 100
	for ri, row := range b.Rows {
		var cols [][]piece
		rowH := 0
		for ci, cell := range row {
			cx, cw := x+8, c1-16
			if ci == 1 {
				cx, cw = x+c1+8, w-c1-16
			}
			lines := l.text(cell, kit.Body, 0, cx, cw, false, false, true)
			h := 0
			for _, ln := range lines {
				h += ln.h
			}
			rowH = max(rowH, h)
			cols = append(cols, lines)
		}
		// merge the cell lines into one piece per row (rows never split)
		p := piece{h: rowH + 20}
		for _, lines := range cols {
			y := 10
			for _, ln := range lines {
				for _, wd := range ln.words {
					wd.R = wd.R.Add(image.Pt(0, y))
					wd.B += y
					p.words = append(p.words, wd)
				}
				y += ln.h
			}
		}
		g := uint8(200)
		if ri == 0 {
			g = 0
		}
		p.decos = append(p.decos, deco{Kind: "fill", R: image.Rect(x, p.h-2, x+w, p.h), G: g})
		ps = append(ps, p)
	}
	if len(ps) > 0 {
		ps[0].decos = append(ps[0].decos, deco{Kind: "fill", R: image.Rect(x, 0, x+w, 2), G: 0})
		ps[len(ps)-1].after = kit.Body.Line / 2
	}
	return ps
}

// detour lays out the "openable" card: title, description, meta, hint.
func (l *lb) detour(b doc.Block, x, w int) []piece {
	inner := x + 28
	iw := w - 56
	var rows []piece
	rows = append(rows, piece{h: 24})
	rows = append(rows, l.text([]doc.Run{{T: b.Title, B: true}}, kit.Body, 0, inner, iw, true, false, false)...)
	rows = append(rows, piece{h: 10})
	rows = append(rows, l.text([]doc.Run{{T: b.Desc}}, kit.Small, 60, inner, iw, false, false, false)...)
	rows = append(rows, piece{h: 14})
	hint := strings.ToUpper(b.Info)
	if hint != "" {
		hint += "   ·   "
	}
	hint += "TAP TO OPEN"
	rows = append(rows, l.text([]doc.Run{{T: hint}}, kit.Small, 110, inner, iw, false, false, false)...)
	rows = append(rows, piece{h: 24})
	return []piece{merge(rows, x, w, b.ID, true)}
}

// merge stacks row pieces into one unsplittable card with a frame and a hit.
func merge(rows []piece, x, w int, flow string, frame bool) piece {
	p := piece{}
	y := 0
	for _, r := range rows {
		r.translate(y)
		p.words = append(p.words, r.words...)
		p.imgs = append(p.imgs, r.imgs...)
		p.decos = append(p.decos, r.decos...)
		y += r.h
	}
	p.h = y
	if frame {
		p.decos = append([]deco{{Kind: "frame", R: image.Rect(x, 0, x+w, y), G: 0, W: 3},
			{Kind: "fold", R: image.Rect(x+w-44, 0, x+w, 44)}}, p.decos...)
	}
	if flow != "" {
		p.hits = append(p.hits, Hit{R: image.Rect(x, 0, x+w, y), Kind: "flow", ID: flow})
	}
	p.after = kit.Body.Line
	return p
}

func (l *lb) carousel(b doc.Block, x, w int) []piece {
	var ps []piece
	// cover image (level 1), tappable
	if b.Src != "" {
		ix := x + (w-b.W)/2
		p := piece{h: b.H + 16, keepNext: true, imgs: []imgRef{{Src: b.Src, R: image.Rect(ix, 8, ix+b.W, 8+b.H)}}}
		if len(b.Tabs) > 0 {
			p.hits = append(p.hits, Hit{R: image.Rect(ix, 8, ix+b.W, 8+b.H), Kind: "flow", ID: b.Tabs[0].Flow})
		}
		ps = append(ps, p)
	}
	// tab row: five framed labels
	n := len(b.Tabs)
	if n > 0 {
		gap := 12
		tw := (w - gap*(n-1)) / n
		th := 96
		p := piece{h: th + 12}
		for i, t := range b.Tabs {
			tx := x + i*(tw+gap)
			r := image.Rect(tx, 0, tx+tw, th)
			p.decos = append(p.decos, deco{Kind: "frame", R: r, G: 0, W: 2})
			num, name, _ := strings.Cut(t.Label, " ")
			nw := LWord{Idx: -1, Frags: []Frag{{S: num, F: faceSmallB, W: kit.Measure(faceSmallB, num), G: 0}}}
			nw.R = image.Rect(tx+14, 10, tx+tw, 10+kit.Small.Line)
			nw.B = 10 + kit.Small.Asc
			lw := LWord{Idx: -1, Frags: []Frag{{S: name, F: kit.Small, W: kit.Measure(kit.Small, name), G: 0}}}
			lw.R = image.Rect(tx+14, 48, tx+tw, 48+kit.Small.Line)
			lw.B = 48 + kit.Small.Asc
			p.words = append(p.words, nw, lw)
			p.hits = append(p.hits, Hit{R: r, Kind: "flow", ID: t.Flow})
		}
		ps = append(ps, p)
		hint := l.text([]doc.Run{{T: "TAP A LEVEL TO READ IT"}}, kit.Small, 110, x, w, false, false, false)
		hint[len(hint)-1].after = kit.Body.Line
		ps = append(ps, hint...)
	}
	return ps
}

func (l *lb) deck(b doc.Block, x, w int) []piece {
	var ps []piece
	if b.Title != "" {
		ps = append(ps, l.text([]doc.Run{{T: strings.ToUpper(b.Title)}}, kit.Small, 90, x, w, false, false, false)...)
		ps = append(ps, piece{h: 12})
	}
	gap := 16
	cw := (w - gap) / 2
	ch := 128
	for i := 0; i < len(b.Cards); i += 2 {
		p := piece{h: ch + gap}
		for j := 0; j < 2 && i+j < len(b.Cards); j++ {
			c := b.Cards[i+j]
			cx := x + j*(cw+gap)
			r := image.Rect(cx, 0, cx+cw, ch)
			p.decos = append(p.decos, deco{Kind: "frame", R: r, G: 0, W: 3},
				deco{Kind: "fold", R: image.Rect(cx+cw-36, 0, cx+cw, 36)})
			tf := kit.Bold
			if kit.Measure(tf, c.Title) > cw-44 {
				tf = faceBoxB
			}
			tw := LWord{Idx: -1, Frags: []Frag{{S: c.Title, F: tf, W: kit.Measure(tf, c.Title), G: 0}}}
			ty := 22
			if c.Sub == "" {
				ty = (ch - kit.Body.Line) / 2
			}
			tw.R = image.Rect(cx+22, ty, cx+cw, ty+kit.Body.Line)
			tw.B = ty + kit.Body.Asc
			p.words = append(p.words, tw)
			if c.Sub != "" {
				sw := LWord{Idx: -1, Frags: []Frag{{S: c.Sub, F: kit.Small, W: kit.Measure(kit.Small, c.Sub), G: 80}}}
				sw.R = image.Rect(cx+22, 74, cx+cw, 74+kit.Small.Line)
				sw.B = 74 + kit.Small.Asc
				p.words = append(p.words, sw)
			}
			p.hits = append(p.hits, Hit{R: r, Kind: "flow", ID: c.Flow})
		}
		ps = append(ps, p)
	}
	if len(ps) > 0 {
		ps[len(ps)-1].after = kit.Body.Line / 2
	}
	return ps
}

func (l *lb) tnode(b doc.Block, x, w int) []piece {
	n := b.Node
	if n == nil {
		return nil
	}
	const pw = 200
	tx := x + pw + 28
	tw := w - pw - 28
	var rows []piece
	rows = append(rows, l.text([]doc.Run{{T: strings.ToUpper(n.Time)}}, kit.Small, 100, tx, tw, false, false, false)...)
	rows = append(rows, l.text([]doc.Run{{T: n.Name, B: true}}, kit.Body, 0, tx, tw, true, false, false)...)
	rows = append(rows, piece{h: 6})
	rows = append(rows, l.text([]doc.Run{{T: n.Text}}, kit.Body, 0, tx, tw, false, false, true)...)
	p := merge(rows, x, w, "", false)
	if n.Src != "" {
		p.imgs = append(p.imgs, imgRef{Src: n.Src, R: image.Rect(x, 0, x+n.W, n.H)})
		p.h = max(p.h, n.H)
	}
	p.after = kit.Body.Line
	return []piece{p}
}

// -------------------------------------------------------------- pagination

func paginate(pieces []piece) []Page {
	var pages []Page
	cur := Page{}
	y := topY
	empty := true
	head, pageHead := "", "" // section in effect now / at the top of this page
	var boxStart, boxEnd int // current callout bar range on this page
	closeBox := func() {
		if boxEnd > boxStart {
			cur.Decos = append(cur.Decos, deco{Kind: "fill", R: image.Rect(marginL+6, boxStart, marginL+12, boxEnd), G: 0})
		}
		boxStart, boxEnd = 0, 0
	}
	flush := func() {
		closeBox()
		cur.Head = pageHead
		pages = append(pages, cur)
		cur = Page{}
		y = topY
		empty = true
	}
	for i, p := range pieces {
		if p.head != "" {
			head = p.head
		}
		if (p.pageBefore && !empty) || (y+p.h > bottomY && !empty) {
			flush()
		}
		// keep-with-next: a heading whose follower won't fit moves too
		if p.keepNext && i+1 < len(pieces) {
			need := p.h + p.after + pieces[i+1].h
			if y+need > bottomY && !empty {
				flush()
			}
		}
		if empty {
			pageHead = head
		}
		p.translate(y)
		if p.box {
			if boxEnd == 0 {
				boxStart = y - 8
			}
			boxEnd = y + p.h + 8
		} else if boxEnd > 0 {
			closeBox()
		}
		cur.Words = append(cur.Words, p.words...)
		cur.Imgs = append(cur.Imgs, p.imgs...)
		cur.Decos = append(cur.Decos, p.decos...)
		cur.Hits = append(cur.Hits, p.hits...)
		if p.widget != "" {
			h := p.hits[0]
			cur.Widget = &h
		}
		y += p.h + p.after
		if p.h > 0 {
			empty = false
		}
	}
	if !empty || len(pages) == 0 {
		flush()
	}
	return pages
}
