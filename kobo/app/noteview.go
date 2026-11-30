package main

import (
	"image"
	"strings"
)

// NoteView is the note that belongs to a highlight: what it says, set as
// paragraphs, with the ways to add to it — speak (mic), type (the keys dock
// under it), or write by hand (the pen pad). It is also where a highlight's
// colour is changed and the highlight removed. Opened by tapping a
// highlight, with the pen's side button held or not.
//
// A note is one text, however long; Return starts a new paragraph. Editing
// is at the end of the text (there is no cursor to place).
type NoteView struct {
	art  *Article
	h    Highlight
	text string
	orig string

	rect     image.Rectangle
	keys     *Keys // nil while the keyboard is put away
	mic      dictation
	btns     []*Button
	swatches []image.Rectangle
	body     image.Rectangle
	back     int // lines scrolled back from the end
	overflow bool
}

func (s *Article) openNote(a *App, h Highlight) {
	n := &NoteView{art: s, h: h}
	if h.Note != nil {
		n.text = h.Note.Text
	}
	n.orig = n.text
	n.rect = image.Rect(0, a.H*20/100, a.W, a.H)
	a.ShowModal(n)
}

func (n *NoteView) Rect() image.Rectangle { return n.rect }

func (n *NoteView) strokes() [][][2]int {
	if n.h.Note != nil {
		return n.h.Note.Strokes
	}
	return nil
}

// save writes the note back to the highlight if anything changed.
func (n *NoteView) save(a *App) {
	text := strings.TrimSpace(n.text)
	if text == strings.TrimSpace(n.orig) {
		return
	}
	n.setNote(a, text, n.strokes())
	n.orig = text
}

func (n *NoteView) setNote(a *App, text string, strokes [][][2]int) {
	switch {
	case text == "" && len(strokes) == 0:
		n.h.Note = nil
	case text == "":
		n.h.Note = &Note{Type: "pen", Strokes: strokes}
	default:
		n.h.Note = &Note{Type: "text", Text: text, Strokes: strokes}
	}
	a.Store.Update(n.h)
}

func (n *NoteView) close(a *App) {
	n.mic.end()
	n.save(a)
	a.CloseModal()
}

func (n *NoteView) repaint(a *App) {
	if a.modal != Modal(n) {
		return
	}
	n.Render(a)
	a.D.Refresh(n.rect, RefreshAuto)
}

func (n *NoteView) showKeys(a *App, on bool) {
	if !on {
		n.keys = nil
		return
	}
	k := NewKeys(a)
	k.ShowMic = false // the mic has its own button here
	k.layout(a)
	k.NeedSpace = func() bool { return textNeedsSpace(n.text) }
	k.OnText = func(s string) image.Rectangle {
		n.text += s
		n.back = 0
		return n.drawBody(a)
	}
	k.OnSwap = func(cnt int, s string) image.Rectangle {
		r := []rune(n.text)
		n.text = string(r[:max(len(r)-cnt, 0)]) + s
		return n.drawBody(a)
	}
	k.OnKey = func(code string) image.Rectangle {
		switch code {
		case "bksp":
			if r := []rune(n.text); len(r) > 0 {
				n.text = string(r[:len(r)-1])
			}
		case "enter":
			n.text += "\n"
		}
		n.back = 0
		return n.drawBody(a)
	}
	n.keys = k
}

const (
	noteM    = 56
	noteBarH = 92 // the row of mic / keys / pen under the text
)

