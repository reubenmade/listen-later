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
	sub := strings.ToUpper(time.Now().Format("Monday 2 January 2006")) + fmt.Sprintf("  ·  %d ARTICLES HELD", len(articles))
	DrawTracked(c, Small, sub, cx-MeasureTracked(Small, sub, 3)/2, y, 60, 3)
	y += Small.Line + 18

	// double rule
	HLine(c, m, rm, y, 4, 0)
	HLine(c, m, rm, y+8, 1, 0)
	y += 34

	// category head
	no := fmt.Sprintf("№ %d", pi+1)
	label := strings.ToUpper(cat.Label)
	DrawStringTop(c, H2, no, m, y, 0)
	DrawTracked(c, H2, label, m+Measure(H2, no)+28, y, 0, 4)
	numeral := func(i int) string {
		if i < len(indexNumerals) {
			return indexNumerals[i]
		}
		return fmt.Sprint(i + 1)
	}
	pageWord := "PAGE " + numeral(pi) + " OF " + numeral(len(indexPages)-1)
	DrawTracked(c, Small, pageWord, rm-MeasureTracked(Small, pageWord, 3), y+8, 110, 3)
	y += H2.Line + 8
	HLine(c, m, rm, y, 1, 0)
	y += 26

	var hits []indexHit
	for slot, ai := range cat.Articles {
		art := articles[ai]
		top := y

		// entry number, hanging in the left
		num := fmt.Sprintf("%02d", ai+1)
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
		switch {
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
	cont := fmt.Sprintf("PAGE %d OF %d  ·  NEWEST FIRST", pi+1, len(indexPages))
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
