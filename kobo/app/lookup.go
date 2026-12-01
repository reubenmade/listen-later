package main

import (
	"errors"
	"image"
	"log"
	"strings"
	"unicode"
)

// LookupCard is the dictionary card: a word (or a short phrase) with its
// definitions from the offline dictionaries (dict.go), and Wikipedia's
// summary of it a tap away (wiki.go). Opened by a finger held on a single
// word in the reader — with "Highlight" to make the highlight that hold used
// to make at once — or from a highlight's note view ("look up").
//
// It is paged, never scrolled: prev/next move a page at a time.
type LookupCard struct {
	art     *Article // the reader it was opened over (nil from a note)
	idx     int      // the word, when art is set
	query   string   // what was looked up, cleaned of punctuation
	entries []DictEntry
	matched string // the form that matched ("ran" may match as "run")
	ndicts  int

	rect      image.Rectangle
	atTop     bool   // the card sits at the top (the word is in the lower half)
	highlight bool   // offer "Highlight"
	onClose   func() // where closing goes (default: back to the page)
	btns      []*Button

	showWiki bool
	wiki     *wikiState
	page     [2]int // current page: dictionary, Wikipedia
	pages    int    // pages in the view being shown (at the last draw)
}

type wikiState struct {
	loading bool
	sum     WikiSummary
	err     error
}

type cardLine struct {
	text  string
	face  *Face
	x     int // indent from the text's left edge
	gap   int // space above
	head  bool
	group int // lines kept together on a page when they fit
}

func newLookupCard(a *App, query string) *LookupCard {
	m := &LookupCard{query: cleanQuery(query)}
	d := dictionaries(dictDir(a))
	m.ndicts = d.Count()
	m.entries, m.matched = d.Lookup(m.query)
	log.Printf("lookup: %q -> %d entries (as %q, %d dictionaries)", m.query, len(m.entries), m.matched, m.ndicts)
	h := a.H * 50 / 100
	m.rect = image.Rect(0, a.H-h, a.W, a.H)
	return m
}

// lookupWord opens the card for one word of the page, which stays inverted
// above or below it.
func (s *Article) lookupWord(a *App, w *pageWord) {
	m := newLookupCard(a, w.S)
	m.art, m.idx, m.highlight = s, w.Idx, true
	if (w.R.Min.Y+w.R.Max.Y)/2 > a.H/2 {
		m.atTop = true
		m.rect = image.Rect(0, 0, a.W, m.rect.Dy())
	}
	s.selAnchor, s.selCur = w.Idx, w.Idx // kept inverted while the card is up
	a.ShowModal(m)
}

func (m *LookupCard) Rect() image.Rectangle { return m.rect }

func (m *LookupCard) title() string {
	if len(m.entries) > 0 {
		return m.entries[0].Head
	}
	return m.query
}

func (m *LookupCard) close(a *App) {
	if m.art != nil {
		m.art.selAnchor = -1
	}
	if m.onClose != nil {
		m.onClose()
		return
	}
	a.CloseModal()
}

func (m *LookupCard) repaint(a *App) {
	m.Render(a)
	a.D.Refresh(m.rect, RefreshAuto)
}

const lookupBtnH = 84

// body is where the definitions go.
func (m *LookupCard) body() image.Rectangle {
	r := m.rect
	return image.Rect(r.Min.X+ccM, r.Min.Y+152, r.Max.X-ccM, r.Max.Y-lookupBtnH-44)
}

