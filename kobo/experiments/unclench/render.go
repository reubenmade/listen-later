package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/reubenmade/kobo-pkm/kit"
)

// The 5-colour highlight palette (light tints keep black text readable on
// the Kaleido panel). Colour is a semantic channel picked at capture time.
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

func hlColorByName(n string) color.RGBA {
	for _, e := range hlPalette {
		if e.Name == n {
			return e.C
		}
	}
	return hlPalette[0].C
}

// drawWords paints laid-out words: highlight tints behind, then glyphs,
// then note underlines and selection inversion.
func drawWords(c *image.RGBA, words []LWord, hls []Highlight, sel *[2]int) {
	for _, w := range words {
		var bg *color.RGBA
		underline := false
		if w.Idx >= 0 {
			for _, h := range hls {
				if w.Idx >= h.Start && w.Idx <= h.End {
					if h.Color != "" {
						cc := hlColorByName(h.Color)
						bg = &cc
					}
					if h.Note != nil && h.Color == "" {
						underline = true
					}
				}
			}
		}
		if bg != nil {
			kit.FillRGB(c, w.R, *bg)
		}
		x := w.R.Min.X + (w.R.Dx()-wordW(w))/2
		for _, f := range w.Frags {
			if f.Sup {
				kit.DrawString(c, f.F, f.S, x+4, w.B-18, f.G)
				kit.HLine(c, x+4, x+f.W-2, w.B-16, 1, 150)
			} else {
				kit.DrawString(c, f.F, f.S, x, w.B, f.G)
				if f.Link {
					kit.HLine(c, x, x+f.W, w.B+6, 1, 190)
				}
			}
			x += f.W
		}
		if underline {
			kit.HLine(c, w.R.Min.X, w.R.Max.X, w.B+8, 5, 0)
		}
		if sel != nil && w.Idx >= sel[0] && w.Idx <= sel[1] {
			kit.InvertRect(c, w.R)
		}
	}
}

// ------------------------------------------------------------ image cache

type imgCache struct {
	dir string
	m   map[string]*image.RGBA
}

func (ic *imgCache) get(src string) *image.RGBA {
	if img, ok := ic.m[src]; ok {
		return img
	}
	if len(ic.m) > 8 { // a page holds at most a few images; keep memory flat
		ic.m = map[string]*image.RGBA{}
	}
	f, err := os.Open(filepath.Join(ic.dir, src))
	if err != nil {
		log.Printf("img: %v", err)
		return nil
	}
	defer f.Close()
	im, err := jpeg.Decode(f)
	if err != nil {
		log.Printf("img: decode %s: %v", src, err)
		return nil
	}
	rgba := image.NewRGBA(im.Bounds())
	draw.Draw(rgba, rgba.Bounds(), im, im.Bounds().Min, draw.Src)
	ic.m[src] = rgba
	return rgba
}

// --------------------------------------------------------------- page draw

