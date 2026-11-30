package main

import (
	"fmt"
	"image"
	"strings"
	"time"
)

// The reading-queue index, typeset as a newspaper contents page. Three
// pages, one category each; the physical buttons move between them once
// the level is entered, and tapping an entry descends into the article.

var indexNumerals = []string{"ONE", "TWO", "THREE", "FOUR", "FIVE"}

// indexChip is a tappable filter word in the index's filter line.
type indexChip struct {
	R   image.Rectangle
	Set func()
}

// indexChips are the filter targets on the visible index page (the pager
// checks them before the entries).
var indexChips []indexChip

// indexHit records a tappable article entry laid out on the current page.
type indexHit struct {
	R   image.Rectangle
	Art int
}

// RenderIndexPage draws index page pi into r and returns entry hit boxes.
func RenderIndexPage(a *App, pi int, r image.Rectangle) []indexHit {
	c := a.D.Canvas()
	pi = clamp(pi, 0, len(indexPages)-1) // the library can shrink under us after a sync
	cat := indexPages[pi]
	m := r.Min.X + 66
	rm := r.Max.X - 66
	cx := r.Min.X + r.Dx()/2
	y := r.Min.Y + 40

	// masthead
	title := "THE READING QUEUE"
	DrawTracked(c, H1, title, cx-MeasureTracked(H1, title, 8)/2, y, 0, 8)
	y += H1.Line + 6
	sub := strings.ToUpper(time.Now().Format("Monday 2 January 2006")) + fmt.Sprintf("  ·  %d OF %d SHOWN", shownCount(), len(articles))
	DrawTracked(c, Small, sub, cx-MeasureTracked(Small, sub, 3)/2, y, 60, 3)
	y += Small.Line + 18

	// double rule
	HLine(c, m, rm, y, 4, 0)
	HLine(c, m, rm, y+8, 1, 0)
	y += 34

	// filter line: two groups of words; the active one in each is black and
	// underlined, the rest grey. Tap a word to switch.
	indexChips = nil
	fx := m
	chip := func(label string, on bool, set func()) {
		w := MeasureTracked(Small, label, 2)
		g := uint8(150)
		if on {
			g = 0
			HLine(c, fx, fx+w, y+Small.Line-2, 3, 0)
		}
		DrawTracked(c, Small, label, fx, y, g, 2)
		indexChips = append(indexChips, indexChip{image.Rect(fx-11, y-22, fx+w+11, y+Small.Line+22), set})
		fx += w + 22
	}
	for _, o := range []struct{ id, label string }{{"open", "TO READ"}, {"reading", "READING"}, {"done", "FINISHED"}, {"all", "ALL"}} {
		o := o
		chip(o.label, libFilter.Status == o.id, func() { libFilter.Status = o.id })
	}
	fx += 18
	for _, o := range []struct{ id, label string }{{"all", "ANY"}, {"article", "ARTICLES"}, {"book", "BOOKS"}} {
		o := o
		chip(o.label, libFilter.Kind == o.id, func() { libFilter.Kind = o.id })
	}
	fx += 18
	for _, o := range []struct{ id, label string }{{"short", "SHORT"}, {"long", "LONG"}} {
		o := o
		chip(o.label, libFilter.Length == o.id, func() {
			if libFilter.Length == o.id {
				libFilter.Length = "any" // tap again to clear
			} else {
				libFilter.Length = o.id
			}
		})
	}
	numeral := func(i int) string {
		if i < len(indexNumerals) {
			return indexNumerals[i]
		}
		return fmt.Sprint(i + 1)
	}
	y += Small.Line + 20
	HLine(c, m, rm, y, 1, 0)
	y += 26
	_ = numeral

	if len(cat.Articles) == 0 {
		msg := "Nothing matches this filter."
		DrawStringTop(c, BodyIt, msg, cx-Measure(BodyIt, msg)/2, y+120, 90)
	}

	var hits []indexHit
	for slot, ai := range cat.Articles {
		art := articles[ai]
		top := y

		// entry number, hanging in the left
		num := fmt.Sprintf("%02d", pi*indexPerPage+slot+1)
		DrawStringTop(c, H2, num, m, y+6, 150)

		tx := m + 76
		mins := fmt.Sprintf("%d MIN", art.Mins)
		// real titles run long (PDF conversions especially): one line, elided
		DrawStringTop(c, Bold, fitText(Bold, art.Title, rm-tx-MeasureTracked(Small, mins, 2)-36), tx, y, 0)
		DrawTracked(c, Small, mins, rm-MeasureTracked(Small, mins, 2), y+10, 110, 2)
		y += Bold.Line + 2
		y = WrapDraw(c, BodyIt, art.Dek, tx, y, rm-tx-140, 60)
		y += 6

		// byline + status line
		nHl := len(a.Store.ForArticle(art.ID))
		nInk := len(a.Store.MarginForArticle(art.ID))
		status := "unread"
		if st, pct := statusOf(a.Store, art.ID); st == "done" {
			status = "finished"
		} else if st == "reading" {
			status = fmt.Sprintf("%d%% read", int(pct*100+0.5))
		}
		if art.Kind == "book" {
			status = "book  ·  " + status
		}
		switch {
		case nHl+nInk > 0 && status != "unread":
			status += fmt.Sprintf("  ·  %d notes", nHl+nInk)
		case nHl > 0 && nInk > 0:
			status = fmt.Sprintf("%d highlights · %d margin notes", nHl, nInk)
		case nHl > 0:
			status = fmt.Sprintf("%d highlights", nHl)
		case nInk > 0:
			status = fmt.Sprintf("%d margin notes", nInk)
		}
		meta := strings.ToUpper(art.Byline) + "   —   " + strings.ToUpper(status)
		DrawTracked(c, Small, meta, tx, y, 100, 2)
		y += Small.Line + 20

		if slot < len(cat.Articles)-1 {
			HLine(c, tx, rm, y, 1, 190)
			y += 24
		}
		hits = append(hits, indexHit{image.Rect(m, top-10, rm, y), ai})
	}

	// footer: the other categories, as a "continued" line
	y = r.Max.Y - 76
	HLine(c, m, rm, y-16, 1, 0)
	// footer: the other categories as a "continued" line — or, when the
	// pages are just one long list, where we are in it
	cont := fmt.Sprintf("PAGE %d OF %d  ·  IN PROGRESS FIRST, THEN NEWEST", pi+1, len(indexPages))
	var others []string
	seen := map[string]bool{cat.Label: true}
	for _, p := range indexPages {
		if !seen[p.Label] && !strings.HasSuffix(p.Label, "continued") {
			seen[p.Label] = true
			others = append(others, strings.ToUpper(p.Label))
		}
	}
	if len(others) > 0 {
		cont = "ALSO IN THE QUEUE:  " + strings.Join(others, "  ·  ")
	}
	DrawTracked(c, Small, cont, cx-MeasureTracked(Small, cont, 2)/2, y, 110, 2)

	return hits
}