// lines lays out the view being shown, a line per entry, at width w.
func (m *LookupCard) lines(w int) []cardLine {
	var out []cardLine
	hang := Measure(Body, "00. ")
	grp, join := 0, false
	add := func(text string, f *Face, x, gap int, head bool) {
		// a sense and what hangs under it, or a heading and what follows it,
		// is one group: kept on one page when it fits
		if x == 0 && !join {
			grp++
		}
		join = head
		first := true
		for _, l := range wrapLines(*f, text, w-x) {
			out = append(out, cardLine{text: l, face: f, x: x, gap: gap, head: head, group: grp})
			if first && !head && numbered(text) {
				x += hang // the rest hangs under the number
			}
			first, gap = false, 0
		}
	}
	if m.showWiki {
		st := m.wiki
		switch {
		case st == nil || st.loading:
			add("Looking on Wikipedia… (Wi-Fi takes a few seconds)", &BodyIt, 0, 0, false)
		case errors.Is(st.err, errWikiNone):
			add("Wikipedia has no article for “"+m.query+"”.", &Body, 0, 0, false)
		case st.err != nil:
			add("Couldn’t reach Wikipedia: "+st.err.Error(), &Body, 0, 0, false)
		default:
			add(st.sum.Title, &Bold, 0, 0, true)
			if st.sum.Description != "" {
				add(st.sum.Description, &BodyIt, 0, 0, false)
			}
			for i, p := range strings.Split(st.sum.Extract, "\n") {
				gap := 10
				if i == 0 {
					gap = 22
				}
				if strings.TrimSpace(p) != "" {
					add(p, &Body, 0, gap, false)
				}
			}
		}
		return out
	}
	if len(m.entries) == 0 {
		msg := "No entry for “" + m.query + "”."
		if m.ndicts == 0 {
			msg = "No dictionary on this device yet (it goes in the app’s dict folder)."
		}
		add(msg, &Body, 0, 0, false)
		return out
	}
	for i, e := range m.entries {
		if i > 0 {
			add(e.Head, &H2, 0, 30, true)
		}
		for _, p := range e.Paras {
			switch {
			case p.Style == dictHead:
				gap := 18
				if len(out) == 0 {
					gap = 0
				}
				add(p.Text, &Bold, 0, gap, true)
			case p.Style == dictAux:
				x := 0
				if p.Indent {
					x = hang
				}
				add(p.Text, &BodyIt, x, 0, false)
			default:
				x := 0
				if p.Indent {
					x = hang
				}
				add(p.Text, &Body, x, 6, false)
			}
		}
	}
	return out
}

// numbered: "3. …" or "• …", whose wrapped lines hang under the text.
func numbered(s string) bool {
	if strings.HasPrefix(s, "• ") {
		return true
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && strings.HasPrefix(s[i:], ". ")
}

// paginateLines splits lines into pages that fit h. A group (a sense with
// its examples, a heading with what follows it) starts a new page rather
// than break, unless it is too tall for any page.
func paginateLines(ls []cardLine, h int) [][]cardLine {
	var pages [][]cardLine
	var cur []cardLine
	y := 0
	for i, l := range ls {
		lh := l.face.Line + l.gap
		brk := y+lh > h
		if len(cur) > 0 && !brk && l.group != cur[len(cur)-1].group {
			gh := lh
			for j := i + 1; j < len(ls) && ls[j].group == l.group; j++ {
				gh += ls[j].face.Line + ls[j].gap
			}
			brk = y+gh > h && gh-l.gap <= h
		}
		if len(cur) > 0 && brk {
			pages = append(pages, cur)
			cur, y = nil, 0
			lh = l.face.Line // no gap at the top of a page
		}
		cur = append(cur, l)
		y += lh
	}
	if len(cur) > 0 {
		pages = append(pages, cur)
	}
	return pages
}

func (m *LookupCard) Render(a *App) {
	c := a.D.Canvas()
	r := m.rect
	FillRect(c, r, 255)
	if m.atTop {
		HLine(c, 0, a.W, r.Max.Y-5, 5, 0)
	} else {
		HLine(c, 0, a.W, r.Min.Y, 5, 0)
	}
	x := r.Min.X + ccM
	y := r.Min.Y + 26
	DrawStringTop(c, H1, fitText(H1, m.title(), a.W-2*ccM-200), x, y, 0)
	sub := "Dictionary"
	if m.showWiki {
		sub = "Wikipedia"
	} else if len(m.entries) > 0 && !strings.EqualFold(m.query, m.title()) {
		sub = "Dictionary · for “" + m.query + "”"
	}
	DrawStringTop(c, Small, fitText(Small, sub, a.W-2*ccM-200), x, y+H1.Line+2, 90)
	HLine(c, x, r.Max.X-ccM, r.Min.Y+136, 1, 150)

	// the definitions, a page of them
	b := m.body()
	pages := paginateLines(m.lines(b.Dx()), b.Dy())
	m.pages = max(len(pages), 1)
	pg := &m.page[0]
	if m.showWiki {
		pg = &m.page[1]
	}
	*pg = clamp(*pg, 0, m.pages-1)
	ly := b.Min.Y
	if len(pages) > 0 {
		for i, l := range pages[*pg] {
			if i > 0 {
				ly += l.gap
			}
			DrawStringTop(c, *l.face, l.text, b.Min.X+l.x, ly, 0)
			ly += l.face.Line
		}
	}

	// buttons: close at the top; along the bottom, the ways on
	m.btns = []*Button{{R: image.Rect(r.Max.X-ccM-170, r.Min.Y+22, r.Max.X-ccM, r.Min.Y+92), Label: "close",
		OnTap: func() { m.close(a) }}}
	by := r.Max.Y - lookupBtnH - 26
	bx := r.Min.X + ccM
	if m.highlight {
		m.btns = append(m.btns, &Button{R: image.Rect(bx, by, bx+250, by+lookupBtnH), Label: "Highlight", Bold: true, Fill: true,
			OnTap: func() { m.makeHighlight(a) }})
		bx += 250 + 20
	}
	if m.showWiki {
		m.btns = append(m.btns, &Button{R: image.Rect(bx, by, bx+250, by+lookupBtnH), Label: "Dictionary",
			OnTap: func() { m.showWiki = false; m.repaint(a) }})
	} else {
		m.btns = append(m.btns, &Button{R: image.Rect(bx, by, bx+250, by+lookupBtnH), Label: "Wikipedia",
			OnTap: func() { m.openWiki(a) }})
	}
	if m.pages > 1 {
		rx := r.Max.X - ccM
		next := &Button{R: image.Rect(rx-130, by, rx, by+lookupBtnH), Label: "next"}
		prev := &Button{R: image.Rect(rx-130-16-130, by, rx-130-16, by+lookupBtnH), Label: "prev"}
		if *pg < m.pages-1 {
			next.OnTap = func() { *pg++; m.repaint(a) }
		}
		if *pg > 0 {
			prev.OnTap = func() { *pg--; m.repaint(a) }
		}
		m.btns = append(m.btns, prev, next)
		lbl := itoa(*pg+1) + " / " + itoa(m.pages)
		DrawStringTop(c, Small, lbl, prev.R.Min.X-24-Measure(Small, lbl), by+(lookupBtnH-Small.Line)/2+4, 60)
	}
	for _, bt := range m.btns {
		bt.Draw(c)
		if bt.OnTap == nil { // a page arrow with nowhere to go: greyed
			StrokeRect(c, bt.R, 3, 190)
			FillRect(c, bt.R.Inset(3), 255)
			tw := Measure(Body, bt.Label)
			DrawString(c, Body, bt.Label, bt.R.Min.X+(bt.R.Dx()-tw)/2, bt.R.Min.Y+(bt.R.Dy()+Body.Asc)/2-4, 170)
		}
	}
}

func (m *LookupCard) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	if !image.Pt(t.X, t.Y).In(m.rect) {
		m.close(a)
		return
	}
	hitButtons(a, t, m.btns)
}

