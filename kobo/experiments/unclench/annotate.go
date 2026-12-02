package main

import (
	"image"
	"log"
	"strconv"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Annotation gestures, ported from app/article.go:
//
//   - drag across words        → selection (inverted live) → highlight popover
//   - tap a highlighted word   → its note editor
//   - tap a sidenote number    → the note in a popover
//   - tap a card / level / tab → descend
//   - pen stroke in the gutter → margin ink, saved per page

func (rd *Reader) wordAt(pt image.Point) *LWord {
	pg := rd.page()
	for i := range pg.Words {
		if pt.In(pg.Words[i].R) {
			return &pg.Words[i]
		}
	}
	return nil
}

// noteAt returns the sidenote id if pt is on a superscript reference.
func (rd *Reader) noteAt(pt image.Point) string {
	w := rd.wordAt(pt)
	if w == nil {
		return ""
	}
	x := w.R.Min.X + (w.R.Dx()-wordW(*w))/2
	for _, f := range w.Frags {
		if f.Sup && pt.X >= x-6 && pt.X <= x+f.W+10 {
			return f.Note
		}
		x += f.W
	}
	return ""
}

func (rd *Reader) inGutter(pt image.Point) bool {
	return pt.X >= gutterX-10 && pt.Y >= topY-20 && pt.Y <= bottomY+20
}

func (rd *Reader) selRange() (int, int) {
	lo, hi := rd.selAnchor, rd.selCur
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi
}

// nearestWord finds the selectable word closest to y on this page — the
// anchor for margin ink written beside it.
func (rd *Reader) nearestWord(y int) int {
	best, bestD := 0, 1<<30
	for _, w := range rd.page().Words {
		if w.Idx < 0 {
			continue
		}
		d := abs((w.R.Min.Y+w.R.Max.Y)/2 - y)
		if d < bestD {
			best, bestD = w.Idx, d
		}
	}
	return best
}

func (rd *Reader) annotateTouch(t kit.Touch) {
	pt := image.Pt(t.X, t.Y)
	switch t.Kind {
	case kit.TouchDown:
		rd.downAt = pt
		rd.dragging = false
		if rd.inGutter(pt) {
			rd.inkCur = [][2]int{{t.X, t.Y}}
			rd.inkLast = [2]int{t.X, t.Y}
			rd.selAnchor = -1
			return
		}
		if w := rd.wordAt(pt); w != nil && w.Idx >= 0 {
			rd.selAnchor, rd.selCur = w.Idx, w.Idx
		} else {
			rd.selAnchor = -1
		}

	case kit.TouchMove:
		if rd.inkCur != nil {
			rd.inkMove(t)
			return
		}
		if rd.selAnchor < 0 {
			return
		}
		d := pt.Sub(rd.downAt)
		if !rd.dragging && d.X*d.X+d.Y*d.Y < 30*30 {
			return
		}
		if !rd.dragging {
			// only start selecting once the drag reaches a *different* word:
			// stylus taps skitter a few px and must still read as taps
			w := rd.wordAt(pt)
			if w == nil || w.Idx < 0 || w.Idx == rd.selAnchor {
				return
			}
			rd.dragging = true
			rd.flipSel(rd.selAnchor, rd.selAnchor)
		}
		if w := rd.wordAt(pt); w != nil && w.Idx >= 0 && w.Idx != rd.selCur {
			old := rd.selCur
			rd.selCur = w.Idx
			rd.updateSelDelta(old)
		}

	case kit.TouchUp:
		if rd.inkCur != nil {
			rd.inkUp()
			return
		}
		if rd.dragging && rd.selAnchor >= 0 {
			rd.dragging = false
			lo, hi := rd.selRange()
			rd.showHighlightPopover(lo, hi)
			return
		}
		rd.selAnchor = -1
		rd.tap(pt)
	}
}

// tap resolves a plain tap: sidenote, card, highlight — in that order.
func (rd *Reader) tap(pt image.Point) {
	if id := rd.noteAt(pt); id != "" {
		rd.showNote(id, pt)
		return
	}
	for _, h := range rd.page().Hits {
		if h.Kind == "flow" && pt.In(h.R) {
			rd.descend(h.ID)
			return
		}
	}
	if w := rd.wordAt(pt); w != nil && w.Idx >= 0 {
		for _, h := range rd.store.ForFlow(rd.top().Flow) {
			if w.Idx >= h.Start && w.Idx <= h.End {
				rd.openNoteEditor(h)
				return
			}
		}
	}
}

// flipSel inverts words in [lo,hi] and refreshes them (DU).
func (rd *Reader) flipSel(lo, hi int) {
	var union image.Rectangle
	for _, w := range rd.page().Words {
		if w.Idx >= lo && w.Idx <= hi {
			kit.InvertRect(rd.c, w.R)
			union = union.Union(w.R)
		}
	}
	if !union.Empty() {
		rd.refresh(union, kit.RefreshFast)
	}
}

// updateSelDelta flips only the words whose selection state changed.
func (rd *Reader) updateSelDelta(oldCur int) {
	lo, hi := rd.selRange()
	oldLo, oldHi := rd.selAnchor, oldCur
	if oldLo > oldHi {
		oldLo, oldHi = oldHi, oldLo
	}
	var union image.Rectangle
	for _, w := range rd.page().Words {
		was := w.Idx >= oldLo && w.Idx <= oldHi
		is := w.Idx >= lo && w.Idx <= hi
		if was != is {
			kit.InvertRect(rd.c, w.R)
			union = union.Union(w.R)
		}
	}
	if !union.Empty() {
		rd.refresh(union, kit.RefreshFast)
	}
}

// ------------------------------------------------------------ margin ink

func (rd *Reader) inkMove(t kit.Touch) {
	x := kit.Clamp(t.X, gutterX-10, rd.W-8)
	y := kit.Clamp(t.Y, topY, bottomY)
	if abs(x-rd.inkLast[0])+abs(y-rd.inkLast[1]) < 3 {
		return
	}
	kit.ThickLine(rd.c, rd.inkLast[0], rd.inkLast[1], x, y, 4, 0)
	seg := image.Rect(rd.inkLast[0], rd.inkLast[1], x, y).Canon().Inset(-8)
	rd.inkDirty = rd.inkDirty.Union(seg)
	if time.Since(rd.inkFlush) >= 60*time.Millisecond {
		rd.refresh(rd.inkDirty, kit.RefreshPen)
		rd.inkDirty = image.Rectangle{}
		rd.inkFlush = time.Now()
	}
	rd.inkCur = append(rd.inkCur, [2]int{x, y})
	rd.inkLast = [2]int{x, y}
}

func (rd *Reader) inkUp() {
	if len(rd.inkCur) > 1 {
		t := rd.top()
		rd.store.AddMargin(MarginInk{Flow: t.Flow, Page: t.Page, Anchor: rd.nearestWord(rd.inkCur[0][1]), Stroke: rd.inkCur})
	}
	rd.inkCur = nil
	if !rd.inkDirty.Empty() {
		rd.refresh(rd.inkDirty, kit.RefreshPen)
		rd.inkDirty = image.Rectangle{}
	}
	// settle pass so A2-rendered ink gets a clean grayscale redraw
	rd.refresh(image.Rect(gutterX-16, topY, rd.W, bottomY), kit.RefreshAuto)
}

// -------------------------------------------------------------- sidenotes

func (rd *Reader) showNote(id string, at image.Point) {
	runs, ok := rd.d.Notes[id]
	if !ok {
		return
	}
	l := &lb{d: rd.d, flow: &Flow{}}
	ps := l.text(runs, kit.Body, 0, 0, 760-64, false, false, false)
	title := "NOTE " + strconv.Itoa(rd.d.NoteNumber(id))
	anchor := image.Rect(at.X, at.Y-10, at.X, at.Y+10)
	rd.ShowModal(NewTextPopover(rd, title, ps, anchor))
}

// ------------------------------------------------------- highlight popover

var lastHlColor = 0

type hlPopover struct {
	lo, hi   int
	rect     image.Rectangle
	swatches []image.Rectangle
	btns     []*Button
	save     func(colorName string, note *Note)
}

func (rd *Reader) showHighlightPopover(lo, hi int) {
	var selR image.Rectangle
	for _, w := range rd.page().Words {
		if w.Idx >= lo && w.Idx <= hi {
			selR = selR.Union(w.R)
		}
	}
	const pw, ph = 640, 262
	px := kit.Clamp(selR.Min.X+selR.Dx()/2-pw/2, 20, rd.W-20-pw)
	py := selR.Max.Y + 16
	if py+ph > bottomY {
		py = selR.Min.Y - ph - 16
	}
	if py < topY {
		py = topY
	}
	m := &hlPopover{lo: lo, hi: hi, rect: image.Rect(px, py, px+pw, py+ph)}
	flow := rd.top().Flow
	m.save = func(colorName string, note *Note) {
		rd.store.Add(Highlight{Flow: flow, Start: lo, End: hi, Text: rd.flow(flow).Text(lo, hi), Color: colorName, Note: note})
		rd.selAnchor = -1
		rd.CloseModal()
	}
	const sw = 92
	for i := range hlPalette {
		x := px + 28 + i*(sw+28)
		m.swatches = append(m.swatches, image.Rect(x, py+24, x+sw, py+24+sw))
	}
	by := py + 24 + sw + 24
	m.btns = []*Button{
		{R: image.Rect(px+28, by, px+28+300, by+90), Label: "+ note", Bold: true, Fill: true, OnTap: func() {
			pen := NewPenPad(rd, "Pen note", nil, func() {
				rd.ShowModal(NewKeyboard(rd, "Typed note", func(text string) {
					if text == "" {
						rd.selAnchor = -1
						rd.Render(kit.RefreshAuto)
						return
					}
					m.save("", &Note{Type: "text", Text: text})
				}))
			}, nil, func(strokes [][][2]int) {
				if strokes == nil {
					rd.selAnchor = -1
					rd.Render(kit.RefreshAuto)
					return
				}
				m.save("", &Note{Type: "pen", Strokes: strokes})
			})
			rd.ShowModal(pen)
		}},
		{R: image.Rect(px+pw-28-90, by, px+pw-28, by+90), Label: "x", OnTap: func() {
			rd.selAnchor = -1
			rd.CloseModal()
		}},
	}
	log.Printf("ui: highlight popover for words %d..%d", lo, hi)
	rd.ShowModal(m)
}

func (m *hlPopover) Rect() image.Rectangle { return m.rect }

func (m *hlPopover) Render(rd *Reader) {
	c := rd.c
	kit.FillRect(c, m.rect.Inset(-4), 255)
	kit.Frame(c, m.rect.Min.X, m.rect.Min.Y, m.rect.Dx(), m.rect.Dy(), 4, 0)
	kit.DrawStringTop(c, kit.Small, "tap a colour to highlight", m.rect.Min.X+28, m.rect.Max.Y-118, 100)
	for i, r := range m.swatches {
		kit.FillRGB(c, r, hlPalette[i].C)
		kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 2, 0)
		if i == lastHlColor {
			rr := r.Inset(-8)
			kit.Frame(c, rr.Min.X, rr.Min.Y, rr.Dx(), rr.Dy(), 5, 0)
		}
	}
	for _, b := range m.btns {
		b.Draw(c)
	}
}

