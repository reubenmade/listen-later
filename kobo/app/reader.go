package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
)

// Reader layout: font, size, line spacing, margins. ONE settings object is
// shared by every client (this app, the web reader) through the server's
// /api/kobo/settings, as small integer steps rather than pixels — each medium
// maps a step to what reads well on its own screen. Keys and ranges:
//
//	font    "literata" (serif, default) | "atkinson" (humanist sans) | "go"
//	size    1..7, default 4
//	line    1..5, default 3   (line spacing)
//	margin  1..5, default 3
//	justify bool              (accepted and kept; not rendered on e-ink yet)
//	bionic  bool              bold word openings as fixation points (bionic.go)

//go:embed fonts/*.ttf
var fontFS embed.FS

type ReaderSettings struct {
	Font    string `json:"font"`
	Size    int    `json:"size"`
	Line    int    `json:"line"`
	Margin  int    `json:"margin"`
	Justify bool   `json:"justify"`
	Bionic  bool   `json:"bionic"`
}

func defaultReader() ReaderSettings {
	return ReaderSettings{Font: "literata", Size: 4, Line: 3, Margin: 3}
}

func (r *ReaderSettings) normalise() {
	d := defaultReader()
	if r.Font != "literata" && r.Font != "atkinson" && r.Font != "go" {
		r.Font = d.Font
	}
	if r.Size < 1 || r.Size > 7 {
		r.Size = d.Size
	}
	if r.Line < 1 || r.Line > 5 {
		r.Line = d.Line
	}
	if r.Margin < 1 || r.Margin > 5 {
		r.Margin = d.Margin
	}
}

// Step -> pixels on the 300ppi Libra Colour panel.
var (
	rdSizePx   = []float64{0, 26, 29, 32, 35, 38, 42, 47}
	rdLineMul  = []float64{0, 1.18, 1.28, 1.38, 1.52, 1.7}
	rdMarginPx = []int{0, 36, 54, 70, 96, 130}
	fontNames  = []struct{ ID, Label string }{{"literata", "Literata"}, {"atkinson", "Atkinson"}, {"go", "Go Sans"}}
)

// settingsFile is what lives on the card: the settings, when they were last
// changed, and whether that change still has to reach the server.
type settingsFile struct {
	Reader ReaderSettings `json:"reader"`
	TS     string         `json:"ts"`
	Dirty  bool           `json:"dirty"`
}

var (
	RS         = defaultReader()
	rsTS       string
	rsDirty    bool
	rsPath     string
	rdBody     Face    // body text in the reader
	rdBodyBold Face    // its bold, for bionic reading's word openings
	rdHead     Face    // headings in the reader (level 2)
	rdHeads    [4]Face // by heading level 1..3 (index 0 unused)
	rdFaceKey  string
	fontCache  = map[string][]byte{}
)

func fontBytes(id string, bold bool) []byte {
	name := map[string][2]string{
		"literata": {"fonts/Literata-Regular.ttf", "fonts/Literata-Bold.ttf"},
		"atkinson": {"fonts/AtkinsonHyperlegible-Regular.ttf", "fonts/AtkinsonHyperlegible-Bold.ttf"},
	}[id]
	if name[0] == "" {
		if bold {
			return gobold.TTF
		}
		return goregular.TTF
	}
	file := name[0]
	if bold {
		file = name[1]
	}
	if b, ok := fontCache[file]; ok {
		return b
	}
	b, err := fontFS.ReadFile(file)
	if err != nil {
		log.Printf("reader: font %s: %v — falling back to Go", file, err)
		if bold {
			return gobold.TTF
		}
		return goregular.TTF
	}
	fontCache[file] = b
	return b
}

// applyReader rebuilds the reader faces for the current settings.
// rdSup is the small face note references are set in.
var rdSup Face