func (n *NoteView) Render(a *App) {
	c := a.D.Canvas()
	r := n.rect
	FillRect(c, r, 255)
	HLine(c, 0, a.W, r.Min.Y, 5, 0)
	y := r.Min.Y + 18

	// what the note is about
	quote := strings.Join(strings.Fields(n.h.Text), " ")
	top := y
	y = WrapDrawMax(c, Small, "“"+quote+"”", noteM+18, y, a.W-2*noteM-18-190, 60, 2)
	FillRect(c, image.Rect(noteM, top+4, noteM+4, y-2), 0)
	n.btns = []*Button{{R: image.Rect(a.W-noteM-160, r.Min.Y+14, a.W-noteM, r.Min.Y+78), Label: "done", Bold: true,
		OnTap: func() { n.close(a) }}}
	y = max(y, r.Min.Y+84) + 10

	// the highlight itself: colour, remove
	n.swatches = n.swatches[:0]
	x := noteM
	for _, p := range hlPalette {
		box := image.Rect(x, y, x+46, y+46)
		FillRGB(c, box, p.C)
		w := 1
		if p.Name == n.h.Color {
			w = 4
		}
		StrokeRect(c, box, w, 0)
		n.swatches = append(n.swatches, box)
		x += 46 + 14
	}
	rm := "remove highlight"
	rw := Measure(Small, rm)
	n.btns = append(n.btns, &Button{R: image.Rect(a.W-noteM-rw-36, y-4, a.W-noteM, y+50), Label: "", OnTap: func() {
		n.mic.end()
		a.Store.Delete(n.h.ID)
		a.CloseModal()
	}})
	y += 46 + 16
	HLine(c, noteM, a.W-noteM, y, 1, 150)

	// the bar under the text, then the keys if they are out
	bottom := r.Max.Y
	if n.keys != nil {
		n.keys.Place(a, r.Max.Y-KeysHeight())
		bottom = n.keys.Rect.Min.Y
	}
	bar := image.Rect(0, bottom-noteBarH, a.W, bottom)
	n.body = image.Rect(noteM, y+14, a.W-noteM, bar.Min.Y-8)

	bx := a.W - noteM
	add := func(label string, w int, fill bool, tap func()) {
		n.btns = append(n.btns, &Button{R: image.Rect(bx-w, bar.Min.Y+10, bx, bar.Max.Y-12), Label: label, Fill: fill, OnTap: tap})
		bx -= w + 14
	}
	add("pen", 130, false, func() { n.openPen(a) })
	kl := "keys"
	if n.keys != nil {
		kl = "hide keys"
	}
	add(kl, 190, n.keys != nil, func() {
		n.showKeys(a, n.keys == nil)
		n.repaint(a)
	})
	if Mic != nil && Mic.Available() {
		add("mic", 150, n.mic.phase == 2, func() {
			n.mic.tap(a, func() { n.repaint(a) }, func(words string) {
				if n.text != "" && !strings.HasSuffix(n.text, " ") && !strings.HasSuffix(n.text, "\n") {
					n.text += " "
				}
				n.text += words
				n.back = 0
				n.save(a) // spoken words are not lost to a stray tap
				n.repaint(a)
			})
		})
	}
	for _, b := range n.btns {
		if b.Label != "" {
			b.Draw(c)
		}
	}
	DrawStringTop(c, Small, rm, a.W-noteM-rw-18, n.swatches[0].Min.Y+8, 0)
	status := n.mic.status
	if status == "" && len(n.strokes()) > 0 {
		status = "has a handwritten part — tap pen to see it"
	}
	DrawStringTop(c, Small, fitText(Small, status, bx-noteM), noteM, bar.Min.Y+30, 0)

	n.drawBody(a)
	if n.keys != nil {
		n.keys.Render(a)
	}
}