func (m *hlPopover) Touch(rd *Reader, t kit.Touch) {
	if t.Kind != kit.TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	for i, r := range m.swatches {
		if pt.In(r.Inset(-8)) {
			lastHlColor = i
			m.save(hlPalette[i].Name, nil)
			return
		}
	}
	if hitButtons(rd, t, m.btns) {
		return
	}
	if !pt.In(m.rect) {
		rd.selAnchor = -1
		rd.CloseModal()
	}
}

// openNoteEditor opens the pen pad (or keyboard for typed notes) on an
// existing highlight, pre-filled, with Del to remove the highlight.
func (rd *Reader) openNoteEditor(h Highlight) {
	title := h.Text
	if len([]rune(title)) > 42 {
		title = string([]rune(title)[:39]) + "…"
	}
	title = "“" + title + "”"

	var initial [][][2]int
	initText := ""
	if h.Note != nil {
		if h.Note.Type == "pen" {
			initial = h.Note.Strokes
		} else {
			initText = h.Note.Text
		}
	}
	del := func() {
		rd.store.Delete(h.ID)
		rd.CloseModal()
	}
	saveText := func(text string) {
		if text == "" {
			rd.Render(kit.RefreshAuto)
			return
		}
		h.Note = &Note{Type: "text", Text: text}
		rd.store.Update(h)
	}
	openKb := func() {
		kb := NewKeyboard(rd, title, saveText)
		kb.Text = initText
		rd.ShowModal(kb)
	}
	openPen := func() {
		pen := NewPenPad(rd, title, initial, openKb, del, func(strokes [][][2]int) {
			if strokes == nil {
				rd.Render(kit.RefreshAuto)
				return
			}
			if len(strokes) == 0 {
				h.Note = nil
			} else {
				h.Note = &Note{Type: "pen", Strokes: strokes}
			}
			rd.store.Update(h)
		})
		rd.ShowModal(pen)
	}
	if h.Note != nil && h.Note.Type == "text" {
		openKb()
	} else {
		openPen()
	}
}