func applyReader() {
	RS.normalise()
	key := fmt.Sprintf("%s/%d/%d", RS.Font, RS.Size, RS.Line)
	if key == rdFaceKey {
		return
	}
	rdFaceKey = key
	px := rdSizePx[RS.Size]
	line := int(px*rdLineMul[RS.Line] + 0.5)
	rdBody = mustFace(fontBytes(RS.Font, false), px)
	rdBody.Line = line
	rdBodyBold = mustFace(fontBytes(RS.Font, true), px)
	rdBodyBold.Line, rdBodyBold.Asc = line, rdBody.Asc
	rdSup = mustFace(fontBytes(RS.Font, false), px*0.62) // note numbers, raised
	// Part > chapter > section: each a clear step down, all above body size.
	for lvl, mul := range []float64{0, 1.5, 1.25, 1.1} {
		if lvl == 0 {
			continue
		}
		f := mustFace(fontBytes(RS.Font, true), px*mul)
		f.Line = int(px*mul*rdLineMul[RS.Line] + 0.5)
		rdHeads[lvl] = f
	}
	rdHead = rdHeads[2]
}

// LoadReaderSettings reads <data>/settings.json (missing = defaults).
func LoadReaderSettings(dataDir string) {
	rsPath = filepath.Join(dataDir, "settings.json")
	var f settingsFile
	if data, err := os.ReadFile(rsPath); err == nil && json.Unmarshal(data, &f) == nil {
		RS, rsTS, rsDirty = f.Reader, f.TS, f.Dirty
	}
	applyReader()
}

func saveReaderSettings() {
	if rsPath == "" {
		return
	}
	data, _ := json.MarshalIndent(settingsFile{Reader: RS, TS: rsTS, Dirty: rsDirty}, "", " ")
	if err := writeFileAtomic(rsPath, data); err != nil {
		log.Printf("reader: save settings: %v", err)
	}
}

// setReader applies a local change: it becomes the newest version and is
// pushed at the next sync.
func setReader(rs ReaderSettings) {
	RS = rs
	rsTS = time.Now().UTC().Format(time.RFC3339)
	rsDirty = true
	applyReader()
	saveReaderSettings()
}

// adoptServerReader takes the server's settings when they are newer than ours
// (changed on another device). Returns true if the layout changed.
func adoptServerReader(raw json.RawMessage, ts string) bool {
	if rsDirty || ts == "" || ts <= rsTS || len(raw) == 0 {
		return false
	}
	rs := RS
	if json.Unmarshal(raw, &rs) != nil {
		return false
	}
	rs.normalise()
	changed := rs != RS
	RS, rsTS = rs, ts
	applyReader()
	saveReaderSettings()
	return changed
}

// ------------------------------------------------------------ layout panel

// LayoutPanel is the "Aa" sheet: steppers for size / line spacing / margins,
// a font picker, the bionic reading switch and a live sample. Every change re-flows the open document
// around the block you were on (App.OnLayoutChange).
type LayoutPanel struct {
	rect image.Rectangle
	btns []*Button
}

func NewLayoutPanel(a *App) *LayoutPanel {
	return &LayoutPanel{rect: image.Rect(0, a.H-960, a.W, a.H)}
}

func (m *LayoutPanel) Rect() image.Rectangle { return m.rect }

// Reshape: the "Aa" sheet sits along the bottom of whichever shape.
func (m *LayoutPanel) Reshape(a *App) Modal { return NewLayoutPanel(a) }

func (m *LayoutPanel) change(a *App, f func(rs *ReaderSettings)) {
	rs := RS
	f(&rs)
	rs.normalise()
	if rs == RS {
		return
	}
	setReader(rs)
	if a.OnLayoutChange != nil {
		a.OnLayoutChange()
	}
	a.Render(RefreshAuto)
}

