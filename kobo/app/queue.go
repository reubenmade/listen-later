package main

import (
	"encoding/json"
	"fmt"
	"image"
	"regexp"
	"sort"
	"strings"
)

// The reading queue: a desk (what is open, what is next, ways in), the same
// library grouped four ways (length, type, topic, source), and a plain list.
// One line of title and one figure per document; no ornament.

// coverHit is a tappable region on the desk.
type coverHit struct {
	R   image.Rectangle
	Act func()
}

// indexHit is a tappable document row on a list page.
type indexHit struct {
	R   image.Rectangle
	Art int
}

// indexChip is a tappable filter word on a list page.
type indexChip struct {
	R   image.Rectangle
	Set func()
}

var indexChips []indexChip

// suggestion is something the agent picked to read next (from the last sync).
type suggestion struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

var suggested []suggestion

// curatorData is the server curator's last look over the library: threads
// (ordered reading lists on one subject), documents it would drop, a note.
type curatorData struct {
	Threads []curatorThread `json:"threads"`
	Prune   []suggestion    `json:"prune"`
	Note    string          `json:"note"`
	Updated string          `json:"updated_at"`
}

type curatorThread struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Summary string   `json:"summary"`
	IDs     []string `json:"ids"`
}

var (
	curation     curatorData
	curationPath string
)

func (c *curatorData) thread(name string) *curatorThread {
	for i := range c.Threads {
		if c.Threads[i].Name == name {
			return &c.Threads[i]
		}
	}
	return nil
}

// pruneList: the drop proposals that still apply (the document is here and
// has not been dealt with).
func pruneList(store *Store) []suggestion {
	var out []suggestion
	for _, p := range curation.Prune {
		for i := range articles {
			if articles[i].ID == p.ID {
				if st, _ := statusOf(store, p.ID); st != "done" {
					out = append(out, p)
				}
				break
			}
		}
	}
	return out
}

// pruneDone removes a proposal once the reader has answered it.
func pruneDone(id string) {
	var keep []suggestion
	for _, p := range curation.Prune {
		if p.ID != id {
			keep = append(keep, p)
		}
	}
	curation.Prune = keep
	if curationPath != "" {
		if data, err := json.Marshal(curation); err == nil {
			writeFileAtomic(curationPath, data)
		}
	}
}

const (
	qM      = 56  // side margin of the queue screens
	qRowH   = 118 // a document row
	qHeadH  = 176 // title + filter line above a list
	qGroupH = 124 // a group row
)

// ---- grouping

var groupModes = []struct{ ID, Label, Title string }{
	{"length", "By length", "By length"},
	{"type", "By type", "By type"},
	{"topic", "Threads", "Threads"},
	{"source", "By source", "By source"},
}

func modeTitle(id string) string {
	for _, m := range groupModes {
		if m.ID == id {
			return m.Title
		}
	}
	return "Everything"
}

var lengthGroups = []string{"Under 10 min", "10 to 30 min", "Over 30 min", "Books"}

var docTypeNames = map[string]string{
	"essay": "Essays", "news": "News", "research_paper": "Papers", "report": "Reports", "book": "Books",
	"tutorial": "Tutorials", "reference": "Reference", "transcript": "Transcripts",
	"correspondence": "Email and letters", "other": "Other",
}

// groupsOf says which groups a document belongs to under a grouping.
func groupsOf(mode string, d *ArticleDef) []string {
	book := d.Kind == "book"
	switch mode {
	case "length":
		switch {
		case book:
			return []string{"Books"}
		case d.Mins < 10:
			return []string{"Under 10 min"}
		case d.Mins <= 30:
			return []string{"10 to 30 min"}
		}
		return []string{"Over 30 min"}
	case "type":
		if book {
			return []string{"Books"}
		}
		if n, ok := docTypeNames[d.DocType]; ok {
			return []string{n}
		}
		return []string{"Not catalogued yet"}
	case "topic":
		if len(curation.Threads) > 0 { // the curator has grouped the library
			if len(d.Threads) == 0 {
				return []string{"Not in a thread"}
			}
			return d.Threads
		}
		if len(d.Topics) == 0 {
			return []string{"No topic yet"}
		}
		// The catalogue's tags are free text: most are used once. Only a tag
		// shared by two or more documents makes a group; the rest of a
		// document's tags would each be a group of one.
		var shared []string
		counts := topicCounts()
		for _, t := range d.Topics {
			if counts[t] > 1 {
				shared = append(shared, t)
			}
		}
		if len(shared) == 0 {
			return []string{"One-off topics"}
		}
		return shared
	case "source":
		switch {
		case book:
			return []string{"Books"}
		case d.Source != "":
			return []string{d.Source}
		}
		return []string{"Email and uploads"}
	}
	return nil
}