// drawBody sets the note as paragraphs in the reader's own face, showing
// the end of it when it is longer than the space. Returns the area drawn.
func (n *NoteView) drawBody(a *App) image.Rectangle {
	c := a.D.Canvas()
	FillRect(c, n.body, 255)
	f := rdBody
	gap := f.Line / 2
	type ln struct {
		s   string
		gap bool // a paragraph starts here
	}
	var lines []ln
	paras := strings.Split(n.text, "\n")
	for pi, p := range paras {
		wrapped := wrapLines(f, p, n.body.Dx())
		if len(wrapped) == 0 {
			wrapped = []string{""}
		}
		for i, w := range wrapped {
			lines = append(lines, ln{w, i == 0 && pi > 0})
		}
	}
	if n.text == "" {
		DrawStringTop(c, Body, "Nothing written yet.", n.body.Min.X, n.body.Min.Y+6, 110)
		hint := "Speak (mic), type (keys) or write by hand (pen)."
		DrawStringTop(c, Small, hint, n.body.Min.X, n.body.Min.Y+6+Body.Line+4, 110)
		return n.body
	}
	lines[len(lines)-1].s += "_"
	// how many lines fit, counting from the end (less any scroll back)
	end := len(lines) - min(n.back, len(lines)-1)
	h, first := 0, end
	for first > 0 {
		need := f.Line
		if lines[first-1].gap {
			need += gap
		}
		if h+need > n.body.Dy() {
			break
		}
		h += need
		first--
	}
	n.overflow = first > 0 || end < len(lines)
	y := n.body.Min.Y
	for i := first; i < end; i++ {
		if lines[i].gap && i > first {
			y += gap
		}
		DrawStringTop(c, f, lines[i].s, n.body.Min.X, y, 0)
		y += f.Line
	}
	if first > 0 { // there is more above
		FillRect(c, image.Rect(a.W-noteM+10, n.body.Min.Y, a.W-noteM+14, n.body.Min.Y+40), 0)
	}
	if end < len(lines) {
		FillRect(c, image.Rect(a.W-noteM+10, n.body.Max.Y-40, a.W-noteM+14, n.body.Max.Y), 0)
	}
	return n.body
}

func (n *NoteView) openPen(a *App) {
	n.mic.end()
	n.save(a)
	title := n.h.Text
	if r := []rune(title); len(r) > 42 {
		title = string(r[:39]) + "…"
	}
	pen := NewPenPad(a, "“"+title+"”", n.strokes(), func() { a.ShowModal(n) }, func() {
		a.Store.Delete(n.h.ID)
		a.CloseModal()
	}, func(strokes [][][2]int) {
		if strokes != nil {
			n.setNote(a, strings.TrimSpace(n.text), strokes)
		}
		a.ShowModal(n)
	})
	a.ShowModal(pen)
}

// Type takes a key press from an external keyboard.
func (n *NoteView) Type(a *App, text, key string) {
	switch key {
	case "esc":
		n.close(a)
		return
	case "enter":
		n.text += "\n"
	case "backspace", "delete":
		if r := []rune(n.text); len(r) > 0 {
			n.text = string(r[:len(r)-1])
		}
	case "tab":
		n.text += "    "
	case "":
		n.text += text
	default:
		return
	}
	n.back = 0
	a.D.Refresh(n.drawBody(a), RefreshPen)
}

// Key: the page buttons scroll a long note.
func (n *NoteView) scroll(a *App, dir int) {
	step := max(n.body.Dy()/rdBody.Line-2, 1)
	n.back = max(n.back-dir*step, 0)
	a.D.Refresh(n.drawBody(a), RefreshAuto)
}

func (n *NoteView) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	if n.keys != nil && (pt.In(n.keys.Rect) || n.keys.path != nil) {
		n.keys.Touch(a, t)
		return
	}
	if t.Kind != TouchUp {
		return
	}
	if !pt.In(n.rect) {
		n.close(a)
		return
	}
	if hitButtons(a, t, n.btns) {
		return
	}
	for i, box := range n.swatches {
		if pt.In(box.Inset(-6)) {
			n.h.Color = hlPalette[i].Name
			lastHlColor = i
			a.Store.Update(n.h)
			n.repaint(a)
			return
		}
	}
	if pt.In(n.body) && n.overflow { // top half back, bottom half forward
		if pt.Y < (n.body.Min.Y+n.body.Max.Y)/2 {
			n.scroll(a, -1)
		} else {
			n.scroll(a, +1)
		}
	}
}

// textNeedsSpace: a word added to t now should be set off with a space.
func textNeedsSpace(t string) bool {
	return t != "" && !strings.HasSuffix(t, " ") && !strings.HasSuffix(t, "\n")
}