// makeHighlight: what the finger hold used to do at once — the word,
// highlighted in the last colour used, merged with any highlight it touches.
func (m *LookupCard) makeHighlight(a *App) {
	s := m.art
	if s == nil {
		return
	}
	s.selAnchor = -1
	s.commitHighlight(a, m.idx, m.idx)
	a.CloseModal()
}

// openWiki shows the Wikipedia view, fetching it the first time (and again
// after a failure). The radio is normally off: it is raised for the fetch,
// off the UI thread, and the Wi-Fi policy drops it again afterwards.
func (m *LookupCard) openWiki(a *App) {
	m.showWiki = true
	if m.wiki == nil || (!m.wiki.loading && m.wiki.err != nil && !errors.Is(m.wiki.err, errWikiNone)) {
		st := &wikiState{loading: true}
		m.wiki = st
		m.page[1] = 0
		q := m.query
		if len(m.entries) > 0 && strings.EqualFold(m.entries[0].Head, q) {
			q = m.entries[0].Head // the dictionary's casing ("Paris")
		}
		wifiTouch() // the policy must not drop the radio under the fetch
		go func() {
			if !WifiUp() && wifiBusy.CompareAndSwap(false, true) {
				SetWifi(true)
				wifiBusy.Store(false)
				a.Async <- wifiTouch
			}
			sum, err := wikiFetch(q)
			if err != nil {
				log.Printf("lookup: wikipedia %q: %v", q, err)
			}
			a.Async <- func() {
				wifiTouch()
				st.loading, st.sum, st.err = false, sum, err
				if a.modal == m && m.showWiki && m.wiki == st {
					m.repaint(a)
				}
			}
		}()
	}
	m.repaint(a)
}

// lookupable: a highlight short enough to look up (one to five words).
func lookupable(text string) bool {
	n := 0
	for _, w := range strings.Fields(text) {
		if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			n++
		}
	}
	return n >= 1 && n <= 5
}