type queueGroup struct {
	Key    string
	N      int
	Mins   int
	Newest string
}

// buildGroups: the unfinished library under one grouping. Length keeps its
// natural order; the rest go biggest first.
func buildGroups(store *Store, mode string) []queueGroup {
	idx := map[string]*queueGroup{}
	var order []string
	for i := range articles {
		d := &articles[i]
		st, pct := statusOf(store, d.ID)
		if st == "done" {
			continue
		}
		for _, k := range groupsOf(mode, d) {
			g := idx[k]
			if g == nil {
				g = &queueGroup{Key: k, Newest: d.Title}
				idx[k] = g
				order = append(order, k)
			}
			g.N++
			g.Mins += int(float64(d.Mins)*(1-pct) + 0.5)
		}
	}
	var out []queueGroup
	if mode == "length" {
		for _, k := range lengthGroups {
			if g := idx[k]; g != nil {
				out = append(out, *g)
			}
		}
		return out
	}
	if mode == "topic" && len(curation.Threads) > 0 { // the curator's own order, strays last
		for _, t := range curation.Threads {
			if g := idx[t.Name]; g != nil {
				g.Newest = t.Summary
				out = append(out, *g)
			}
		}
		if g := idx["Not in a thread"]; g != nil {
			out = append(out, *g)
		}
		return out
	}
	for _, k := range order {
		out = append(out, *idx[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func groupsPerPage(a *App) int {
	return max((contentRect(a).Dy()-qHeadH+40)/qGroupH, 3)
}

func fmtDur(mins int) string {
	if mins >= 90 {
		return fmt.Sprintf("%d h", (mins+30)/60)
	}
	return fmt.Sprintf("%d min", mins)
}

// ---- shared drawing

// queueBack is where the header's back button was last drawn (empty when the
// screen has none): the pager turns a tap on it into "go up one level".
var queueBack image.Rectangle

func queueHeader(c *image.RGBA, r image.Rectangle, title, right string, back bool) int {
	y := r.Min.Y + 34
	x := r.Min.X + qM
	queueBack = image.Rectangle{}
	if back { // a boxed chevron left of the title
		box := image.Rect(x, y+6, x+68, y+6+68)
		StrokeRect(c, box, 2, 0)
		cx, cy := box.Min.X+30, box.Min.Y+34
		Line(c, cx+10, cy-16, cx-6, cy, 4, 0)
		Line(c, cx-6, cy, cx+10, cy+16, 4, 0)
		queueBack = box.Inset(-18)
		x = box.Max.X + 24
	}
	DrawStringTop(c, H1, fitText(H1, title, r.Max.X-qM-x-Measure(Small, right)-40), x, y, 0)
	if right != "" {
		DrawStringTop(c, Small, right, r.Max.X-qM-Measure(Small, right), y+H1.Line-Small.Line-6, 90)
	}
	return y + H1.Line + 14
}

// docRow draws one document: title, one figure, a quiet second line. Unread
// is bold, in progress carries its percentage, finished is grey; a book has a
// spine down its left edge.
// cleanByline tidies bylines that arrive with the date run into the name
// ("Samuel HughesFeb 04, 2026").
var bylineDate = regexp.MustCompile(`([a-z.])((?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]* \d)`)

func cleanByline(s string) string { return bylineDate.ReplaceAllString(s, "$1  ·  $2") }

// docRow draws one document: title, one quiet line under it, and at the
// right how long it takes — with a small bar when it is part-read.
func docRow(a *App, c *image.RGBA, row image.Rectangle, d *ArticleDef, note string) {
	st, pct := statusOf(a.Store, d.ID)
	face, g := Bold, uint8(0)
	fig := fmtDur(d.Mins)
	switch st {
	case "reading":
		fig = fmtDur(int(float64(d.Mins)*(1-pct)+0.5)) + " left"
	case "done":
		face, g, fig = Body, 80, "finished"
	}
	x := row.Min.X
	if d.Kind == "book" {
		FillRect(c, image.Rect(x, row.Min.Y+16, x+5, row.Max.Y-22), 0)
		x += 20
	}
	fw := Measure(Small, fig)
	DrawStringTop(c, face, fitText(face, d.Title, row.Max.X-x-fw-40), x, row.Min.Y+14, g)
	DrawStringTop(c, Small, fig, row.Max.X-fw, row.Min.Y+22, 0)
	sub := note
	if sub == "" {
		sub = cleanByline(d.Byline)
	}
	if d.AddedBy != "" { // an agent sent it; say so, and when it goes
		from := "from " + authorName(d.AddedBy)
		if lbl := expiryLabel(d.ExpiresAt); lbl != "" {
			from += ", " + lbl
		}
		sub = from + "  ·  " + sub
	}
	subY, subW := row.Min.Y+14+face.Line+2, row.Max.X-x
	if st == "reading" {
		const bw = 132
		bar := image.Rect(row.Max.X-bw, subY+16, row.Max.X, subY+24)
		StrokeRect(c, bar, 1, 0)
		FillRect(c, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+max(int(float64(bw)*pct), 3), bar.Max.Y), 0)
		subW -= bw + 36
	}
	DrawStringTop(c, Small, fitText(Small, sub, subW), x, subY, 60)
	HLine(c, row.Min.X, row.Max.X, row.Max.Y-10, 1, 190)
}

func RenderQueueCover(a *App, p *Pager, r image.Rectangle) []coverHit {
	c := a.D.Canvas()
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	var hits []coverHit
	openDoc := func(d ArticleDef) func() {
		return func() {
			libFilter.Group, libFilter.Key = "", ""
			rebuildIndex(a.Store)
			p.pushQuiet(Level{Kind: LvlIndex})
			p.open(a, d)
		}
	}

	var reading, unread []*ArticleDef
	byID := map[string]*ArticleDef{}
	toRead, minsLeft := 0, 0
	for i := range articles {
		d := &articles[i]
		byID[d.ID] = d
		st, pct := statusOf(a.Store, d.ID)
		if st == "done" {
			continue
		}
		toRead++
		minsLeft += int(float64(d.Mins)*(1-pct) + 0.5)
		if st == "reading" {
			reading = append(reading, d)
		} else {
			unread = append(unread, d)
		}
	}
	sort.SliceStable(reading, func(i, j int) bool { // most recently read first
		return a.Store.Progress[reading[i].ID].TS > a.Store.Progress[reading[j].ID].TS
	})

	y := queueHeader(c, r, "Reading", fmt.Sprintf("%d to read  ·  %s", toRead, fmtDur(minsLeft)), false)

	if curation.Note != "" { // the curator's read on how it is going
		yn := WrapDrawMax(c, Small, curation.Note, x0, y, x1-x0, 0, 4)
		y = yn + 18
	}

	// the doors sit at the bottom; everything above shares what is left
	const doorH = 70
	prune := pruneList(a.Store)
	doorsTop := r.Max.Y - doorH - 16
	room := (doorsTop - 40 - y - 2*(Small.Line+22)) / qRowH

	section := func(label string) {
		DrawTracked(c, Small, label, x0, y+6, 0, 3)
		y += Small.Line + 22
	}
	section("OPEN")
	// documents in progress and paper books (LIST-16), most recent first
	type openItem struct {
		ts string
		d  *ArticleDef
		p  *paperSummary
	}
	var open []openItem
	for _, d := range reading {
		open = append(open, openItem{ts: a.Store.Progress[d.ID].TS, d: d})
	}
	papers := paperBooks()
	for i := range papers {
		open = append(open, openItem{ts: paperTS(papers[i]), p: &papers[i]})
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].ts > open[j].ts })
	nOpen := min(min(len(open), 2), max(room-3, 1))
	var shownDocs []*ArticleDef
	for _, it := range open[:nOpen] {
		row := image.Rect(x0, y, x1, y+qRowH)
		if it.p != nil {
			pb := *it.p
			paperRow(c, row, pb)
			hits = append(hits, coverHit{row, func() { openPaper(a, pb) }})
		} else {
			docRow(a, c, row, it.d, "")
			hits = append(hits, coverHit{row, openDoc(*it.d)})
			shownDocs = append(shownDocs, it.d)
		}
		y += qRowH
	}
	if nOpen == 0 {
		DrawStringTop(c, Body, "Nothing open. Pick something below.", x0, y+10, 90)
		y += qRowH - 30
	}
	y += 16

	// next: what the agent picked, then the newest unread
	type nextItem struct {
		d    *ArticleDef
		note string
	}
	var next []nextItem
	seen := map[string]bool{}
	for _, d := range shownDocs {
		seen[d.ID] = true // already on the screen, under OPEN
	}
	for _, sg := range suggested {
		d := byID[sg.ID]
		if d == nil || seen[d.ID] {
			continue
		}
		// A suggestion keeps its place until it is finished. Dropping it the
		// moment it was opened made the list reshuffle with every document
		// touched, as if the suggestions were being rewritten.
		if st, _ := statusOf(a.Store, d.ID); st == "done" {
			continue
		}
		seen[d.ID] = true
		next = append(next, nextItem{d, sg.Reason})
	}
	label := "NEXT"
	if len(next) > 0 {
		label = "NEXT  ·  SUGGESTED FIRST"
	}
	for _, d := range unread {
		if !seen[d.ID] {
			next = append(next, nextItem{d, ""})
		}
	}
	section(label)
	for _, it := range next {
		if y+qRowH > doorsTop-10 {
			break
		}
		row := image.Rect(x0, y, x1, y+qRowH)
		docRow(a, c, row, it.d, it.note)
		hits = append(hits, coverHit{row, openDoc(*it.d)})
		y += qRowH
	}
	if len(next) == 0 {
		DrawStringTop(c, Body, "Nothing unread.", x0, y+10, 90)
	}

	// doors: the same library, four ways, and all of it — one quiet strip
	type door struct {
		label string
		act   func()
	}
	short := map[string]string{"length": "Length", "type": "Type", "topic": "Threads", "source": "Source"}
	var doors []door
	for _, m := range groupModes {
		m := m
		label := short[m.ID]
		if label == "" {
			label = m.Label
		}
		doors = append(doors, door{label, func() { p.push(a, Level{Kind: LvlGroups, Mode: m.ID}) }})
	}
	doors = append(doors, door{"Everything", func() {
		libFilter.Group, libFilter.Key = "", ""
		rebuildIndex(a.Store)
		p.last["index"] = 0
		p.push(a, Level{Kind: LvlIndex})
	}})
	if len(prune) > 0 {
		doors = append(doors, door{fmt.Sprintf("Drop? %d", len(prune)), func() { p.push(a, Level{Kind: LvlPrune}) }})
	}
	strip := image.Rect(x0, doorsTop, x1, doorsTop+doorH)
	StrokeRect(c, strip, 2, 0)
	for i, d := range doors {
		box := image.Rect(x0+(x1-x0)*i/len(doors), strip.Min.Y, x0+(x1-x0)*(i+1)/len(doors), strip.Max.Y)
		if i > 0 {
			FillRect(c, image.Rect(box.Min.X, box.Min.Y+14, box.Min.X+1, box.Max.Y-14), 0)
		}
		DrawStringTop(c, Small, d.label, box.Min.X+(box.Dx()-Measure(Small, d.label))/2, box.Min.Y+(doorH-Small.Line)/2, 0)
		hits = append(hits, coverHit{box, d.act})
	}
	return hits
}

// ---- a grouping: its groups as rows

func RenderGroups(a *App, p *Pager, mode string, page int, r image.Rectangle) []coverHit {
	c := a.D.Canvas()
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	groups := buildGroups(a.Store, mode)
	y := queueHeader(c, r, modeTitle(mode), plural(len(groups), "group"), true)
	HLine(c, x0, x1, y, 2, 0)
	y += 18
	if len(groups) == 0 {
		DrawStringTop(c, Body, "Nothing to read.", x0, y+20, 90)
		return nil
	}
	if mode == "topic" || mode == "type" {
		if n := len(groups); n == 1 && strings.HasPrefix(groups[0].Key, "No") {
			DrawStringTop(c, Body, "The server hasn't catalogued these yet. Sync again in a while.", x0, y+20, 90)
			y += 90
		}
	}
	per := groupsPerPage(a)
	var hits []coverHit
	for _, g := range groups[min(page*per, len(groups)):min((page+1)*per, len(groups))] {
		g := g
		row := image.Rect(x0, y, x1, y+qGroupH-14)
		count := fmt.Sprintf("%d", g.N)
		DrawStringTop(c, H2, count, x1-Measure(H2, count), y+10, 0)
		DrawStringTop(c, Bold, fitText(Bold, g.Key, row.Dx()-140), x0, y+10, 0)
		sub := fmtDur(g.Mins) + " to read"
		switch {
		case mode == "topic" && curation.thread(g.Key) != nil:
			sub += "  ·  " + g.Newest // the thread's one-line summary
		case g.N == 1:
			sub += "  ·  " + g.Newest
		default:
			sub += "  ·  newest: " + g.Newest
		}
		DrawStringTop(c, Small, fitText(Small, sub, row.Dx()-140), x0, y+10+Bold.Line+2, 110)
		HLine(c, x0, x1, row.Max.Y, 1, 200)
		hits = append(hits, coverHit{row, func() {
			libFilter.Group, libFilter.Key, libFilter.Status = mode, g.Key, "open"
			rebuildIndex(a.Store)
			p.last["index"] = 0
			p.push(a, Level{Kind: LvlIndex})
		}})
		y += qGroupH
	}
	return hits
}

// ---- a list page

// RenderIndexPage draws list page pi into r and returns its document rows.
func RenderIndexPage(a *App, pi int, r image.Rectangle) []indexHit {
	c := a.D.Canvas()
	pi = clamp(pi, 0, len(indexPages)-1) // the library can shrink under us after a sync
	cat := indexPages[pi]
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	title := "Everything"
	if libFilter.Group != "" {
		title = libFilter.Key
		if title != "" {
			title = strings.ToUpper(title[:1]) + title[1:]
		}
	}
	y := queueHeader(c, r, title, plural(shownCount(), "document"), true)

	// one filter line: which reading state
	indexChips = nil
	fx := x0
	for _, o := range []struct{ id, label string }{{"open", "To read"}, {"reading", "Reading"}, {"done", "Finished"}, {"all", "All"}} {
		o := o
		w := Measure(Small, o.label)
		box := image.Rect(fx, y, fx+w, y+Small.Line+16)
		if libFilter.Status == o.id {
			DrawStringTop(c, Small, o.label, fx, y+4, 0)
			FillRect(c, image.Rect(fx, box.Max.Y-4, fx+w, box.Max.Y), 0)
		} else {
			DrawStringTop(c, Small, o.label, fx, y+4, 80)
		}
		indexChips = append(indexChips, indexChip{box.Inset(-14), func() { libFilter.Status = o.id }})
		fx = box.Max.X + 40
	}
	// the same line, from the right: what order they come in
	sorts := []struct{ id, label string }{{"", "Newest"}, {"old", "Oldest"}, {"short", "Shortest"}, {"long", "Longest"}}
	sx := x1
	for i := len(sorts) - 1; i >= 0; i-- {
		o := sorts[i]
		w := Measure(Small, o.label)
		box := image.Rect(sx-w, y, sx, y+Small.Line+16)
		if box.Min.X < fx { // no room (a narrow screen): the states matter more
			break
		}
		if Dev.ListSort == o.id {
			DrawStringTop(c, Small, o.label, box.Min.X, y+4, 0)
			FillRect(c, image.Rect(box.Min.X, box.Max.Y-4, sx, box.Max.Y), 0)
		} else {
			DrawStringTop(c, Small, o.label, box.Min.X, y+4, 80)
		}
		indexChips = append(indexChips, indexChip{box.Inset(-14), func() {
			Dev.ListSort = o.id
			saveDeviceSettings()
		}})
		sx = box.Min.X - 40
	}
	y += Small.Line + 16 + 14

	if len(cat.Articles) == 0 {
		DrawStringTop(c, Body, "Nothing here in this state.", x0, y+30, 90)
	}
	var hits []indexHit
	for _, ai := range cat.Articles {
		row := image.Rect(x0, y, x1, y+qRowH)
		docRow(a, c, row, &articles[ai], "")
		hits = append(hits, indexHit{row, ai})
		y += qRowH
	}
	return hits
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

var (
	topicN    map[string]int
	topicNFor int // len(articles) the counts were made for
)

// topicCounts: how many documents carry each topic tag.
func topicCounts() map[string]int {
	if topicN == nil || topicNFor != len(articles) {
		topicN, topicNFor = map[string]int{}, len(articles)
		for i := range articles {
			for _, t := range articles[i].Topics {
				topicN[t]++
			}
		}
	}
	return topicN
}

// ---- review: what the curator would drop. Nothing goes without a tap.

const qPruneH = 190

func prunePerPage(a *App) int { return max((contentRect(a).Dy()-qHeadH+40)/qPruneH, 2) }

func RenderPrune(a *App, p *Pager, page int, r image.Rectangle) []coverHit {
	c := a.D.Canvas()
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	list := pruneList(a.Store)
	y := queueHeader(c, r, "Review to drop", plural(len(list), "suggestion"), true)
	HLine(c, x0, x1, y, 2, 0)
	y += 18
	if len(list) == 0 {
		DrawStringTop(c, Body, "Nothing left to review.", x0, y+20, 90)
		return nil
	}
	per := prunePerPage(a)
	var hits []coverHit
	answered := func(id string) {
		pruneDone(id)
		if t := p.top(); t.Kind == LvlPrune {
			t.Idx = clamp(t.Idx, 0, max((len(pruneList(a.Store))+per-1)/per-1, 0))
		}
		a.Render(RefreshAuto)
	}
	for _, it := range list[min(page*per, len(list)):min((page+1)*per, len(list))] {
		it := it
		var d *ArticleDef
		for i := range articles {
			if articles[i].ID == it.ID {
				d = &articles[i]
			}
		}
		if d == nil {
			continue
		}
		DrawStringTop(c, Bold, fitText(Bold, d.Title, x1-x0), x0, y+6, 0)
		DrawStringTop(c, Small, fitText(Small, it.Reason, x1-x0), x0, y+6+Bold.Line+2, 60)
		by := y + 6 + Bold.Line + Small.Line + 14
		keep := image.Rect(x0, by, x0+240, by+74)
		drop := image.Rect(x0+260, by, x0+500, by+74)
		read := image.Rect(x0+520, by, x0+760, by+74)
		for _, b := range []struct {
			r     image.Rectangle
			label string
			fill  bool
		}{{keep, "Keep", false}, {drop, "Drop", true}, {read, "Open", false}} {
			if b.fill {
				FillRect(c, b.r, 0)
				DrawStringTop(c, Body, b.label, b.r.Min.X+(b.r.Dx()-Measure(Body, b.label))/2, b.r.Min.Y+18, 255)
			} else {
				StrokeRect(c, b.r, 2, 0)
				DrawStringTop(c, Body, b.label, b.r.Min.X+(b.r.Dx()-Measure(Body, b.label))/2, b.r.Min.Y+18, 0)
			}
		}
		HLine(c, x0, x1, y+qPruneH-16, 1, 200)
		doc := *d
		hits = append(hits,
			coverHit{keep, func() {
				a.Store.Event("keep", it.ID, nil) // tells the curator not to ask again
				answered(it.ID)
			}},
			coverHit{drop, func() {
				a.Store.Archive(it.ID)
				a.Store.Event("drop", it.ID, map[string]any{"reason": it.Reason})
				p.dropArchived(a)
				answered(it.ID)
			}},
			coverHit{read, func() {
				libFilter.Group, libFilter.Key = "", ""
				rebuildIndex(a.Store)
				p.open(a, doc)
			}})
		y += qPruneH
	}
	return hits
}
