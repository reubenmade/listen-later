package main

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"time"
)

// The pondering deck: five live threads, each a full-screen typeset card
// (rendered offline by typst — see ponder-src/) with a notebook of pen
// pages behind it. Page 0 of the notebook is the card itself (annotatable);
// pages 1..N are ruled writing pages under a sticky per-pondering header.
//
// Five cards, five deliberately different text-first layouts: broadsheet,
// receipt, field-notes, ledger, commonplace. The point of this build is
// finding which of them makes a "live thread" feel worth returning to.

//go:embed assets/*.png
var ponderAssets embed.FS

type PonderingDef struct {
	Title   string
	Gist    string   // one-line thread summary (deck cover list)
	Age     string   // "touched 2d ago" style label for the deck cover
	Prompts []string // one faint prompt per note page — a blank page invites
	// nothing; a question invites an answer
}

var ponderings = []PonderingDef{
	{
		Title: "Attention Is a Practice",
		Gist:  "you don't spend it, you train it",
		Age:   "touched 2 days ago",
		Prompts: []string{
			"what did today's reading train?",
			"the audit: which tool coached the wrong stroke this week?",
			"evidence against the whole framing —",
		},
	},
	{
		Title: "The Room-Temperature Inbox",
		Gist:  "nothing is live; sync is a ritual",
		Age:   "touched yesterday",
		Prompts: []string{
			"what deserves to be first at wake?",
			"what tried to feel urgent today, and was it?",
			"the two-device question —",
		},
	},
	{
		Title: "What Makes a Note Worth Keeping?",
		Gist:  "re-encounter is the test",
		Age:   "touched 3 days ago",
		Prompts: []string{
			"a note that changed what I did this week:",
			"what should have been composted?",
			"strokes vs swatches — this month's tally",
		},
	},
	{
		Title: "The Kobo as Instrument",
		Gist:  "dwell proposes, ink confirms",
		Age:   "touched 4 days ago",
		Prompts: []string{
			"what did the instrument read today?",
			"where did dwell lie?",
			"next measurement to try —",
		},
	},
	{
		Title: "Gardens and Streams",
		Gist:  "stream plumbing outside the walls",
		Age:   "touched 6 days ago",
		Prompts: []string{
			"what got planted this week? what got pulled?",
			"where is a stream leaking into the garden?",
			"winter: what would a fallow season look like?",
		},
	},
}

// notebookPages is 1 (the card) + one page per prompt.
func notebookPages(pond int) int { return 1 + len(ponderings[pond].Prompts) }

var (
	cardImgs [5]*image.RGBA
	headImgs [5]*image.RGBA
)