func (m *LayoutPanel) Render(a *App) {
	c := a.D.Canvas()
	r := m.rect
	FillRect(c, r, 255)
	FillRect(c, image.Rect(0, r.Min.Y, a.W, r.Min.Y+5), 0)
	x0, x1 := ccM, a.W-ccM
	y := r.Min.Y + 30
	DrawStringTop(c, H2, "READING LAYOUT", x0, y, 0)
	m.btns = []*Button{{R: image.Rect(x1-170, y-8, x1, y+62), Label: "done", OnTap: func() { a.CloseModal() }}}
	y += 96

	// font picker
	gap := 20
	fw := (x1 - x0 - 2*gap) / 3
	for i, f := range fontNames {
		f := f
		b := &Button{R: image.Rect(x0+i*(fw+gap), y, x0+i*(fw+gap)+fw, y+90), Label: f.Label,
			Fill: RS.Font == f.ID, Bold: RS.Font == f.ID,
			OnTap: func() { m.change(a, func(rs *ReaderSettings) { rs.Font = f.ID }) }}
		m.btns = append(m.btns, b)
	}
	y += 120

	// steppers
	step := func(label string, val, max int, set func(rs *ReaderSettings, v int)) {
		DrawStringTop(c, Body, label, x0, y+18, 0)
		bx := x0 + 360
		m.btns = append(m.btns,
			&Button{R: image.Rect(bx, y, bx+130, y+84), Label: "–", Bold: true,
				OnTap: func() { m.change(a, func(rs *ReaderSettings) { set(rs, val-1) }) }},
			&Button{R: image.Rect(x1-130, y, x1, y+84), Label: "+", Bold: true,
				OnTap: func() { m.change(a, func(rs *ReaderSettings) { set(rs, val+1) }) }})
		// pips between the buttons show where you are in the range
		px0, px1 := bx+160, x1-160
		for i := 1; i <= max; i++ {
			cx := px0 + (px1-px0)*(i-1)/(max-1)
			if i == val {
				fillCircle(c, cx, y+42, 16, 0)
			} else {
				Circle(c, cx, y+42, 9, 2, 0)
			}
		}
		y += 108
	}
	clampSet := func(lo, hi int, f func(rs *ReaderSettings, v int)) func(rs *ReaderSettings, v int) {
		return func(rs *ReaderSettings, v int) { f(rs, clamp(v, lo, hi)) }
	}
	step("Text size", RS.Size, 7, clampSet(1, 7, func(rs *ReaderSettings, v int) { rs.Size = v }))
	step("Line spacing", RS.Line, 5, clampSet(1, 5, func(rs *ReaderSettings, v int) { rs.Line = v }))
	step("Margins", RS.Margin, 5, clampSet(1, 5, func(rs *ReaderSettings, v int) { rs.Margin = v }))

	// bionic reading: off | on, a pair like the font picker
	DrawStringTop(c, Body, "Bionic reading", x0, y+18, 0)
	bx, bw := x0+360, (x1-x0-360-gap)/2
	for i, on := range []bool{false, true} {
		on := on
		lbl := "Off"
		if on {
			lbl = "On"
		}
		m.btns = append(m.btns, &Button{R: image.Rect(bx+i*(bw+gap), y, bx+i*(bw+gap)+bw, y+84), Label: lbl,
			Fill: RS.Bionic == on, Bold: RS.Bionic == on,
			OnTap: func() { m.change(a, func(rs *ReaderSettings) { rs.Bionic = on }) }})
	}
	y += 108

	// live sample in the chosen face, at the chosen margins
	HLine(c, x0, x1, y+4, 2, 140)
	y += 24
	mx := rdMarginPx[RS.Margin]
	sample := "The quick brown fox jumps over the lazy dog, then settles in to read for an hour without once reaching for a phone."
	words, _ := LayoutWordsBy(rdBody, sample, mx, y, a.W-2*mx, bodyMeasure)
	for _, w := range words {
		if w.R.Max.Y > r.Max.Y-16 {
			break
		}
		drawBody(c, w.S, w.R.Min.X+Measure(rdBody, " ")/2, w.B, 0)
	}
	for _, b := range m.btns {
		b.Draw(c)
	}
}

func (m *LayoutPanel) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	if !image.Pt(t.X, t.Y).In(m.rect) {
		a.CloseModal()
		return
	}
	hitButtons(a, t, m.btns)
}

