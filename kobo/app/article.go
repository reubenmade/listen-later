package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// pageWord is a laid-out word carrying its global index in the article
// (so highlight ranges survive re-pagination) and its paragraph index
// (so margin ink can anchor to the paragraph beside it).
type pageWord struct {
	Word
	Idx    int
	Para   int
	Style  uint8 // 0 body, 1 heading, 2 list item, 3 quote
	HL     uint8 // heading level 1..3 when Style is 1
	Bullet bool  // first word of a list item: draw the bullet before it
	// A note reference inside this word: runes [RefAt, RefAt+RefLen) of S are
	// the note's number, RefTo the paragraph holding the note. RefLen 0 = none.
	RefAt, RefLen uint8
	RefTo         int
	// Href: 1 + the index of the hyperlink this word is part of, in
	// def.Hrefs[Para]; 0 = none.
	Href int
	// Rx: this word carries live values (reactive_view.go): text and {values}.
	Rx []rxSeg
}

type figPlace struct {
	R     image.Rectangle
	Style int
	Path  string // a synced image file (Style is ignored)
}

// chapter is where a chapter (or, in an article, a section) begins.
type chapter struct {
	Page  int // page it starts on
	Word  int // global index of its first word
	Title string
}

type page struct {
	words []pageWord
	figs  []figPlace
	rx    []rxPlace // a reactive instant's widgets and callout boxes (reactive_view.go)
}

// Article is a leaf level in the pager: the physical buttons page it,
// dragging on text selects for highlighting, and pen strokes in the right
// margins become ink anchored to the line beside them. There is no
// tap-to-page and no on-screen nav — tap is reserved for the pager's
// descend gesture, which a leaf ignores.
type Article struct {
	def        ArticleDef
	titleLines []string // the title set above page one, when the text lacks it
	sentNote   []string // an agent's "why I'm sending you this", under the title
	pages      []page
	cur        int
	m          int                       // left margin
	shift      func(para int) (int, int) // pushed-in tab stops for a paragraph
	textW      int
	top        int // content area top
	bottom     int // content area bottom

	// active selection (word index range, -1 = none)
	selAnchor int
	selDirty  image.Rectangle // what the selection changed and has not been repainted
	selFlush  time.Time
	selCur    int
	dragging  bool
	downAt    image.Point

	// in-flight margin ink stroke (screen coords)
	inkCur   [][3]int // the stroke being written: x, y, width (nib.go)
	inkLast  [2]int
	nib      Nib
	pen      inkPen
	inkDirty image.Rectangle
	inkFlush time.Time
	// ink written since the last settling pass, and when the pen last lifted
	inkSettle image.Rectangle
	inkAt     time.Time

	// side-button swipe (push a paragraph's margin) and eraser bookkeeping
	chrome  bool // status bar + running head are showing (set by the pager)
	btnMode int  // what the side-button stroke in progress is doing
	btnAt   image.Point
	// a finger down on a word and not yet moved: when, and where (see Tick)
	holdAt time.Time
	// linkHeld: a finger held on a hyperlink. It is not a selection yet: let
	// go there and it is a tap (the link opens); slide onto another word and
	// the highlight starts from the link's word (see Tick, Touch).
	linkHeld bool
	linkWord int
	holdPt image.Point
	retBtn   image.Rectangle // "back to p. N", when away at a note
	backRefs map[int][2]int  // note paragraph -> (paragraph, word) that refers to it
	// the highlight stroke in progress began as a finger hold (not the pen's
	// side button), and whether it has left the word it started on
	fingerSel bool
	selMoved  bool
	erased    bool
	inkBox    image.Rectangle // bounds of the stroke being drawn
	lastInk   inkAnchor       // where the previous stroke was tied (a note is many strokes)

	imgCache map[string]*image.RGBA // scaled figures, by file
	nWords   int                    // total words (for percent read)
	chapters []chapter              // where each chapter starts, in order
	footX    int                    // left edge of the footer's text (tap target)
	rxv      rxView                 // a reactive instant's gesture and what is on the panel (reactive_view.go)
}

const figHeight = 420

// Side-button stroke modes.
const (
	btnNone = iota
	btnHighlight
	btnMargin
)

// Reader page geometry: where text starts and how much the footer keeps.
const (
	readerTop   = 58
	readerFoot  = 64
	readerHeadH = 150 // height of the status bar + running head when shown

	landscapeMeasure = 1100 // widest text column when the device is on its side
)

// tabW is one stop of the margin push: how far a paragraph's edge moves in
// per side-button swipe.
const (
	tabW    = 84
	maxTabs = 6
)

func NewArticle(a *App, def ArticleDef) *Article {
	applyReader()
	// The page belongs to the text: no status bar or running head while
	// reading (tap the top edge to bring them up), and one thin progress line
	// at the foot.
	s := &Article{def: def, m: rdMarginPx[RS.Margin], top: readerTop, selAnchor: -1, selCur: -1,
		imgCache: map[string]*image.RGBA{}}
	if a.W > a.H {
		// Landscape: a full-width line is too long to read. Keep the measure
		// and give the rest to the margins — room for notes on both sides.
		s.m = max(s.m, (a.W-landscapeMeasure)/2)
	}
	s.bottom = a.H - readerFoot
	// Even margins: the text column is centred. Room for notes is made per
	// paragraph, on either side, by pushing its margin in (pushMargin).
	s.textW = a.W - 2*s.m
	// A note written in a wider margin than this layout has (landscape ->
	// portrait, or a smaller margin setting) makes its own room: its
	// paragraph is pushed in by as many tab stops as the note needs, exactly
	// as if the margin had been pushed by hand.
	autoL, autoR := map[int]int{}, map[int]int{}
	for _, mi := range a.Store.MarginForArticle(def.ID) {
		if len(mi.Pts) == 0 || mi.LH <= 0 {
			continue
		}
		reach := 0 // how far out from the paragraph's edge the stroke goes, px
		for _, p := range mi.Pts {
			if (p[1] == 1 || p[1] == 2) && p[2] > reach {
				reach = p[2]
			}
		}
		if reach == 0 {
			continue
		}
		need := reach*rdBody.Line/mi.LH + 24 - s.m // beyond what the margin holds
		if need <= 0 {
			continue
		}
		tabs := min((need+tabW-1)/tabW, maxTabs)
		side := autoL
		if mi.Pts[0][1] == 2 {
			side = autoR
		}
		side[mi.Para] = max(side[mi.Para], tabs)
	}
	s.shift = func(para int) (int, int) {
		l, r := a.Store.Shift(def.ID, para)
		l, r = max(l, autoL[para]), max(r, autoR[para])
		// never squeeze the text itself below a readable column
		for (s.textW-(l+r)*tabW) < 520 && l+r > 0 {
			if l >= r {
				l--
			} else {
				r--
			}
		}
		return l, r
	}
	t0 := time.Now()
	s.paginate(a)
	if d := time.Since(t0); d > 200*time.Millisecond {
		log.Printf("article: paginated %q: %d pages, %d words in %s", def.Title, len(s.pages), s.nWords, d.Round(time.Millisecond))
	}
	return s
}

// opensWithTitle: the first text block is already the document's title.
func (s *Article) opensWithTitle() bool {
	norm := func(t string) string {
		return strings.Join(strings.Fields(strings.ToLower(t)), " ")
	}
	title := norm(s.def.Title)
	for pi, para := range s.def.Paras {
		if s.def.kindOf(pi) == "img" {
			continue
		}
		first := norm(para)
		if title == "" || first == "" {
			return title == ""
		}
		if len(first) > 200 {
			return false
		}
		return strings.HasPrefix(title, first) || strings.HasPrefix(first, title)
	}
	return true
}