func loadPonderAssets() {
	dec := func(name string) *image.RGBA {
		data, err := ponderAssets.ReadFile(name)
		if err != nil {
			log.Fatalf("ponder: missing asset %s: %v", name, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			log.Fatalf("ponder: bad asset %s: %v", name, err)
		}
		r := image.NewRGBA(img.Bounds())
		draw.Draw(r, r.Bounds(), img, img.Bounds().Min, draw.Src)
		return r
	}
	for i := 0; i < 5; i++ {
		cardImgs[i] = dec(fmt.Sprintf("assets/card%d.png", i+1))
		headImgs[i] = dec(fmt.Sprintf("assets/head%d.png", i+1))
	}
}

// blit copies an RGBA image onto the canvas with its top-left at (x, y).
func blit(c *image.RGBA, img *image.RGBA, x, y int) {
	r := img.Bounds().Add(image.Pt(x, y))
	draw.Draw(c, r, img, img.Bounds().Min, draw.Src)
}

// drawPonderInk replays the saved strokes for one notebook page.
func drawPonderInk(a *App, pond, pg int) {
	c := a.D.Canvas()
	for _, ink := range a.Store.PonderInkFor(pond, pg) {
		for i := 1; i < len(ink.Stroke); i++ {
			Line(c, ink.Stroke[i-1][0], ink.Stroke[i-1][1], ink.Stroke[i][0], ink.Stroke[i][1], 5, 0)
		}
	}
}

// RenderDeckCard draws pondering card i full-screen (deck level). The ink
// already written on the card face (notebook page 0) shows here too — the
// deck view and the notebook's first page are the same physical object.
func RenderDeckCard(a *App, i int) {
	DrawStatusBar(a)
	blit(a.D.Canvas(), cardImgs[i], 0, StatusBarH)
	drawPonderInk(a, i, 0)
}

// RenderNotebookPage draws notebook page pg of pondering pond.
func RenderNotebookPage(a *App, pond, pg int) {
	c := a.D.Canvas()
	DrawStatusBar(a)
	if pg == 0 {
		blit(c, cardImgs[pond], 0, StatusBarH)
		drawPonderInk(a, pond, 0)
		return
	}
	// sticky header: the part of the pondering that holds across every page
	blit(c, headImgs[pond], 0, StatusBarH)
	top := StatusBarH + headImgs[pond].Bounds().Dy()

	// faint prompt — so the page never reads as blank
	prompt := ponderings[pond].Prompts[pg-1]
	DrawStringTop(c, BodyIt, prompt, 70, top+18, 150)

	// ruled writing area
	writeTop := top + 18 + Body.Line + 18
	bottom := a.H - ChromeH - 10
	for y := writeTop + 56; y < bottom; y += 88 {
		HLine(c, 70, a.W-70, y, 1, 210)
	}
	drawPonderInk(a, pond, pg)
}

// RenderDeckCover draws the level-0 preview of the deck: the stack motif
// and the five thread titles, so the cover answers "what's alive in here?"
// before you commit a tap.
func RenderDeckCover(a *App, r image.Rectangle) {
	c := a.D.Canvas()
	cx := r.Min.X + r.Dx()/2
	y := r.Min.Y + 46

	title := "PONDERINGS"
	DrawTracked(c, H1, title, cx-MeasureTracked(H1, title, 10)/2, y, 0, 10)
	y += H1.Line + 4
	sub := "FIVE LIVE THREADS · A DECK, NOT AN INBOX"
	DrawTracked(c, Small, sub, cx-MeasureTracked(Small, sub, 3)/2, y, 90, 3)
	y += Small.Line + 26

	// the stack motif: five offset card outlines
	sw, sh := 320, 60
	sx := cx - sw/2 - 2*10
	for i := 0; i < 5; i++ {
		StrokeRect(c, image.Rect(sx+i*10, y+i*8, sx+i*10+sw, y+i*8+sh), 2, uint8(40+i*30))
	}
	y += sh + 4*8 + 40

	HLine(c, r.Min.X+60, r.Max.X-60, y, 1, 0)
	y += 28

	for i, p := range ponderings {
		numeral := fmt.Sprintf("№ %d", i+1)
		DrawStringTop(c, H2, numeral, r.Min.X+70, y+4, 130)
		DrawStringTop(c, Bold, p.Title, r.Min.X+190, y, 0)
		y += Bold.Line
		DrawStringTop(c, BodyIt, p.Gist, r.Min.X+190, y, 90)
		age := p.Age
		touches := a.Store.PonderTouches(i)
		if touches > 0 {
			age = fmt.Sprintf("%s · %d marks", p.Age, touches)
		}
		DrawStringTop(c, Small, age, r.Max.X-70-Measure(Small, age), y+6, 120)
		y += Body.Line + 22
	}

	// the deck's contract, so the cover never reads as an empty menu
	fy := r.Max.Y - 70
	HLine(c, r.Min.X+60, r.Max.X-60, fy-14, 1, 190)
	foot := "ORDERED BY LAST TOUCH · STALE THREADS FOLD INTO THE DIGEST"
	DrawTracked(c, Small, foot, cx-MeasureTracked(Small, foot, 2)/2, fy, 120, 2)
}

// ---------------------------------------------------------------- ink layer

// InkLayer captures freehand pen strokes on a notebook page: live A2 ink
// while drawing, one committed stroke per pen-lift, stored via the callback.
type InkLayer struct {
	Area   image.Rectangle // writable region
	Commit func(stroke [][2]int)
	Erase  func(x, y int) bool // pen eraser end: remove ink near a point
	erased bool

	cur   [][2]int
	last  [2]int
	dirty image.Rectangle
	flush time.Time
}

func (l *InkLayer) Touch(a *App, t Touch) {
	if t.Eraser && l.Erase != nil {
		l.cur = nil
		if l.Erase(t.X, t.Y) {
			l.erased = true
		}
		if t.Kind == TouchUp && l.erased {
			l.erased = false
			a.Render(RefreshAuto)
		}
		return
	}
	switch t.Kind {
	case TouchDown:
		l.cur = nil
		if t.Pen && image.Pt(t.X, t.Y).In(l.Area) { // the pen writes; fingers only tap and swipe
			l.cur = [][2]int{{t.X, t.Y}}
			l.last = [2]int{t.X, t.Y}
		}
	case TouchMove:
		if l.cur == nil {
			return
		}
		x := clamp(t.X, l.Area.Min.X, l.Area.Max.X-1)
		y := clamp(t.Y, l.Area.Min.Y, l.Area.Max.Y-1)
		if abs(x-l.last[0])+abs(y-l.last[1]) < 3 {
			return // jitter filter
		}
		Line(a.D.Canvas(), l.last[0], l.last[1], x, y, 5, 0)
		seg := image.Rect(l.last[0], l.last[1], x, y).Canon().Inset(-8)
		l.dirty = l.dirty.Union(seg)
		if time.Since(l.flush) >= 60*time.Millisecond {
			a.D.Refresh(l.dirty, RefreshPen)
			l.dirty = image.Rectangle{}
			l.flush = time.Now()
		}
		l.cur = append(l.cur, [2]int{x, y})
		l.last = [2]int{x, y}
	case TouchUp:
		if l.cur == nil {
			return
		}
		if len(l.cur) > 1 {
			l.Commit(l.cur)
		}
		l.cur = nil
		if !l.dirty.Empty() {
			a.D.Refresh(l.dirty, RefreshPen)
			l.dirty = image.Rectangle{}
		}
		a.D.Refresh(l.Area, RefreshAuto) // settle pass for clean grayscale ink
	}
}
