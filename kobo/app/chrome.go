package main

import (
	"fmt"
	"image"
	"strings"
)

// Pager chrome: how the app communicates WHERE you are in the recursive
// pager (see INTERACTION-PATTERNS.md §0) without words.
//
// The design, worked out for e-ink:
//
//   1. THE DOT LADDER (bottom centre). One row of dots per depth level of
//      the current path. The deepest (= active) row is large and black —
//      those are the siblings the buttons move between RIGHT NOW. Ancestor
//      rows shrink and grey out above it, still showing where you are in
//      each parent. Reading the ladder top-to-bottom retells the path you
//      took; the number of rows IS your depth. No numerals, no "3 of 12".
//
//   2. LONG RUNS COLLAPSE TO A FOLIO BAR. Article/notebook levels can have
//      dozens of pages; 23 dots is noise. Rows with more than 8 siblings
//      render as a thin position bar with a sliding tick plus a small
//      "17 · 23" folio — the newspaper idiom, and it reads at a glance.
//
//   3. COVERS ARE FRAMED. A page that has children (tap descends) is drawn
//      inside a hairline frame with a clipped corner — a card lying on the
//      desk. Descending removes the frame: full-bleed means "you are inside
//      the thing"; framed means "this is a cover you can open". The frame
//      also carries a small-caps hint line on its bottom edge.
//
// Everything is paged, nothing scrolls; the ladder is the only persistent
// UI other than the status bar.

const (
	ChromeH   = 104 // reserved strip above the bottom edge
	dotBig    = 22  // active row dot size (px, square-ish circle)
	dotSmall  = 11  // ancestor row dot size
	dotGapBig = 34
	dotGapSm  = 20
	rowGap    = 16
)

// ChromeRow describes one depth level for the dot ladder.
type ChromeRow struct {
	Count int
	Idx   int
	Wraps bool // top level loops; drawn with tiny side ticks
}

// DrawPagerChrome renders the dot ladder. rows[0] is the top level,
// rows[len-1] the active one. hint, if non-empty, is drawn in small caps
// under the ladder (used on covers: "tap to open · 3 pages").
func DrawPagerChrome(a *App, rows []ChromeRow, hint string) {
	c := a.D.Canvas()
	cx := a.W / 2
	y := a.H - 34 // baseline of the active row

	if hint != "" {
		s := strings.ToUpper(hint)
		DrawTracked(c, Small, s, cx-MeasureTracked(Small, s, 3)/2, a.H-30, 90, 3)
		y -= 34
	}

	// draw bottom-up: active row first, ancestors stacked above
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		active := i == len(rows)-1
		if r.Count > 8 {
			y -= drawFolioBar(a, r, y, active)
		} else {
			y -= drawDotRow(a, r, y, active)
		}
		y -= rowGap
	}
}

func drawDotRow(a *App, r ChromeRow, y int, active bool) int {
	c := a.D.Canvas()
	d, gap := dotSmall, dotGapSm
	var g uint8 = 150
	if active {
		d, gap = dotBig, dotGapBig
		g = 0
	}
	w := r.Count*d + (r.Count-1)*(gap-d)
	x := a.W/2 - w/2
	for i := 0; i < r.Count; i++ {
		cxx, cyy := x+d/2, y-d/2
		if i == r.Idx {
			fillCircle(c, cxx, cyy, d/2, g)
		} else {
			Circle(c, cxx, cyy, d/2-1, 2, g)
		}
		x += gap
	}
	// wrap ticks: the top level loops, shown as small outward dashes
	if r.Wraps {
		lx := a.W/2 - w/2 - 24
		rx := a.W/2 + w/2 + 24
		HLine(c, lx-12, lx, y-d/2, 2, g)
		HLine(c, rx, rx+12, y-d/2, 2, g)
	}
	return d
}