// wrapLines breaks text into lines no wider than w.
func wrapLines(f Face, text string, w int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && Measure(f, line+" "+word) > w {
			lines = append(lines, line)
			line = word
			continue
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

const (
	liIndent    = 46
	quoteIndent = 40
)

// paginate flows paragraphs (headings, list items, quotes, figures) into
// pages. Every word keeps its GLOBAL index — its position among all the
// whitespace-separated words of the document's text blocks, figures counting
// for none — so highlights survive any re-layout and mean the same thing on
// every client.
func (s *Article) paginate(a *App) {
	if s.def.Reactive != nil {
		s.paginateRx(a)
		return
	}
	s.pages = nil
	cur := page{}
	y := s.top
	// Most saved articles carry their title only as metadata: the text opens
	// on the dateline. Set it above the first page (it is not a paragraph,
	// so word and paragraph numbering are untouched).
	s.titleLines = nil
	if s.def.Kind != "book" && !s.opensWithTitle() {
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
	gw := 0       // global word counter
	prevHead := 0 // level of the heading the previous block was, if it was one
	newPage := func() {
		s.pages = append(s.pages, cur)
		cur = page{}
		y = s.top
	}
	for pi, para := range s.def.Paras {
		kind := s.def.kindOf(pi)

		if kind == "img" {
			path := s.def.Imgs[pi]
			if path == "" {
				continue // decorative or not downloaded: no words, no space
			}
			w, h := imageSize(path)
			if w == 0 {
				continue
			}
			fw := min(s.textW, w)
			fh := h * fw / w
			if maxH := s.bottom - s.top; fh > maxH {
				fh = maxH
				fw = w * fh / h
			}
			if y+fh > s.bottom && len(cur.words)+len(cur.figs) > 0 {
				newPage()
			}
			x := s.m + (s.textW-fw)/2
			cur.figs = append(cur.figs, figPlace{R: image.Rect(x, y, x+fw, y+fh), Path: path})
			y += fh + rdBody.Line/2
			continue
		}

		sl, sr := s.shift(pi)
		face, x, w, style := rdBody, s.m+sl*tabW, s.textW-(sl+sr)*tabW, uint8(0)
		level := 0
		subtitle := false
		if kind == "h" {
			level = 3
			if pi < len(s.def.Levels) && s.def.Levels[pi] >= 1 {
				level = min(s.def.Levels[pi], 3)
			}
		} else if kind == "p" && prevHead > 0 && isSubtitle(para) {
			// "PART I" / "Perception": books set the line under a heading
			// as part of the heading, but mark it up as a plain paragraph.
			kind, level, subtitle = "h", min(prevHead+1, 3), true
		}
		afterHead := prevHead > 0
		prevHead = 0
		if kind == "h" {
			prevHead = level
		}
		switch kind {
		case "h":
			face, style = rdHeads[level], 1
			if !subtitle {
				used := float64(y-s.top) / float64(s.bottom-s.top)
				onPage := len(cur.words)+len(cur.figs) > 0
				switch {
				case s.def.Kind == "book" && level <= 2 && onPage && used >= 0.5:
					// a chapter opens on a fresh page — unless that would
					// strand a mostly empty one; then it follows on, set
					// well apart from what came before
					newPage()
				case s.def.Kind == "book" && level <= 2 && onPage && !lastWasHead(cur):
					y += rdBody.Line * 2
				case onPage:
					y += rdBody.Line / 3 // air above a heading
				}
			}
			// a heading must not be the last thing on a page
			if y+face.Line*2+rdBody.Line*2 > s.bottom && len(cur.words)+len(cur.figs) > 0 {
				newPage()
			}
			// A chapter starts here (in a book: parts and chapters, not
			// sections). A heading straight under another belongs to the
			// same start ("PART I" / the chapter title).
			if !subtitle && !afterHead && (s.def.Kind != "book" || level <= 2) {
				s.chapters = append(s.chapters, chapter{Page: len(s.pages), Word: gw, Title: para})
			}
		case "li":
			x, w, style = x+liIndent, w-liIndent, 2
		case "quote":
			x, w, style = x+quoteIndent, w-quoteIndent, 3
		}
		lw := 0 // words of this paragraph placed so far
		links := s.def.Hrefs[pi]
		var spans [][2]int
		if len(links) > 0 {
			spans = wordSpans(para)
		}
		add := func(words []Word, n int) {
			for i := 0; i < n; i++ {
				pw := pageWord{Word: words[i], Idx: gw, Para: pi, Style: style, HL: uint8(level)}
				for _, r := range s.def.Refs[pi] {
					if r[0] == lw && r[1] < 250 && r[2] > 0 && r[2] < 8 && r[1]+r[2] <= len([]rune(pw.S)) {
						pw.RefAt, pw.RefLen, pw.RefTo = uint8(r[1]), uint8(r[2]), r[3]
					}
				}
				pw.Href = hrefOf(links, spans, lw)
				cur.words = append(cur.words, pw)
				gw++
				lw++
			}
		}
		first := len(cur.words)
		markBullet := func(start int) {
			if kind == "li" && start < len(cur.words) {
				cur.words[start].Bullet = true
			}
		}

		layout := func(text string, y int) ([]Word, int) {
			if kind != "h" && RS.Bionic { // bold openings make a word wider
				return LayoutWordsBy(face, text, x, y, w, bodyMeasure)
			}
			return LayoutWords(face, text, x, y, w)
		}
		words, endY := layout(para, y)
		if endY > s.bottom && len(cur.words)+len(cur.figs) > 0 {
			newPage()
			first = 0
			words, endY = layout(para, y)
		}
		if endY <= s.bottom {
			add(words, len(words))
			markBullet(first)
			y = endY + face.Line/2
		} else {
			// A paragraph taller than a page: split it word by word.
			fields := strings.Fields(para)
			taken := 0
			bulleted := false
			for taken < len(fields) {
				words, _ = layout(strings.Join(fields[taken:], " "), y)
				n := 0
				for _, wd := range words {
					if wd.R.Max.Y > s.bottom {
						break
					}
					n++
				}
				if n == 0 {
					newPage()
					continue
				}
				start := len(cur.words)
				add(words, n)
				if !bulleted {
					markBullet(start)
					bulleted = true
				}
				taken += n
				if taken < len(fields) {
					newPage()
				} else {
					y = words[n-1].R.Max.Y + face.Line/2
				}
			}
		}
		if fig, ok := s.def.FigAfter[pi]; ok {
			if y+figHeight > s.bottom {
				newPage()
			}
			cur.figs = append(cur.figs, figPlace{R: image.Rect(s.m, y, a.W-s.m, y+figHeight), Style: fig})
			y += figHeight + rdBody.Line
		}
	}
	if len(cur.words)+len(cur.figs) > 0 {
		s.pages = append(s.pages, cur)
	}
	if len(s.pages) == 0 {
		s.pages = []page{{}}
	}
	s.nWords = gw
}

// isSubtitle: a short line with no sentence punctuation, directly under a
// heading, is the rest of that heading.
func isSubtitle(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 60 || len(strings.Fields(text)) > 8 {
		return false
	}
	return !strings.ContainsAny(text[len(text)-1:], ".,;:!?…”\"")
}

// lastWasHead: the page so far ends in a heading (a chapter heading straight
// after a part heading needs no extra gap).
func lastWasHead(p page) bool {
	return len(p.words) > 0 && p.words[len(p.words)-1].Style == 1
}

// blockAt is the paragraph (server block) at the top of a page — the
// medium-independent reading position.
func (s *Article) blockAt(pg int) int {
	pg = clamp(pg, 0, len(s.pages)-1)
	if w := s.pages[pg].words; len(w) > 0 {
		return w[0].Para
	}
	return 0
}

// pageForBlock is the page on which a paragraph starts (or the nearest
// earlier text, for a block that has none of its own).
func (s *Article) pageForBlock(block int) int {
	best := 0
	for i, pg := range s.pages {
		if len(pg.words) == 0 {
			continue
		}
		if pg.words[0].Para > block {
			break
		}
		best = i
	}
	return best
}

// pct is the fraction of the document's words before page pg.
func (s *Article) pct(pg int) float64 {
	if s.nWords == 0 {
		return 0
	}
	pg = clamp(pg, 0, len(s.pages)-1)
	if w := s.pages[pg].words; len(w) > 0 {
		return float64(w[0].Idx) / float64(s.nWords)
	}
	return 0
}

// wordSpan is the global word range [first, last] shown on page pg.
func (s *Article) wordSpan(pg int) (int, int) {
	pg = clamp(pg, 0, len(s.pages)-1)
	w := s.pages[pg].words
	if len(w) == 0 {
		return 0, 0
	}
	return w[0].Idx, w[len(w)-1].Idx
}

func (s *Article) Render(a *App) {
	c := a.D.Canvas()
	defer s.drawHead(a) // over the top of the page, only while called up

	p := s.pages[s.cur]
	if s.def.Reactive != nil {
		s.rxBegin()
		defer func() { s.rxv.painted = s.rxv.cur }() // what a full paint shows is what the next partial paint is measured against
	}
	if s.cur == 0 && len(s.titleLines) > 0 {
		y := s.top
		for _, ln := range s.titleLines {
			DrawStringTop(c, rdHeads[1], ln, s.m, y, 0)
			y += rdHeads[1].Line
		}
		DrawStringTop(c, Small, fitText(Small, cleanByline(s.def.Byline), s.textW), s.m, y+6, 60)
		y += Small.Line + 14
		for _, ln := range s.sentNote { // why the agent sent it
			DrawStringTop(c, Small, ln, s.m, y, 0)
			y += Small.Line
		}
	}
	// figures first (words never overlap them)
	for _, f := range p.figs {
		if f.Path != "" {
			if img := s.figure(f); img != nil {
				draw.Draw(c, f.R, img, image.Point{}, draw.Src)
			}
			continue
		}
		drawFigure(c, f.R, f.Style)
	}
	if s.def.Reactive != nil {
		s.rxDrawPlaces(a, p)
	}
	// Highlights, and the selection being made, which is drawn as the
	// highlight it is about to become (marker.go). A highlight that carries a
	// note gets an asterisk in the margin beside its first line, and an
	// underline if it has no colour.
	hls := s.shownHighlights(a)
	underlined := map[int]bool{}
	var noteMarks [][3]int // x, y, radius — drawn last, over everything
	defer func() {
		for _, m := range noteMarks {
			drawAsterisk(c, m[0], m[1], m[2])
		}
	}()
	for _, h := range hls {
		first := true
		for _, w := range p.words {
			if w.Idx < h.Start || w.Idx > h.End {
				continue
			}
			if h.Note != nil && h.Color == "" {
				underlined[w.Idx] = true
			}
			if h.Note != nil && first {
				if l, _ := s.column(a, w.Para); l >= 90 { // a margin wide enough to see it in
					noteMarks = append(noteMarks, [3]int{l - 30, (w.R.Min.Y + w.R.Max.Y) / 2, 11})
				}
			}
			if h.Note != nil && w.Idx == h.End {
				// raised, in the gap after the last word: visible whatever
				// the margins are
				noteMarks = append(noteMarks, [3]int{w.R.Max.X, w.R.Min.Y + w.R.Dy()*3/10, 8})
			}
			first = false
		}
	}
	for _, b := range s.bands(p, hls) {
		markerStroke(c, b, a.W)
	}
	for _, w := range p.words {
		underline := underlined[w.Idx]
		face := rdBody
		if w.Style == 1 {
			face = rdHeads[clamp(int(w.HL), 1, 3)]
		}
		space := Measure(face, " ")
		if w.Rx != nil {
			s.rxDrawWord(a, s.def.Reactive, &w)
		} else if w.RefLen > 0 { // "fraud.12": the number raised and small, as a note reference is printed
			r := []rune(w.S)
			pre, num, post := string(r[:w.RefAt]), string(r[w.RefAt:w.RefAt+w.RefLen]), string(r[w.RefAt+w.RefLen:])
			x := w.R.Min.X + space/2
			if w.Style != 1 {
				x += drawBody(c, pre, x, w.B, 0) + 1
			} else {
				x += DrawString(c, face, pre, x, w.B, 0) + 1
			}
			DrawString(c, rdSup, num, x, w.B-face.Asc*38/100, 0)
			DrawString(c, face, post, x+Measure(rdSup, num)+1, w.B, 0)
		} else if w.Style != 1 {
			drawBody(c, w.S, w.R.Min.X+space/2, w.B, 0)
		} else {
			DrawString(c, face, w.S, w.R.Min.X+space/2, w.B, 0)
		}
		if w.Bullet {
			fillCircle(c, w.R.Min.X-liIndent/2, w.B-rdBody.Asc/3, 5, 0)
		}
		if w.Style == 3 { // quote: a rule down the left of every line
			sl, _ := s.shift(w.Para)
			qx := s.m + sl*tabW
			FillRect(c, image.Rect(qx+10, w.R.Min.Y, qx+15, w.R.Max.Y), 120)
		}
		if underline {
			HLine(c, w.R.Min.X, w.R.Max.X, w.B+8, 5, 0)
		}
		if w.Href > 0 && w.Style != 1 { // a hyperlink: a thin rule, lighter than a highlight's
			HLine(c, w.R.Min.X+space/2, w.R.Max.X-space/2, w.B+5, 2, 90)
		}
	}
	// pushed margins: a hairline down the freed side, so the space reads as
	// deliberate room for notes rather than a layout glitch
	seen := map[int]bool{}
	for _, w := range p.words {
		if seen[w.Para] {
			continue
		}
		seen[w.Para] = true
		sl, sr := s.shift(w.Para)
		if sl == 0 && sr == 0 {
			continue
		}
		top, bot := s.paraSpan(w.Para)
		if sl > 0 {
			FillRect(c, image.Rect(s.m+sl*tabW-18, top, s.m+sl*tabW-17, bot), 150)
		}
		if sr > 0 {
			FillRect(c, image.Rect(a.W-s.m-sr*tabW+17, top, a.W-s.m-sr*tabW+18, bot), 150)
		}
	}

	// saved margin ink on this page
	for _, mi := range a.Store.MarginForArticle(s.def.ID) {
		for _, pts := range s.inkOnPage(a, mi) {
			InkStroke(c, pts, func(p [3]int) (float64, float64) { return float64(p[0]), float64(p[1]) }, 1, c.Bounds())
		}
	}
	s.drawAgentNotes(a)
}

// drawAsterisk marks "there is a note here" in the margin.
func drawAsterisk(c *image.RGBA, cx, cy, r int) {
	Line(c, cx, cy-r, cx, cy+r, 3, 0)
	dx, dy := r*87/100, r/2
	Line(c, cx-dx, cy-dy, cx+dx, cy+dy, 3, 0)
	Line(c, cx-dx, cy+dy, cx+dx, cy-dy, 3, 0)
}

// highlightAt is the saved highlight covering a word, if any.
func (s *Article) highlightAt(a *App, idx int) (Highlight, bool) {
	for _, h := range a.Store.ForArticle(s.def.ID) {
		if idx >= h.Start && idx <= h.End {
			return h, true
		}
	}
	return Highlight{}, false
}

// drawHead paints the status bar and running head over the top of the page.
// They are hidden while reading; a tap on the top edge shows them until the
// next page turn.
func (s *Article) drawHead(a *App) {
	if !s.chrome {
		return
	}
	c := a.D.Canvas()
	FillRect(c, image.Rect(0, 0, a.W, readerHeadH), 255)
	DrawStatusBar(a)
	hm := 70
	head := fitText(Small, strings.ToUpper(s.def.Title), a.W/2)
	DrawTracked(c, Small, head, hm, StatusBarH+22, 70, 2)
	by := fmt.Sprintf("%s   ·   MENU", strings.ToUpper(fitText(Small, s.def.Byline, 360)))
	DrawTracked(c, Small, by, a.W-hm-MeasureTracked(Small, by, 2), StatusBarH+22, 0, 2)
	HLine(c, 0, a.W, readerHeadH-4, 4, 0)
}

// Footer. One hairline that fills as you read, with a tick where the next
// chapter starts (tap the line for every chapter), and one figure at the
// right that a tap cycles: time left in the chapter, pages left in the
// chapter, time left in the book, pages left in the book, page of pages.
var (
	footMode  int  // which figure the footer shows
	footMarks bool // all chapter ticks, not just the next
	footPath  string
)

const footModes = 5

func LoadFooter(dataDir string) {
	footPath = filepath.Join(dataDir, "footer.json")
	var f struct {
		Mode  int  `json:"mode"`
		Marks bool `json:"marks"`
	}
	if data, err := os.ReadFile(footPath); err == nil && json.Unmarshal(data, &f) == nil {
		footMode, footMarks = ((f.Mode%footModes)+footModes)%footModes, f.Marks
	}
}

func saveFooter() {
	if footPath == "" {
		return
	}
	data, _ := json.Marshal(map[string]any{"mode": footMode, "marks": footMarks})
	os.WriteFile(footPath, data, 0644)
}

// nextChapter is the first chapter starting after the current page, if any.
func (s *Article) nextChapter() (chapter, bool) {
	for _, ch := range s.chapters {
		if ch.Page > s.cur {
			return ch, true
		}
	}
	return chapter{}, false
}

// minsFor turns a word count into reading minutes, at the pace the server's
// estimate for this document implies (230 wpm when it gave none).
func (s *Article) minsFor(words int) int {
	wpm := 230.0
	if s.def.Mins > 0 && s.nWords > 0 {
		wpm = float64(s.nWords) / float64(s.def.Mins)
	}
	return int(float64(max(words, 0))/wpm + 0.5)
}

func fmtMins(m int) string {
	switch {
	case m < 1:
		return "<1 MIN"
	case m >= 60:
		return fmt.Sprintf("%d H %d MIN", m/60, m%60)
	}
	return fmt.Sprintf("%d MIN", m)
}

func fmtPages(n int) string {
	if n == 1 {
		return "1 PAGE"
	}
	return fmt.Sprintf("%d PAGES", n)
}

// footLabel is the footer's figure for a mode.
func (s *Article) footLabel(mode int) string {
	n := len(s.pages)
	here := 0 // first word of the current page
	if lo, _ := s.wordSpan(s.cur); lo >= 0 {
		here = lo
	}
	whole := "BOOK"
	if s.def.Kind != "book" {
		whole = "ARTICLE"
	}
	chEnd, chPage := s.nWords, n // the chapter runs to the end unless another follows
	if ch, ok := s.nextChapter(); ok {
		chEnd, chPage = ch.Word, ch.Page
	}
	switch mode {
	case 0:
		return fmtMins(s.minsFor(chEnd-here)) + " LEFT IN CHAPTER"
	case 1:
		return fmtPages(max(chPage-s.cur-1, 0)) + " LEFT IN CHAPTER"
	case 2:
		return fmtMins(s.minsFor(s.nWords-here)) + " LEFT IN " + whole
	case 3:
		return fmtPages(n-s.cur-1) + " LEFT IN " + whole
	}
	return fmt.Sprintf("%d / %d", s.cur+1, n)
}

// pageForWord: the page holding a word; the block's page when the word is
// not laid out anywhere (a stale number).
func (s *Article) pageForWord(word, block int) int {
	for i := range s.pages {
		if lo, hi := s.wordSpan(i); word >= lo && word <= hi && hi >= lo {
			return i
		}
	}
	return s.pageForBlock(block)
}

// paraFirstWord: the global number of a paragraph's first word (-1 if it
// has none laid out).
func (s *Article) paraFirstWord(para int) int {
	for _, pg := range s.pages {
		for _, w := range pg.words {
			if w.Para == para {
				return w.Idx
			}
			if w.Para > para {
				return -1
			}
		}
	}
	return -1
}

// noteSource: paragraph para is a note that the text refers to; returns the
// paragraph and word (within it) of the reference.
func (s *Article) noteSource(para int) (int, int, bool) {
	if s.backRefs == nil {
		s.backRefs = map[int][2]int{}
		for src, refs := range s.def.Refs {
			for _, r := range refs {
				if _, dup := s.backRefs[r[3]]; !dup {
					s.backRefs[r[3]] = [2]int{src, r[0]}
				}
			}
		}
	}
	v, ok := s.backRefs[para]
	return v[0], v[1], ok
}

func (s *Article) drawFoot(a *App) {
	c := a.D.Canvas()
	// away from the text, at a note: the way back, on every page until taken
	s.retBtn = image.Rectangle{}
	lbl := ""
	if a.ReturnLabel != nil {
		lbl = a.ReturnLabel() // peeking from a brief: the way back to it
	}
	if lbl == "" && a.ReturnPage != nil {
		if pg := a.ReturnPage(); pg > 0 {
			lbl = fmt.Sprintf("back to p. %d", pg)
		}
	}
	if lbl != "" {
		w := Measure(Small, lbl) + 44
		s.retBtn = image.Rect(s.m, a.H-74, s.m+w, a.H-14)
		FillRect(c, s.retBtn, 0)
		DrawStringTop(c, Small, lbl, s.retBtn.Min.X+22, s.retBtn.Min.Y+(s.retBtn.Dy()-Small.Line)/2, 255)
	}
	n := len(s.pages)
	mode := footMode
	if len(s.chapters) < 2 && mode < 2 {
		mode += 2 // no chapters to speak of: the whole-document figures
	}
	label := s.footLabel(mode)
	lw := MeasureTracked(Small, label, 2)
	y := a.H - 34
	x0, x1 := s.m, a.W-s.m-lw-28
	if !s.retBtn.Empty() {
		x0 = s.retBtn.Max.X + 24 // the progress line starts after the button
	}
	s.footX = x1
	FillRect(c, image.Rect(x0, y, x1, y+2), 190)
	at := func(pg int) int {
		if n < 2 {
			return x0
		}
		return x0 + (x1-x0)*pg/(n-1)
	}
	if n > 1 {
		FillRect(c, image.Rect(x0, y-2, at(s.cur), y+4), 0)
	}
	next, hasNext := s.nextChapter()
	for _, ch := range s.chapters {
		switch {
		case hasNext && ch.Page == next.Page:
			FillRect(c, image.Rect(at(ch.Page)-1, y-9, at(ch.Page)+2, y+11), 0)
		}
	}
	DrawTracked(c, Small, label, a.W-s.m-lw, y-18, 90, 2)
}

// footTap: the figure cycles; the line shows or hides every chapter mark.
func (s *Article) footTap(a *App, pt image.Point) {
	if pt.X >= s.footX {
		footMode = (footMode + 1) % footModes
		if len(s.chapters) < 2 && footMode < 2 {
			footMode = 2
		}
	} else {
		s.showChapters(a) // the line: where you are among the chapters
		return
	}
	saveFooter()
	strip := image.Rect(0, s.bottom+6, a.W, a.H)
	FillRect(a.D.Canvas(), strip, 255)
	s.drawFoot(a)
	a.D.Refresh(strip, RefreshAuto)
}

// showChapters lists the chapters: which are behind you, which you are in,
// and where your highlights, notes and pen marks are. Tap one to go there.
func (s *Article) showChapters(a *App) {
	if len(s.chapters) == 0 {
		return
	}
	hls := a.Store.ForArticle(s.def.ID)
	inks := a.Store.MarginForArticle(s.def.ID)
	var items []sheetItem
	curItem := 0
	for i, ch := range s.chapters {
		ch := ch
		endWord, endPage := s.nWords, len(s.pages)
		if i+1 < len(s.chapters) {
			endWord, endPage = s.chapters[i+1].Word, s.chapters[i+1].Page
		}
		nHl, nNote, nInk := 0, 0, 0
		for _, h := range hls {
			if h.Start >= ch.Word && h.Start < endWord {
				nHl++
				if h.Note != nil {
					nNote++
				}
			}
		}
		for _, mi := range inks {
			if len(mi.Pts) > 0 && mi.Pts[0][0] >= ch.Word && mi.Pts[0][0] < endWord {
				nInk++
			} else if len(mi.Pts) == 0 && mi.Anchored && mi.AnchorWord >= ch.Word && mi.AnchorWord < endWord {
				nInk++
			}
		}
		state := 0 // 0 ahead, 1 reading, 2 read
		switch {
		case s.cur >= endPage:
			state = 2
		case s.cur >= ch.Page:
			state, curItem = 1, i
		}
		frac := 0.0
		if state == 1 && endPage > ch.Page {
			frac = float64(s.cur-ch.Page+1) / float64(endPage-ch.Page)
		}
		items = append(items, sheetItem{
			OnTap: func() {
				a.modal = nil
				if a.OnGoto != nil {
					a.OnGoto(ch.Page)
				}
			},
			Draw: func(c *image.RGBA, row image.Rectangle) {
				// read state: a box that is empty, part filled, or solid
				box := image.Rect(row.Min.X+22, row.Min.Y+32, row.Min.X+50, row.Min.Y+60)
				StrokeRect(c, box, 2, 0)
				switch state {
				case 2:
					FillRect(c, box, 0)
				case 1:
					FillRect(c, image.Rect(box.Min.X, box.Min.Y, box.Min.X+max(int(float64(box.Dx())*frac), 4), box.Max.Y), 0)
				}
				// right to left: page, then the marks made in this chapter
				x := row.Max.X - 24
				pg := fmt.Sprintf("p %d", ch.Page+1)
				x -= Measure(Small, pg)
				DrawStringTop(c, Small, pg, x, row.Min.Y+30, 100)
				cy := row.Min.Y + 46
				mark := func(n int, icon func(cx int)) {
					if n == 0 {
						return
					}
					num := fmt.Sprintf("%d", n)
					x -= 28 + Measure(Small, num)
					DrawStringTop(c, Small, num, x, row.Min.Y+30, 0)
					x -= 34
					icon(x + 14)
				}
				mark(nInk, func(cx int) { // a pen squiggle
					Line(c, cx-12, cy+6, cx-5, cy-7, 3, 0)
					Line(c, cx-5, cy-7, cx+2, cy+6, 3, 0)
					Line(c, cx+2, cy+6, cx+10, cy-7, 3, 0)
				})
				mark(nNote, func(cx int) { drawAsterisk(c, cx, cy, 10) })
				mark(nHl, func(cx int) { // a highlighter bar
					FillRect(c, image.Rect(cx-13, cy-8, cx+13, cy+8), 150)
				})
				face := Body
				if state == 1 {
					face = Bold
				}
				DrawStringTop(c, face, fitText(face, ch.Title, x-(row.Min.X+72)-20), row.Min.X+72, row.Min.Y+22, 0)
			},
		})
	}
	title := "Chapters"
	if s.def.Kind != "book" {
		title = "Sections"
	}
	sheet := NewListSheet(a, title, items)
	sheet.page = curItem / sheetPerPage
	a.ShowModal(sheet)
}

// pageWeight says how hard a page is on the screen when it is turned away
// from or onto: 0 plain text, 1 text with highlights or pen marks, 2 images.
func (s *Article) pageWeight(a *App, pg int) int {
	if pg < 0 || pg >= len(s.pages) {
		return 0
	}
	if len(s.pages[pg].figs) > 0 {
		return 2
	}
	if s.def.Reactive != nil {
		if w := s.rxPageWeight(pg); w > 0 {
			return w
		}
	}
	lo, hi := s.wordSpan(pg)
	for _, h := range a.Store.ForArticle(s.def.ID) {
		if h.Start <= hi && h.End >= lo {
			return 1
		}
	}
	keep := s.cur
	s.cur = pg
	defer func() { s.cur = keep }()
	for _, mi := range a.Store.MarginForArticle(s.def.ID) {
		if len(s.inkOnPage(a, mi)) > 0 {
			return 1
		}
	}
	return 0
}

// inkAnchor is what a stroke was tied to — kept so the next stroke of the
// same note (written straight after, right beside it) is tied the same way
// and the note moves as one piece.
type inkAnchor struct {
	word, kind, lineY, lh int
	at                    time.Time
	box                   image.Rectangle
	page                  int
}

// pageWordIndex: the current page's words by global index.
func (s *Article) pageWordIndex() map[int]*pageWord {
	words := s.pages[s.cur].words
	m := make(map[int]*pageWord, len(words))
	for i := range words {
		m[words[i].Idx] = &words[i]
	}
	return m
}

// wordNear is the word a point belongs to: on the nearest line, the word
// under it or closest to it.
func (s *Article) wordNear(x, y int) (*pageWord, bool) {
	words := s.pages[s.cur].words
	best, bd := -1, 1<<30
	for i := range words {
		if d := abs((words[i].R.Min.Y+words[i].R.Max.Y)/2 - y); d < bd {
			best, bd = i, d
		}
	}
	if best < 0 {
		return nil, false
	}
	return s.wordOnLine(words[best].R.Min.Y, x), true
}

// wordOnLine is the word under (or closest to) x on the line whose top is lineY.
func (s *Article) wordOnLine(lineY, x int) *pageWord {
	words := s.pages[s.cur].words
	wi, bx := 0, 1<<30
	for i := range words {
		w := &words[i]
		if w.R.Min.Y != lineY {
			continue
		}
		d := 0
		if x < w.R.Min.X {
			d = w.R.Min.X - x
		} else if x >= w.R.Max.X {
			d = x - w.R.Max.X + 1
		}
		if d < bx {
			wi, bx = i, d
		}
	}
	return &words[wi]
}

// inkToWords ties a freshly drawn stroke (screen points) to the text, so it
// can be redrawn in any layout. Three cases:
//   - a flat, wide stroke over the text is an underline or strike-through:
//     every point follows the word beneath it, and the line re-wraps with
//     the words;
//   - anything else is a shape (handwriting, a circle, a bracket): it stays
//     rigid, tied to one word if it is on the text, or to its line and the
//     paragraph's edge if it is in a margin;
//   - a stroke written straight after another, beside it, is part of the
//     same note and takes the same anchor.
func (s *Article) inkToWords(a *App, stroke [][3]int, box image.Rectangle) ([][6]int, inkAnchor, bool) {
	start, ok := s.wordNear(stroke[0][0], stroke[0][1])
	if !ok {
		return nil, inkAnchor{}, false
	}
	lh := max(start.R.Dy(), 1)
	box = box.Inset(8) // inkBox is padded by the brush
	out := make([][6]int, len(stroke))

	cx := (box.Min.X + box.Max.X) / 2
	l, r := s.column(a, start.Para)
	flat := box.Dy() < lh*7/10 && box.Dx() > lh*2 && cx > l && cx < r
	prev := s.lastInk
	joins := prev.lh > 0 && prev.page == s.cur && time.Since(prev.at) < 2500*time.Millisecond &&
		!box.Intersect(prev.box.Inset(-lh*2)).Empty()

	if flat && !(joins && prev.kind != 0) {
		// The whole stroke belongs to ONE line. An underline sits below its
		// text, about as near the next line as its own, so look higher.
		line, _ := s.wordNear(cx, (box.Min.Y+box.Max.Y)/2-lh*45/100)
		for i, p := range stroke {
			w := s.wordOnLine(line.R.Min.Y, p[0])
			out[i] = [6]int{w.Idx, 0, clamp((p[0]-w.R.Min.X)*1000/max(w.R.Dx(), 1), 0, 1000),
				(p[1] - w.R.Min.Y) * 1000 / max(w.R.Dy(), 1), w.R.Min.Y, p[2]}
		}
		return out, inkAnchor{word: line.Idx, kind: 0, lineY: line.R.Min.Y, lh: lh}, true
	}

	anc := inkAnchor{word: start.Idx, kind: 3, lineY: start.R.Min.Y, lh: lh}
	switch {
	case cx <= l:
		anc.kind = 1
	case cx >= r:
		anc.kind = 2
	}
	if anc.kind != 3 { // margin ink hangs off its line: tie it to the line's first word
		if w, ok := s.anchorFor(stroke[0][1]); ok {
			anc.word, anc.lineY = w.Idx, w.R.Min.Y
		}
	}
	if joins && prev.kind != 0 {
		if _, onPage := s.pageWordIndex()[prev.word]; onPage {
			anc = inkAnchor{word: prev.word, kind: prev.kind, lineY: prev.lineY, lh: prev.lh}
		}
	}
	w := s.pageWordIndex()[anc.word]
	l, r = s.column(a, w.Para)
	for i, p := range stroke {
		u := p[0] - w.R.Min.X
		switch anc.kind {
		case 1:
			u = l - p[0]
		case 2:
			u = p[0] - r
		}
		out[i] = [6]int{anc.word, anc.kind, u, (p[1] - w.R.Min.Y) * 1000 / anc.lh, anc.lineY, p[2]}
	}
	return out, anc, true
}

// inkOnPage maps a saved stroke to screen coordinates on the current page,
// as one or more polylines (an underline that now wraps comes back in
// pieces). Nothing comes back when the stroke belongs to another page.
func (s *Article) inkOnPage(a *App, mi MarginInk) [][][3]int {
	if len(mi.Pts) == 0 { // older ink: page-absolute, or tied to a line by Y only
		if !mi.Anchored {
			if mi.Page == s.cur && a.D.Turn() == 0 {
				return [][][3]int{mi.Stroke}
			}
			return nil
		}
		for _, w := range s.pages[s.cur].words {
			if w.Idx == mi.AnchorWord {
				pts := make([][3]int, len(mi.Stroke))
				for i, p := range mi.Stroke {
					pts[i] = [3]int{clamp(p[0], 4, a.W-4), p[1] + w.R.Min.Y, p[2]}
				}
				return [][][3]int{pts}
			}
		}
		return nil
	}
	idx := s.pageWordIndex()
	lh := max(mi.LH, 1)
	var segs [][][3]int
	var cur [][3]int
	flush := func() {
		if len(cur) > 1 {
			segs = append(segs, cur)
		}
		cur = nil
	}
	prevLine, prevY := 0, 0
	for _, p := range mi.Pts {
		w, ok := idx[p[0]]
		if !ok {
			flush()
			continue
		}
		dy := w.R.Dy()
		var x int
		switch p[1] {
		case 0:
			x = w.R.Min.X + p[2]*w.R.Dx()/1000
			if len(cur) > 0 && p[4] == prevLine && w.R.Min.Y != prevY {
				flush() // the words under this line have wrapped
			}
		case 1:
			l, _ := s.column(a, w.Para)
			x = l - p[2]*dy/lh
		case 2:
			_, r := s.column(a, w.Para)
			x = r + p[2]*dy/lh
		default:
			x = w.R.Min.X + p[2]*dy/lh
		}
		cur = append(cur, [3]int{x, w.R.Min.Y + p[3]*dy/1000, p[5]})
		prevLine, prevY = p[4], w.R.Min.Y
	}
	flush()
	// A note written in a wide margin may not fit a narrow one (landscape ->
	// portrait). Slide the whole stroke back onto the page rather than
	// squash it against the edge; it then overlaps the text until that
	// paragraph's margin is pushed in.
	lo, hi := 1<<30, -1<<30
	for _, seg := range segs {
		for _, p := range seg {
			lo, hi = min(lo, p[0]), max(hi, p[0])
		}
	}
	shift := 0
	if hi > a.W-8 {
		shift = a.W - 8 - hi
	} else if lo < 8 {
		shift = 8 - lo
	}
	for _, seg := range segs {
		for i := range seg {
			seg[i][0] = clamp(seg[i][0]+shift, 4, a.W-4)
		}
	}
	return segs
}

// paraSpan is the vertical extent of a paragraph's lines on the current page.
func (s *Article) paraSpan(para int) (int, int) {
	top, bot := 1<<30, 0
	for _, w := range s.pages[s.cur].words {
		if w.Para == para {
			top, bot = min(top, w.R.Min.Y), max(bot, w.R.Max.Y)
		}
	}
	return top, bot
}

// column is the horizontal extent of a paragraph's text.
func (s *Article) column(a *App, para int) (int, int) {
	sl, sr := s.shift(para)
	return s.m + sl*tabW, a.W - s.m - sr*tabW
}

// inMargin: the point is beside the text, not on it — where ink goes. With
// even margins there is no fixed gutter; any whitespace left or right of the
// nearest paragraph's column is writable, and pushing a paragraph's margin in
// is how you make more of it.
func (s *Article) inMargin(a *App, pt image.Point) bool {
	if pt.Y < s.top-20 || pt.Y > s.bottom+20 || len(s.pages[s.cur].words) == 0 {
		return false
	}
	l, r := s.column(a, s.nearestPara(pt.Y))
	return pt.X < l-6 || pt.X > r+6
}

// anchorFor picks the word a new stroke is tied to: the first word on the
// line nearest its starting point.
func (s *Article) anchorFor(y int) (pageWord, bool) {
	var best pageWord
	bestD, found := 1<<30, false
	for _, w := range s.pages[s.cur].words {
		d := abs((w.R.Min.Y+w.R.Max.Y)/2 - y)
		if d < bestD {
			best, bestD, found = w, d, true
		}
	}
	if !found {
		return best, false
	}
	for _, w := range s.pages[s.cur].words { // first word on that line
		if w.R.Min.Y == best.R.Min.Y {
			return w, true
		}
	}
	return best, true
}

// pushMargin moves one edge of the paragraph under the swipe by one tab stop.
// A swipe that starts in the left half works the left edge (right = push in,
// left = pull back); in the right half, the right edge (left = push in).
func (s *Article) pushMargin(a *App, at image.Point, dx int) {
	if len(s.pages[s.cur].words) == 0 {
		return
	}
	para := s.nearestPara(at.Y)
	sl, sr := s.shift(para)
	if at.X < a.W/2 {
		if dx > 0 {
			sl++
		} else {
			sl--
		}
	} else {
		if dx < 0 {
			sr++
		} else {
			sr--
		}
	}
	sl, sr = clamp(sl, 0, maxTabs), clamp(sr, 0, maxTabs)
	if s.textW-(sl+sr)*tabW < 380 { // keep a readable measure
		return
	}
	if l0, r0 := s.shift(para); l0 == sl && r0 == sr {
		return
	}
	a.Store.SetShift(s.def.ID, para, sl, sr)
	log.Printf("article: paragraph %d margins -> left %d, right %d tabs", para, sl, sr)
	if a.OnLayoutChange != nil {
		a.OnLayoutChange() // re-flows around the block being read
	}
	a.Render(RefreshAuto)
}

// eraseAt removes saved ink near a point (the pen's eraser end). Returns
// whether anything went.
func (s *Article) eraseAt(a *App, pt image.Point) bool {
	const reach = 30
	hit := false
	for _, mi := range a.Store.MarginForArticle(s.def.ID) {
	strokes:
		for _, pts := range s.inkOnPage(a, mi) {
			for _, p := range pts {
				if abs(p[0]-pt.X) <= reach && abs(p[1]-pt.Y) <= reach {
					a.Store.DeleteMargin(mi.ID)
					hit = true
					break strokes
				}
			}
		}
	}
	return hit
}

func (s *Article) selRange() (int, int) {
	lo, hi := s.selAnchor, s.selCur
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi
}

// refNear finds a note number within reach of pt. A raised number is a few
// pixels wide, so its target is the number grown by a fingertip, and beats
// the words around it.
func (s *Article) refNear(pt image.Point) *pageWord {
	p := s.pages[s.cur]
	var best *pageWord
	bestD := 1 << 30
	for i := range p.words {
		w := &p.words[i]
		if w.RefLen == 0 {
			continue
		}
		face := rdBody
		if w.Style == 1 {
			face = rdHeads[clamp(int(w.HL), 1, 3)]
		}
		r := []rune(w.S)
		x := w.R.Min.X + Measure(face, " ")/2 + Measure(face, string(r[:w.RefAt])) + 1
		nw := Measure(rdSup, string(r[w.RefAt:w.RefAt+w.RefLen]))
		box := image.Rect(x, w.B-face.Asc*38/100-rdSup.Asc, x+nw, w.B).Inset(-46)
		if !pt.In(box) {
			continue
		}
		cx, cy := x+nw/2, w.B-face.Asc/2
		if d := abs(pt.X-cx) + abs(pt.Y-cy); d < bestD {
			best, bestD = w, d
		}
	}
	return best
}

func (s *Article) wordAt(pt image.Point) *pageWord {
	p := s.pages[s.cur]
	for i := range p.words {
		if pt.In(p.words[i].R) {
			return &p.words[i]
		}
	}
	return nil
}

// nearestPara finds the paragraph whose laid-out words sit closest to y on
// the current page — the anchor for margin ink written beside it.
func (s *Article) nearestPara(y int) int {
	best, bestD := 0, 1<<30
	for _, w := range s.pages[s.cur].words {
		d := abs((w.R.Min.Y+w.R.Max.Y)/2 - y)
		if d < bestD {
			best, bestD = w.Para, d
		}
	}
	return best
}

// fingerHold is how long a finger rests on a word before it starts a
// highlight there.
const fingerHold = 450 * time.Millisecond

// Tick runs between touches. A finger held still on a word for a moment
// starts a highlight on it — the word inverts to say so — and from there the
// drag and the release are the pen's side-button highlight exactly — except
// that lifted on the same single word (no drag), not already highlighted, it
// opens the dictionary card for the word instead (lookup.go).
func (s *Article) Tick(a *App) {
	if s.def.Reactive != nil {
		s.rxTick(a)
	}
	defer s.selFlushNow(a, false) // the selection, as far as the touches read so far took it
	if !inkSoft {
		s.inkSettle = image.Rectangle{}
	}
	if !s.inkSettle.Empty() && s.inkCur == nil && time.Since(s.inkAt) > inkSettleAfter {
		a.D.Refresh(s.inkSettle.Intersect(a.D.Bounds()), RefreshAuto)
		s.inkSettle = image.Rectangle{}
	}
	if s.holdAt.IsZero() || time.Since(s.holdAt) < fingerHold {
		return
	}
	s.holdAt = time.Time{}
	w := s.wordAt(s.holdPt)
	if w == nil || s.btnMode != btnNone {
		return
	}
	if s.hrefOf(a, w) != nil { // a link: wait to see whether the finger moves
		s.linkHeld, s.linkWord = true, w.Idx
		return
	}
	s.inkCur, s.dragging = nil, false
	s.btnMode, s.btnAt = btnHighlight, s.holdPt
	s.fingerSel, s.selMoved = true, false
	s.selBegin(a, w.Idx)
}

// TouchCancel: the finger that was down was the hand holding the pen. A
// hold that had not yet become a selection never does; one that had is
// taken back.
func (s *Article) TouchCancel(a *App) {
	s.holdAt = time.Time{}
	s.linkHeld = false
	if s.btnMode == btnHighlight && s.fingerSel && s.selAnchor >= 0 {
		before := s.bands(s.pages[s.cur], s.shownHighlights(a))
		s.selAnchor = -1
		s.selTouched(a, before)
		s.selFlushNow(a, true)
	}
	if s.fingerSel {
		s.btnMode, s.fingerSel, s.selMoved = btnNone, false, false
	}
}

func (s *Article) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	if s.def.Reactive != nil && s.rxTouch(a, t) {
		return
	}

	// Pen side button held. Two modes, chosen by where the stroke starts:
	//   on a word        -> highlight: drag across the text and it is
	//                       highlighted on release, in the last colour used,
	//                       with no menu (tap the highlight later to change
	//                       it or add a note)
	//   beside the text  -> push the margin of the paragraph alongside, one
	//                       tab stop per sideways swipe
	if t.Button || s.btnMode != btnNone {
		switch t.Kind {
		case TouchDown:
			s.inkCur, s.dragging = nil, false
			s.btnAt = pt
			s.fingerSel, s.selMoved = false, false
			if w := s.wordAt(pt); w != nil {
				s.btnMode = btnHighlight
				s.selBegin(a, w.Idx)
			} else {
				s.btnMode = btnMargin
				s.selAnchor = -1
			}
		case TouchMove:
			if s.btnMode == btnHighlight && s.selAnchor >= 0 {
				if w := s.wordAt(pt); w != nil && w.Idx != s.selCur {
					s.selMoved = true
					s.selMove(a, w.Idx)
				}
			}
		case TouchUp:
			mode := s.btnMode
			s.btnMode = btnNone
			finger := s.fingerSel && !s.selMoved
			s.fingerSel, s.selMoved = false, false
			switch mode {
			case btnHighlight:
				if s.selAnchor >= 0 {
					lo, hi := s.selRange()
					s.selAnchor = -1
					// a button-tap (no drag) on a highlight opens that
					// highlight's menu: colour, note, remove
					if h, ok := s.highlightAt(a, lo); ok && lo == hi {
						s.openNote(a, h)
						return
					}
					// a finger held on one word and lifted there looks the
					// word up; the card's "Highlight" makes the highlight
					if finger && lo == hi {
						if w := s.pageWordIndex()[lo]; w != nil {
							s.lookupWord(a, w)
							return
						}
					}
					// The page already shows this highlight: it was drawn
					// as one while it was being made. Only what the last
					// movement left unpainted goes to the screen.
					s.selAnchor = lo
					s.selCur = hi
					before := s.bands(s.pages[s.cur], s.shownHighlights(a))
					s.selAnchor = -1
					s.commitHighlight(a, lo, hi)
					s.selTouched(a, before)
					s.selFlushNow(a, true)
				}
			case btnMargin:
				dx, dy := pt.X-s.btnAt.X, pt.Y-s.btnAt.Y
				if abs(dx) >= 70 && abs(dx) > 2*abs(dy) {
					s.pushMargin(a, s.btnAt, dx)
				}
			}
		}
		return
	}

	// Pen flipped to its eraser end: rub out margin ink it passes over, and
	// a tap on a highlight removes the highlight.
	if t.Eraser {
		s.selAnchor, s.inkCur, s.dragging = -1, nil, false
		if s.eraseAt(a, pt) {
			s.erased = true
		}
		if t.Kind == TouchUp {
			if w := s.wordAt(pt); w != nil && !s.erased {
				for _, h := range a.Store.ForArticle(s.def.ID) {
					if w.Idx >= h.Start && w.Idx <= h.End {
						a.Store.Delete(h.ID)
						s.erased = true
						break
					}
				}
			}
			if s.erased {
				s.erased = false
				a.Render(RefreshAuto)
			}
		}
		return
	}

	// No button: the pen writes — anywhere, over the text as well as beside
	// it — and a finger only taps. (Highlighting needs the side button; that
	// is what keeps a scribble across a sentence from turning into one.)
	switch t.Kind {
	case TouchDown:
		s.downAt = pt
		s.inkCur = nil
		s.holdAt = time.Time{}
		if !t.Pen && s.wordAt(pt) != nil && s.refNear(pt) == nil { // a finger resting on a word: see Tick
			s.holdAt, s.holdPt = time.Now(), pt
		}
		if t.Pen && pt.Y >= s.top-20 && pt.Y <= s.bottom+20 {
			s.nib, s.pen = Nib{}, inkPen{}
			s.inkAt = time.Now() // writing again: the settling pass waits
			p := s.nib.Point(t.X, t.Y, t.Pressure, t.T)
			s.inkCur = [][3]int{p} // not drawn until the pen moves: a pen tap must leave the page clean
			s.inkLast = [2]int{t.X, t.Y}
			s.inkBox = image.Rect(t.X, t.Y, t.X+1, t.Y+1)
		}

	case TouchMove:
		if s.linkHeld { // held on a link, now sliding: that is a highlight after all
			if w := s.wordAt(pt); w != nil && w.Idx != s.linkWord {
				s.linkHeld = false
				s.inkCur, s.dragging = nil, false
				s.btnMode, s.btnAt = btnHighlight, s.holdPt
				s.fingerSel = true
				s.selBegin(a, s.linkWord)
				s.selMoved = true
				s.selMove(a, w.Idx)
			}
			return
		}
		if !s.holdAt.IsZero() && abs(pt.X-s.holdPt.X)+abs(pt.Y-s.holdPt.Y) > 28 {
			s.holdAt = time.Time{} // it is travelling: a swipe, not a hold
		}
		if s.inkCur == nil {
			return
		}
		x := clamp(t.X, 6, a.W-6)
		y := clamp(t.Y, s.top, s.bottom)
		if abs(x-s.inkLast[0])+abs(y-s.inkLast[1]) < 3 {
			return // jitter filter
		}
		if s.pen.n == 0 { // the stroke's first point, held back at pen-down
			f := s.inkCur[0]
			s.inkDirty = s.inkDirty.Union(s.pen.add(a.D.Canvas(), float64(f[0]), float64(f[1]), inkW(f[2]), a.D.Bounds()))
		}
		p := s.nib.Point(x, y, t.Pressure, t.T)
		s.inkDirty = s.inkDirty.Union(s.pen.add(a.D.Canvas(), float64(x), float64(y), inkW(p[2]), a.D.Bounds()))
		s.inkBox = s.inkBox.Union(image.Rect(s.inkLast[0], s.inkLast[1], x, y).Canon().Inset(-8))
		if time.Since(s.inkFlush) >= inkFlushEvery {
			a.D.Refresh(s.inkDirty, RefreshPen)
			s.inkDirty = image.Rectangle{}
			s.inkFlush = time.Now()
		}
		s.inkCur = append(s.inkCur, p)
		s.inkLast = [2]int{x, y}

	case TouchUp:
		s.holdAt = time.Time{}
		s.linkHeld = false // a hold on a link let go where it began: a tap
		stroke := s.inkCur
		s.inkCur = nil
		// A real stroke travels; anything smaller was a tap with the pen —
		// unless it comes straight after ink and right beside it: then it is
		// the dot on an i or a full stop, and part of what is being written.
		prev := s.lastInk
		dot := stroke != nil && prev.lh > 0 && prev.page == s.cur && time.Since(prev.at) < 2500*time.Millisecond &&
			!s.inkBox.Inset(-8).Intersect(prev.box.Inset(-prev.lh*2)).Empty()
		if (len(stroke) > 1 && s.inkBox.Dx()+s.inkBox.Dy() > 40) || dot {
			// the line trails the pen by half a step: bring it up (a single
			// point becomes a dot)
			if s.pen.n == 0 {
				f := stroke[0]
				s.inkDirty = s.inkDirty.Union(s.pen.add(a.D.Canvas(), float64(f[0]), float64(f[1]), inkW(f[2]), a.D.Bounds()))
			}
			s.inkDirty = s.inkDirty.Union(s.pen.end(a.D.Canvas(), a.D.Bounds()))
			s.inkBox = s.inkBox.Union(s.inkDirty)
			mi := MarginInk{Article: s.def.ID, Page: s.cur,
				Para: s.nearestPara(stroke[0][1]), Stroke: stroke}
			// tie the stroke to the words it sits on or beside, so it
			// follows the text through any re-layout (rotation included)
			if pts, anc, ok := s.inkToWords(a, stroke, s.inkBox); ok {
				mi.Pts, mi.LH, mi.Stroke = pts, anc.lh, nil
				mi.AnchorWord = anc.word
				if w := s.pageWordIndex()[anc.word]; w != nil {
					mi.Para = w.Para
				}
				anc.at, anc.box, anc.page = time.Now(), s.inkBox, s.cur
				s.lastInk = anc
			}
			a.Store.AddMargin(mi)
			if !s.inkDirty.Empty() {
				a.D.Refresh(s.inkDirty, RefreshPen)
				s.inkDirty = image.Rectangle{}
			}
			// The settling pass (the fast waveform is black and white; the
			// line's soft edge needs the grey one) waits until the pen has
			// stopped: sent now it would hold up the next stroke, which
			// lands right beside this one. See Tick.
			s.inkSettle = s.inkSettle.Union(s.inkBox.Inset(-12))
			s.inkAt = time.Now()
			return
		}
		if len(stroke) > 1 { // a dot of ink from a pen tap: clean it off
			s.inkDirty = image.Rectangle{}
			a.Render(RefreshAuto)
		}
		if !s.retBtn.Empty() && pt.In(s.retBtn.Inset(-14)) && a.OnReturn != nil {
			a.OnReturn()
			return
		}
		if pt.Y >= s.bottom+8 { // the footer
			s.footTap(a, pt)
			return
		}
		// a tap on a picture opens it as large as the screen allows
		for _, f := range s.pages[s.cur].figs {
			if f.Path != "" && pt.In(f.R) {
				showFigure(a, f.Path)
				return
			}
		}
		// a note number, generously: a fingertip is wider than it
		if w := s.refNear(pt); w != nil {
			showFootnote(a, s, w)
			return
		}
		// a tap (finger or pen) anywhere on a highlight opens the note for
		// that whole highlight — new or existing. Its colour menu is a tap
		// with the side button held.
		if w := s.wordAt(pt); w != nil {
			if h, ok := s.highlightAt(a, w.Idx); ok {
				s.openNote(a, h)
				return
			}
			// a note's own number, at the back: to where the text refers to it
			if src, sw, ok := s.noteSource(w.Para); ok && a.OnGotoBlock != nil {
				if w.Idx == s.paraFirstWord(w.Para) {
					if a.ReturnPage != nil && a.ReturnPage() > 0 && a.OnReturn != nil {
						if s.pageForWord(s.paraFirstWord(src)+sw, src)+1 == a.ReturnPage() {
							a.OnReturn() // the very page that was left: that ends the excursion
							return
						}
					}
					a.OnGotoBlock(src)
					return
				}
			}
			if w.RefLen > 0 { // a word carrying a note number: show the note
				showFootnote(a, s, w)
				return
			}
			if n, ok := s.agentNoteAt(w.Idx); ok { // a passage an agent wrote about
				showAgentNote(a, n)
				return
			}
			if l := s.hrefOf(a, w); l != nil { // a hyperlink: look at the page
				a.OnLink(*l, runeSlice(s.def.Paras[w.Para], l.S, l.S+l.N))
				return
			}
			// a passage quoted from another document (a brief's highlights):
			// to that place, to look, not to read on
			if l, ok := s.def.Links[w.Para]; ok && a.OnPeek != nil {
				a.OnPeek(l)
				return
			}
		}
		// no edge-tap page turns: paging belongs to the physical buttons
	}
}

// hrefOf is the hyperlink a word is part of, when there is one to follow.
func (s *Article) hrefOf(a *App, w *pageWord) *libLink {
	if w == nil || w.Href <= 0 || a.OnLink == nil {
		return nil
	}
	if ls := s.def.Hrefs[w.Para]; w.Href <= len(ls) {
		return &ls[w.Href-1]
	}
	return nil
}

// imageSize reads a figure's pixel size without decoding it.
func imageSize(path string) (int, int) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// figure returns a placed image scaled to its box, decoding on first use. A
// handful are kept: paging back and forth must not re-decode every time.
func (s *Article) figure(f figPlace) *image.RGBA {
	if img, ok := s.imgCache[f.Path]; ok {
		return img
	}
	src := loadFigure(f.Path)
	if src == nil {
		return nil
	}
	dst := scaleFigure(src, f.R.Dx(), f.R.Dy())
	if len(s.imgCache) >= 6 {
		s.imgCache = map[string]*image.RGBA{}
	}
	s.imgCache[f.Path] = dst
	return dst
}

// shownHighlights is what the page shows as highlighted: the saved
// highlights, with the selection in progress folded in exactly as
// commitHighlight will fold it — in the last colour used, swallowing any
// highlight it touches — so that committing changes nothing on the screen.
func (s *Article) shownHighlights(a *App) []Highlight {
	hls := a.Store.ForArticle(s.def.ID)
	if s.selAnchor < 0 {
		return hls
	}
	lo, hi := s.selRange()
	sel := Highlight{Article: s.def.ID, Color: hlPalette[lastHlColor].Name}
	rest := append([]Highlight(nil), hls...)
	for again := true; again; {
		again = false
		for i, h := range rest {
			if h.Start <= hi+1 && h.End >= lo-1 {
				lo, hi = min(lo, h.Start), max(hi, h.End)
				if sel.Note == nil {
					sel.Note = h.Note
				}
				rest = append(rest[:i], rest[i+1:]...)
				again = true
				break
			}
		}
	}
	sel.Start, sel.End = lo, hi
	return append(rest, sel)
}

// bands are the marker strokes for a page: one per line of each coloured
// highlight, seeded by the line (marker.go).
func (s *Article) bands(p page, hls []Highlight) []hlBand {
	lineFirst := map[int]int{} // top of a line -> its first word
	for _, w := range p.words {
		if _, ok := lineFirst[w.R.Min.Y]; !ok {
			lineFirst[w.R.Min.Y] = w.Idx
		}
	}
	var out []hlBand
	for _, h := range hls {
		if h.Color == "" {
			continue
		}
		col := hlColorByName(h.Color)
		var band image.Rectangle
		flush := func() {
			if !band.Empty() {
				out = append(out, hlBand{R: band, Seed: markerSeed(s.def.ID, lineFirst[band.Min.Y]), Col: col})
			}
			band = image.Rectangle{}
		}
		for _, w := range p.words {
			if w.Idx < h.Start || w.Idx > h.End {
				continue
			}
			if !band.Empty() && w.R.Min.Y != band.Min.Y { // wrapped to a new line
				flush()
			}
			band = band.Union(w.R)
		}
		flush()
	}
	return out
}

// selFlushGap is the least time between two repaints of a growing
// selection. The strokes are colour, which only the grey waveform can show:
// slower than the black-and-white one, so they are batched.
const selFlushGap = 130 * time.Millisecond

// selBegin starts a selection on one word; selMove takes it to another.
// Either way the page is redrawn with the selection as its highlight and
// only what changed is sent to the screen.
func (s *Article) selBegin(a *App, idx int) {
	before := s.bands(s.pages[s.cur], s.shownHighlights(a))
	s.selAnchor, s.selCur = idx, idx
	s.selTouched(a, before)
}

func (s *Article) selMove(a *App, idx int) {
	before := s.bands(s.pages[s.cur], s.shownHighlights(a))
	s.selCur = idx
	s.selTouched(a, before)
}

// selTouched notes what a change to the selection has to repaint.
//
// The repaint itself is not done here but in Tick, once every touch that is
// waiting has been read. Repainting a page takes longer than the pen takes to
// cross a word, so a repaint per word falls behind and then replays the
// stroke line by line; painted between batches of input, the selection goes
// straight to where the pen is now.
func (s *Article) selTouched(a *App, before []hlBand) {
	after := s.bands(s.pages[s.cur], s.shownHighlights(a))
	s.selDirty = s.selDirty.Union(bandsDiffer(before, after))
}

// selFlushNow repaints what the selection has changed since the last time,
// if it is time to (or regardless, with force: the gesture has ended).
func (s *Article) selFlushNow(a *App, force bool) {
	if s.selDirty.Empty() || (!force && time.Since(s.selFlush) < selFlushGap) {
		return
	}
	r := s.selDirty.Intersect(a.D.Bounds())
	s.selDirty = image.Rectangle{}
	s.selFlush = time.Now()
	FillRect(a.D.Canvas(), a.D.Bounds(), 255)
	s.Render(a)
	s.drawFoot(a)
	a.D.Refresh(r, RefreshGC16Part)
}

// commitHighlight saves words lo..hi as a highlight in the last colour used.
// A highlight made in two passes is one highlight: anything this one touches
// or overlaps is folded into it (its note comes along). The caller redraws.
func (s *Article) commitHighlight(a *App, lo, hi int) {
	if s.def.Web != "" { // a page being looked at is not in the library: nothing to mark up
		return
	}
	var note *Note
	for again := true; again; {
		again = false
		for _, h := range a.Store.ForArticle(s.def.ID) {
			if h.Start <= hi+1 && h.End >= lo-1 {
				lo, hi = min(lo, h.Start), max(hi, h.End)
				if note == nil {
					note = h.Note
				}
				a.Store.Delete(h.ID)
				again = true
			}
		}
	}
	a.Store.Add(Highlight{Article: s.def.ID, Start: lo, End: hi,
		Text: s.selectedText(lo, hi), Color: hlPalette[lastHlColor].Name, Note: note})
}

func (s *Article) selectedText(lo, hi int) string {
	var parts []string
	for _, p := range s.pages {
		for _, w := range p.words {
			if w.Idx >= lo && w.Idx <= hi {
				parts = append(parts, w.S)
			}
		}
	}
	return strings.Join(parts, " ")
}

// ------------------------------------------------------- highlight popover

// hlPalette is the 5-colour highlight palette (light tints keep black text
// readable on the Kaleido panel).
var hlPalette = []struct {
	Name string
	C    color.RGBA
}{
	{"yellow", color.RGBA{255, 232, 110, 255}},
	{"green", color.RGBA{170, 230, 150, 255}},
	{"blue", color.RGBA{150, 205, 245, 255}},
	{"pink", color.RGBA{248, 175, 205, 255}},
	{"orange", color.RGBA{250, 195, 130, 255}},
}

// lastHlColor remembers the most recently chosen colour across selections.
var lastHlColor = 0

func hlColorByName(n string) color.RGBA {
	for _, e := range hlPalette {
		if e.Name == n {
			return e.C
		}
	}
	return hlPalette[0].C
}

// hlPopover floats near the selection: pick a colour, then save as a plain
// highlight or attach a note (pen first, switchable to keyboard).
type hlPopover struct {
	art      *Article
	lo, hi   int
	rect     image.Rectangle
	swatches []image.Rectangle
	btns     []*Button
	save     func(colorName string, note *Note)
}

// showSelectionActions opens the colour / note menu for a word range. With
// edit set it changes that existing highlight instead of creating one.
func (s *Article) showSelectionActions(a *App, lo, hi int, edit *Highlight) {
	// bounding box of the selection on the current page
	var selR image.Rectangle
	for _, w := range s.pages[s.cur].words {
		if w.Idx >= lo && w.Idx <= hi {
			selR = selR.Union(w.R)
		}
	}
	const pw, ph = 640, 262
	px := clamp(selR.Min.X+selR.Dx()/2-pw/2, 20, a.W-20-pw)
	py := selR.Max.Y + 16
	if py+ph > s.bottom {
		py = selR.Min.Y - ph - 16
	}
	if py < StatusBarH+10 {
		py = StatusBarH + 10
	}
	m := &hlPopover{art: s, lo: lo, hi: hi, rect: image.Rect(px, py, px+pw, py+ph)}

	m.save = func(colorName string, note *Note) {
		if edit != nil {
			h := *edit
			if colorName != "" {
				h.Color = colorName
			}
			if note != nil {
				h.Note = note
			}
			a.Store.Update(h)
		} else {
			a.Store.Add(Highlight{
				Article: s.def.ID, Start: lo, End: hi,
				Text:  s.selectedText(lo, hi),
				Color: colorName,
				Note:  note,
			})
		}
		s.selAnchor = -1
		a.CloseModal()
	}
	const sw = 92
	for i := range hlPalette {
		x := px + 28 + i*(sw+28)
		m.swatches = append(m.swatches, image.Rect(x, py+24, x+sw, py+24+sw))
	}
	by := py + 24 + sw + 24
	m.btns = []*Button{
		{R: image.Rect(px+28, by, px+28+300, by+90), Label: "+ note", Bold: true, Fill: true, OnTap: func() {
			pen := NewPenPad(a, "Pen note", nil, func() {
				// switch to keyboard
				a.ShowModal(NewKeyboard(a, "Typed note", func(text string) {
					if text == "" {
						s.selAnchor = -1
						a.Render(RefreshAuto)
						return
					}
					m.save("", &Note{Type: "text", Text: text})
				}))
			}, nil, func(strokes [][][3]int) {
				if strokes == nil {
					s.selAnchor = -1
					a.Render(RefreshAuto)
					return
				}
				m.save("", &Note{Type: "pen", Strokes: strokes})
			})
			a.ShowModal(pen)
		}},
		{R: image.Rect(px+pw-28-90, by, px+pw-28, by+90), Label: "x", OnTap: func() {
			s.selAnchor = -1
			a.CloseModal()
		}},
	}
	if edit != nil {
		id := edit.ID
		m.btns = append(m.btns, &Button{R: image.Rect(px+28+300+16, by, px+pw-28-90-16, by+90), Label: "remove", OnTap: func() {
			a.Store.Delete(id)
			s.selAnchor = -1
			a.CloseModal()
		}})
	}
	log.Printf("ui: highlight popover at %v", m.rect)
	a.ShowModal(m)
}

func (m *hlPopover) Rect() image.Rectangle { return m.rect }

func (m *hlPopover) Render(a *App) {
	c := a.D.Canvas()
	FillRect(c, m.rect.Inset(-4), 255)
	StrokeRect(c, m.rect, 4, 0)
	DrawStringTop(c, Small, "tap a colour to highlight", m.rect.Min.X+28, m.rect.Max.Y-118, 100)
	for i, r := range m.swatches {
		FillRGB(c, r, hlPalette[i].C)
		StrokeRect(c, r, 2, 0)
		if i == lastHlColor {
			StrokeRect(c, r.Inset(-8), 5, 0)
		}
	}
	for _, b := range m.btns {
		b.Draw(c)
	}
}

func (m *hlPopover) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	for i, r := range m.swatches {
		if pt.In(r.Inset(-8)) {
			lastHlColor = i
			log.Printf("ui: highlight saved in %s", hlPalette[i].Name)
			m.save(hlPalette[i].Name, nil)
			return
		}
	}
	if hitButtons(a, t, m.btns) {
		return
	}
	if !pt.In(m.rect) {
		m.art.selAnchor = -1
		a.CloseModal()
	}
}

// openNoteEditor opens the pen pad (or keyboard for typed notes) directly on
// an existing highlight, pre-filled with its note, with Del to remove it.
func (s *Article) openNoteEditor(a *App, h Highlight) {
	title := h.Text
	if len(title) > 42 {
		title = title[:39] + "…"
	}
	title = "“" + title + "”"

	var initial [][][3]int
	initText := ""
	if h.Note != nil {
		if h.Note.Type == "pen" {
			initial = h.Note.Strokes
		} else {
			initText = h.Note.Text
		}
	}
	del := func() {
		a.Store.Delete(h.ID)
		a.CloseModal()
	}
	saveText := func(text string) {
		if text == "" {
			a.Render(RefreshAuto)
			return
		}
		h.Note = &Note{Type: "text", Text: text}
		a.Store.Update(h)
	}
	openKb := func() {
		kb := NewKeyboard(a, title, saveText)
		kb.Text = initText
		a.ShowModal(kb)
	}
	openPen := func() {
		pen := NewPenPad(a, title, initial, openKb, del, func(strokes [][][3]int) {
			if strokes == nil {
				a.Render(RefreshAuto)
				return
			}
			if len(strokes) == 0 {
				h.Note = nil
			} else {
				h.Note = &Note{Type: "pen", Strokes: strokes}
			}
			a.Store.Update(h)
		})
		a.ShowModal(pen)
	}
	if (h.Note != nil && h.Note.Type == "text") || (h.Note == nil && keyboardConnected()) {
		openKb()
	} else {
		openPen()
	}
}
