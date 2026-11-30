package main

import (
	"fmt"
	"image"
	"strings"
)

// The reading queue's card on the home stack. A cover is a summary and a
// doorway, not a shrunken copy of the screen behind it: what is waiting, what
// you were in the middle of, and two unmistakable ways in.

// coverHit is a tappable region on a home-stack cover.
type coverHit struct {
	R   image.Rectangle
	Act func()
}

// RenderQueueCover draws the cover into r and returns its tap targets (most
// specific first; the pager falls back to "open the queue" for the rest).
func RenderQueueCover(a *App, p *Pager, r image.Rectangle) []coverHit {
	c := a.D.Canvas()
	x0, x1 := r.Min.X+56, r.Max.X-56
	cx := (x0 + x1) / 2
	y := r.Min.Y + 54
	var hits []coverHit

	// what is waiting
	toRead, reading, minsLeft := 0, 0, 0
	var current *ArticleDef
	currentTS := ""
	var upNext []*ArticleDef
	for i := range articles {
		d := &articles[i]
		st, pct := statusOf(a.Store, d.ID)
		if st == "done" {
			continue
		}
		toRead++
		minsLeft += int(float64(d.Mins)*(1-pct) + 0.5)
		if st == "reading" {
			reading++
			if ts := a.Store.Progress[d.ID].TS; current == nil || ts > currentTS {
				current, currentTS = d, ts
			}
		}
	}
	for i := range articles {
		d := &articles[i]
		if st, _ := statusOf(a.Store, d.ID); st == "unread" && len(upNext) < 4 {
			upNext = append(upNext, d)
		}
	}

	title := "READING QUEUE"
	DrawTracked(c, H1, title, cx-MeasureTracked(H1, title, 8)/2, y, 0, 8)
	y += H1.Line + 4
	left := fmt.Sprintf("%d MIN", minsLeft)
	if minsLeft >= 90 {
		left = fmt.Sprintf("%d H", (minsLeft+30)/60)
	}
	sub := fmt.Sprintf("%d TO READ  ·  %d IN PROGRESS  ·  %s", toRead, reading, left)
	DrawTracked(c, Small, sub, cx-MeasureTracked(Small, sub, 3)/2, y, 80, 3)
	y += Small.Line + 26
	HLine(c, x0, x1, y, 4, 0)
	HLine(c, x0, x1, y+8, 1, 0)
	y += 44

	// continue reading: its own framed, tappable block
	if current != nil {
		d := *current
		_, pct := statusOf(a.Store, d.ID)
		box := image.Rect(x0, y, x1, y+250)
		StrokeRect(c, box, 3, 0)
		bx := box.Min.X + 32
		DrawTracked(c, Small, "CONTINUE READING", bx, box.Min.Y+26, 0, 3)
		arrow := "›"
		DrawStringTop(c, H1, arrow, box.Max.X-32-Measure(H1, arrow), box.Min.Y+78, 0)
		tw := box.Dx() - 64 - 70
		DrawStringTop(c, Bold, fitText(Bold, d.Title, tw), bx, box.Min.Y+72, 0)
		DrawStringTop(c, BodyIt, fitText(BodyIt, d.Byline, tw), bx, box.Min.Y+72+Bold.Line, 70)
		// progress bar + where you are
		by := box.Max.Y - 62
		bar := image.Rect(bx, by, bx+tw-240, by+14)
		StrokeRect(c, bar, 2, 0)
		FillRect(c, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+int(float64(bar.Dx())*pct), bar.Max.Y), 0)
		rem := int(float64(d.Mins)*(1-pct) + 0.5)
		where := fmt.Sprintf("%d%%  ·  %d MIN LEFT", int(pct*100+0.5), rem)
		DrawTracked(c, Small, where, bar.Max.X+24, by-8, 60, 2)
		hits = append(hits, coverHit{box, func() { p.pushQuiet(Level{Kind: LvlIndex}); p.open(a, d) }})
		y = box.Max.Y + 46
	}

	// up next: titles only, one line each
	if len(upNext) > 0 {
		DrawTracked(c, Small, "UP NEXT", x0, y, 0, 3)
		y += Small.Line + 10
		HLine(c, x0, x1, y, 1, 0)
		y += 18
		for _, d := range upNext {
			mins := fmt.Sprintf("%d MIN", d.Mins)
			mw := MeasureTracked(Small, mins, 2)
			DrawStringTop(c, Body, fitText(Body, d.Title, x1-x0-mw-40), x0, y, 0)
			DrawTracked(c, Small, mins, x1-mw, y+8, 110, 2)
			y += Body.Line + 2
			src := strings.ToUpper(fitText(Small, d.Byline, x1-x0-40))
			DrawTracked(c, Small, src, x0, y, 130, 2)
			y += Small.Line + 14
			HLine(c, x0, x1, y, 1, 200)
			y += 16
		}
	} else if current == nil {
		msg := "Nothing waiting. Sync to check for new saves."
		DrawStringTop(c, BodyIt, msg, cx-Measure(BodyIt, msg)/2, y+40, 90)
	}

	// the doorway: one full-width button pinned to the bottom of the card
	btn := image.Rect(x0, r.Max.Y-150, x1, r.Max.Y-50)
	FillRect(c, btn, 0)
	label := fmt.Sprintf("OPEN THE QUEUE  ·  %d", toRead)
	DrawTracked(c, Bold, label, cx-MeasureTracked(Bold, label, 3)/2, btn.Min.Y+(btn.Dy()-Bold.Line)/2+4, 255, 3)
	hits = append(hits, coverHit{btn, func() { p.push(a, Level{Kind: LvlIndex}) }})
	return hits
}