// drawFolioBar renders a slim position bar + "n · m" folio for long runs.
func drawFolioBar(a *App, r ChromeRow, y int, active bool) int {
	c := a.D.Canvas()
	bw := 320
	bh := 6
	var g uint8 = 150
	if active {
		g = 0
	} else {
		bw, bh = 200, 4
	}
	x := a.W/2 - bw/2
	bar := image.Rect(x, y-bh, x+bw, y)
	StrokeRect(c, bar, 1, g)
	// sliding tick
	tw := 26
	tx := x + (bw-tw)*r.Idx/max(1, r.Count-1)
	FillRect(c, image.Rect(tx, y-bh-4, tx+tw, y+4), g)
	if active {
		folio := fmt.Sprintf("%d · %d", r.Idx+1, r.Count)
		DrawString(c, Small, folio, x+bw+22, y+2, 70)
	}
	return bh + 10
}

// DrawCoverFrame draws the "this is a card you can open" treatment around
// the content region: hairline frame, clipped corner, hint on the frame.
func DrawCoverFrame(a *App, r image.Rectangle) {
	c := a.D.Canvas()
	StrokeRect(c, r, 2, 60)
	StrokeRect(c, r.Inset(6), 1, 160)
	// clipped corner, top-right: two strokes suggesting a folded card edge
	sz := 44
	tr := image.Pt(r.Max.X, r.Min.Y)
	// white-out the corner
	fillTriangle(c, tr, image.Pt(tr.X-sz, tr.Y), image.Pt(tr.X, tr.Y+sz), 255)
	Line(c, tr.X-sz, tr.Y+1, tr.X-1, tr.Y+sz, 2, 60)
	Line(c, tr.X-sz, tr.Y+1, tr.X-sz+10, tr.Y+sz-10, 1, 160)
}

// ------------------------------------------------------------ primitives

func fillCircle(c *image.RGBA, cx, cy, r int, g uint8) {
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx*dx+dy*dy <= r*r {
				i := image.Pt(cx+dx, cy+dy)
				if i.In(c.Bounds()) {
					o := c.PixOffset(i.X, i.Y)
					c.Pix[o], c.Pix[o+1], c.Pix[o+2], c.Pix[o+3] = g, g, g, 255
				}
			}
		}
	}
}

// fillTriangle fills the right triangle spanned by p0 (right angle at the
// axis-aligned corner), p1 and p2. Only used for the cover corner clip.
func fillTriangle(c *image.RGBA, p0, p1, p2 image.Point, g uint8) {
	minX, maxX := min(p0.X, min(p1.X, p2.X)), max(p0.X, max(p1.X, p2.X))
	minY, maxY := min(p0.Y, min(p1.Y, p2.Y)), max(p0.Y, max(p1.Y, p2.Y))
	sign := func(a, b, p image.Point) int {
		return (b.X-a.X)*(p.Y-a.Y) - (b.Y-a.Y)*(p.X-a.X)
	}
	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			p := image.Pt(x, y)
			d1, d2, d3 := sign(p0, p1, p), sign(p1, p2, p), sign(p2, p0, p)
			neg := d1 < 0 || d2 < 0 || d3 < 0
			pos := d1 > 0 || d2 > 0 || d3 > 0
			if !(neg && pos) && p.In(c.Bounds()) {
				o := c.PixOffset(x, y)
				c.Pix[o], c.Pix[o+1], c.Pix[o+2], c.Pix[o+3] = g, g, g, 255
			}
		}
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// DrawTracked draws letterspaced text (track = extra px between glyphs) —
// the small-caps-with-tracking newspaper idiom, faked with uppercase.
func DrawTracked(c *image.RGBA, f Face, s string, x, y int, g uint8, track int) int {
	cx := x
	for _, ch := range s {
		cx += DrawString(c, f, string(ch), cx, y+f.Asc, g) + track
	}
	return cx - x
}

func MeasureTracked(f Face, s string, track int) int {
	w := 0
	n := 0
	for _, ch := range s {
		w += Measure(f, string(ch)) + track
		n++
	}
	if n > 0 {
		w -= track
	}
	return w
}