// drawPage paints the current page of the top level into the canvas
// (no refresh).
func (rd *Reader) drawPage() {
	c := rd.c
	kit.FillRect(c, c.Bounds(), 255)
	lv := rd.top()
	fl := rd.flow(lv.Flow)
	pg := &fl.Pages[lv.Page]

	// running head: the section (or, in a sub-level, its title) left, the
	// essay title right
	head := strings.ToUpper(pg.Head)
	right := strings.ToUpper(rd.d.Title)
	if lv.Flow != "main" {
		head = strings.ToUpper(fl.Title)
	}
	rw := kit.MeasureTracked(kit.Small, right, 2)
	maxHead := textW - rw - 40
	if kit.MeasureTracked(kit.Small, head, 2) > maxHead {
		rs := []rune(head)
		for len(rs) > 4 && kit.MeasureTracked(kit.Small, string(rs)+"…", 2) > maxHead {
			rs = rs[:len(rs)-1]
		}
		head = strings.TrimRight(string(rs), " ") + "…"
	}
	kit.DrawTracked(c, kit.Small, head, marginL, 54, 70, 2)
	kit.DrawTracked(c, kit.Small, right, marginL+textW-rw, 54, 120, 2)
	kit.HLine(c, marginL, marginL+textW, 104, 3, 0)

	// gutter: faint dotted rule marks where the writable margin begins
	for y := topY; y < bottomY; y += 14 {
		kit.FillRect(c, image.Rect(gutterX-12, y, gutterX-11, y+6), 200)
	}

	for _, d := range pg.Decos {
		switch d.Kind {
		case "fill":
			kit.FillRect(c, d.R, d.G)
		case "frame":
			kit.Frame(c, d.R.Min.X, d.R.Min.Y, d.R.Dx(), d.R.Dy(), d.W, d.G)
		case "fold":
			drawFold(c, d.R)
		}
	}
	for _, im := range pg.Imgs {
		if img := rd.imgs.get(im.Src); img != nil {
			kit.DrawImage(c, img, im.R.Min.X, im.R.Min.Y)
		}
	}
	// play badges sit over the poster
	for _, d := range pg.Decos {
		if d.Kind == "play" {
			drawPlay(c, d.R)
		}
	}
	var sel *[2]int
	if rd.selAnchor >= 0 && rd.dragging {
		lo, hi := rd.selRange()
		sel = &[2]int{lo, hi}
	}
	drawWords(c, pg.Words, rd.store.ForFlow(lv.Flow), sel)

	if pg.Widget != nil {
		rd.widget(pg.Widget.ID).Draw(c, pg.Widget.R)
	}

	for _, mi := range rd.store.MarginForPage(lv.Flow, lv.Page) {
		for i := 1; i < len(mi.Stroke); i++ {
			kit.ThickLine(c, mi.Stroke[i-1][0], mi.Stroke[i-1][1], mi.Stroke[i][0], mi.Stroke[i][1], 4, 0)
		}
	}

	rd.drawFolio(fl, lv)
}

// drawFolio is the footer: page x / n, a progress bar, and the depth hint.
func (rd *Reader) drawFolio(fl *Flow, lv *Level) {
	c := rd.c
	n := len(fl.Pages)
	y := ScreenH - 62
	// progress bar
	kit.HLine(c, marginL, marginL+textW, y, 2, 200)
	if n > 1 {
		kit.HLine(c, marginL, marginL+textW*(lv.Page+1)/n, y-1, 4, 0)
	}
	folio := fmt.Sprintf("%d / %d", lv.Page+1, n)
	kit.DrawTracked(c, kit.Small, folio, marginL+textW-kit.MeasureTracked(kit.Small, folio, 1), y+12, 90, 1)
	if len(rd.stack) > 1 {
		kit.DrawTracked(c, kit.Small, "HOLD A BUTTON — BACK", marginL, y+12, 130, 2)
	}
}

// drawFold clips a card's corner — the "openable" affordance from app/.
func drawFold(c *image.RGBA, r image.Rectangle) {
	sz := r.Dx()
	tr := r.Max.X - 1
	for i := 0; i < sz; i++ {
		kit.FillRect(c, image.Rect(tr-sz+i+1, r.Min.Y+i, tr+1, r.Min.Y+i+1), 255)
	}
	kit.ThickLine(c, tr-sz, r.Min.Y+1, tr-1, r.Min.Y+sz, 3, 60)
	kit.ThickLine(c, tr-sz, r.Min.Y+1, tr-sz+10, r.Min.Y+sz-10, 1, 160)
}

func drawPlay(c *image.RGBA, r image.Rectangle) {
	// a white triangle inside the black badge
	h := r.Dy()
	for i := 0; i < r.Dx(); i++ {
		t := h * (r.Dx() - i) / r.Dx() / 2
		kit.FillRect(c, image.Rect(r.Min.X+i, r.Min.Y+t, r.Min.X+i+1, r.Max.Y-t), 255)
	}
}

// ----------------------------------------------------------- splash screens

func (rd *Reader) splash(c *image.RGBA, title, sub string) {
	kit.FillRect(c, c.Bounds(), 255)
	kit.DrawCentered(c, faceH2, title, 0, ScreenW, ScreenH/2-40, 0)
	kit.DrawCentered(c, kit.Small, sub, 0, ScreenW, ScreenH/2+30, 90)
	if fl := rd.flow("main"); fl != nil {
		p := rd.last["main"] + 1
		if rd.top().Flow == "main" {
			p = rd.top().Page + 1
		}
		kit.DrawCentered(c, kit.Small, fmt.Sprintf("page %d of %d", p, len(fl.Pages)), 0, ScreenW, ScreenH/2+80, 140)
	}
}