// ------------------------------------------------------------ list sheet

// ListSheet is a simple paged menu: the document menu and the contents list.
type ListSheet struct {
	title string
	items []sheetItem
	page  int
	rect  image.Rectangle
	btns  []*Button
}

type sheetItem struct {
	Label string
	Sub   string
	OnTap func()
	// Draw, when set, paints the row itself (Label and Sub are not drawn).
	Draw func(c *image.RGBA, row image.Rectangle)
}

const sheetPerPage = 9

func NewListSheet(a *App, title string, items []sheetItem) *ListSheet {
	n := min(len(items), sheetPerPage)
	h := 150 + n*104 + 30
	if len(items) > sheetPerPage {
		h += 100
	}
	return &ListSheet{title: title, items: items, rect: image.Rect(0, a.H-h, a.W, a.H)}
}

func (m *ListSheet) Rect() image.Rectangle { return m.rect }

// Reshape keeps the items and the page; the sheet sits along the new bottom.
func (m *ListSheet) Reshape(a *App) Modal {
	n := NewListSheet(a, m.title, m.items)
	n.page = m.page
	return n
}

func (m *ListSheet) Render(a *App) {
	c := a.D.Canvas()
	r := m.rect
	FillRect(c, r, 255)
	FillRect(c, image.Rect(0, r.Min.Y, a.W, r.Min.Y+5), 0)
	x0, x1 := ccM, a.W-ccM
	y := r.Min.Y + 30
	DrawStringTop(c, H2, fitText(H2, m.title, x1-x0-200), x0, y, 0)
	m.btns = []*Button{{R: image.Rect(x1-170, y-8, x1, y+62), Label: "close", OnTap: func() { a.CloseModal() }}}
	y += 100
	end := min(len(m.items), (m.page+1)*sheetPerPage)
	for _, it := range m.items[m.page*sheetPerPage : end] {
		it := it
		row := image.Rect(x0, y, x1, y+92)
		StrokeRect(c, row, 2, 0)
		if it.Draw != nil {
			it.Draw(c, row)
		} else {
			DrawStringTop(c, Body, fitText(Body, it.Label, row.Dx()-60-Measure(Small, it.Sub)), row.Min.X+24, y+22, 0)
		}
		if it.Sub != "" && it.Draw == nil {
			DrawStringTop(c, Small, it.Sub, row.Max.X-24-Measure(Small, it.Sub), y+30, 100)
		}
		m.btns = append(m.btns, &Button{R: row, OnTap: it.OnTap})
		y += 104
	}
	for _, b := range m.btns[:1] {
		b.Draw(c)
	}
	if len(m.items) > sheetPerPage {
		pages := (len(m.items) + sheetPerPage - 1) / sheetPerPage
		prev := &Button{R: image.Rect(x0, y+6, x0+220, y+86), Label: "‹ prev", OnTap: func() {
			m.page = (m.page + pages - 1) % pages
			a.Render(RefreshAuto)
		}}
		next := &Button{R: image.Rect(x1-220, y+6, x1, y+86), Label: "next ›", OnTap: func() {
			m.page = (m.page + 1) % pages
			a.Render(RefreshAuto)
		}}
		prev.Draw(c)
		next.Draw(c)
		lbl := fmt.Sprintf("%d / %d", m.page+1, pages)
		DrawStringTop(c, Body, lbl, a.W/2-Measure(Body, lbl)/2, y+24, 0)
		m.btns = append(m.btns, prev, next)
	}
}

func (m *ListSheet) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	p := image.Pt(t.X, t.Y)
	if !p.In(m.rect) {
		a.CloseModal()
		return
	}
	for _, b := range m.btns {
		if b.OnTap != nil && p.In(b.R) {
			InvertRect(a.D.Canvas(), b.R)
			a.D.Refresh(b.R, RefreshFast)
			b.OnTap()
			return
		}
	}
}
