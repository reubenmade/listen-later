package main

import (
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NoteView is the note that belongs to a highlight. A note is a run of
// blocks — paragraphs of text and patches of handwriting, in the order they
// were made — so typing, speaking and writing with the pen all add to the
// same note: text goes on the end; the pen writes wherever it touches below
// what is there, and what is typed after that follows the handwriting.
//
// It is also where a highlight's colour is changed and the highlight
// removed. Opened by tapping a highlight, with the pen's side button or not.
// Editing is at the end of the note (there is no cursor to place): "del"
// takes back the last character, or the last pen stroke.
type NoteView struct {
	art *Article
	h   Highlight
	pad bool // the scratchpad: the same editor, belonging to no highlight
	// A note that belongs to something else (the page after the last page):
	// the same editor under a title, handing back what was written.
	title  string
	onSave func(text string, blocks []NoteBlock)
	// A note that is sent somewhere (a brief for Claude, builder.go): "send"
	// in the header hands over its text and, when there is handwriting, its
	// blocks (the server reads the ink); onClose is where "done" goes back to.
	onSend  func(text string, blocks []NoteBlock)
	onClose func()
	blocks  []NoteBlock
	orig    string // the blocks as opened, to tell whether anything changed

	rect     image.Rectangle
	keys     *Keys // nil while the keyboard is put away
	mic      dictation
	btns     []*Button
	swatches []image.Rectangle
	body     image.Rectangle
	top      int  // pixels of the note scrolled off above the view
	follow   bool // bring the end into view at the next draw (text was added)
	overflow bool

	// undo: the note as it was before each change, and what was undone
	undo, redo []string
	lastEdit   string
	lastAt     time.Time

	// where things landed at the last draw, for the pen
	endY     int         // screen y just below the last block
	inkTop   map[int]int // ink block index -> screen y of its top
	stroke   [][3]int    // the stroke being drawn (screen coordinates, with widths)
	nib      Nib
	pen      inkPen
	fingerAt image.Point // where the finger now down landed
	scrolled bool        // the owner has placed the note by hand: see layBody
	// "del" in the bar, held: since when, when it next deletes, whether it has
	delHeld, delNext time.Time
	delRan           bool
	// "send" (the scratchpad): what the header says about it, and when it
	// was sent while no one has picked it up yet
	sent      string
	sentAt    time.Time
	sentPoll  time.Time
	replyPoll time.Time
	// a change not yet written to disk, and when it was made (see Tick)
	unsaved   bool
	changedAt time.Time
	ink       image.Rectangle // where the pen may write: the body, out to both edges of the screen
	settle    image.Rectangle // ink written since the last settling pass
	penAt     time.Time       // when the pen last lifted
	dirty     image.Rectangle
	flush     time.Time
}

// The scratchpad: one note of the device's own, reached from the control
// center — somewhere to put a thought that is not about a passage. It is the
// note editor with nothing above it. Kept in <data>/scratchpad.json and sent
// to the server whole each time it changes, where agents can read its text.
type scratchFile struct {
	Blocks []NoteBlock `json:"blocks"`
	Text   string      `json:"text"`
	TS     string      `json:"ts"`
}

func scratchPath(s *Store) string { return filepath.Join(s.dir, "scratchpad.json") }

func openScratchpad(a *App) {
	n := &NoteView{pad: true, inkTop: map[int]int{}, follow: true}
	var f scratchFile
	if data, err := os.ReadFile(scratchPath(a.Store)); err == nil {
		json.Unmarshal(data, &f)
	}
	n.blocks = f.Blocks
	n.orig = n.encode()
	n.rect = image.Rect(0, StatusBarH, a.W, a.H)
	n.showKeys(a, true)
	a.ShowModal(n)
}

func (s *Article) openNote(a *App, h Highlight) {
	n := &NoteView{art: s, h: h, inkTop: map[int]int{}, follow: true}
	if h.Note != nil {
		n.blocks = append(n.blocks, h.Note.Blocks...)
		if len(n.blocks) == 0 { // a note from before notes had blocks
			if h.Note.Text != "" {
				n.blocks = append(n.blocks, NoteBlock{T: "text", Text: h.Note.Text})
			}
			if len(h.Note.Strokes) > 0 {
				n.blocks = append(n.blocks, inkBlock(h.Note.Strokes, a.W-40))
			}
		}
	}
	n.orig = n.encode()
	n.rect = image.Rect(0, a.H*20/100, a.W, a.H)
	a.ShowModal(n)
}

// inkBlock wraps strokes as a block, measuring how tall they are.
func inkBlock(strokes [][][3]int, w int) NoteBlock {
	b := NoteBlock{T: "ink", Strokes: strokes, W: w}
	for _, st := range strokes {
		for _, p := range st {
			b.H = max(b.H, p[1]+16)
		}
	}
	return b
}

func (n *NoteView) Rect() image.Rectangle { return n.rect }

func (n *NoteView) encode() string {
	data, _ := json.Marshal(n.blocks)
	return string(data)
}

// tail is the text a new word would follow ("" after handwriting or at the
// start), which decides spacing and capitals.
func (n *NoteView) tail() string {
	if len(n.blocks) == 0 || n.blocks[len(n.blocks)-1].T != "text" {
		return ""
	}
	return n.blocks[len(n.blocks)-1].Text
}

// mark records the note as it is now, before a change of the given kind, so
// that undo can come back to it. A run of typed letters is one step.
func (n *NoteView) mark(kind string) {
	run := kind == "type" && n.lastEdit == "type" && time.Since(n.lastAt) < 3*time.Second
	n.lastEdit, n.lastAt = kind, time.Now()
	n.unsaved, n.changedAt = true, time.Now()
	if run {
		return
	}
	n.undo = append(n.undo, n.encode())
	if len(n.undo) > 200 {
		n.undo = n.undo[1:]
	}
	n.redo = nil
}

func (n *NoteView) restore(from, to *[]string) bool {
	if len(*from) == 0 {
		return false
	}
	*to = append(*to, n.encode())
	last := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	n.blocks = nil
	json.Unmarshal([]byte(last), &n.blocks)
	n.lastEdit, n.follow = "", true
	n.unsaved, n.changedAt = true, time.Now()
	return true
}

func (n *NoteView) add(s string) {
	kind := "type"
	if len([]rune(s)) != 1 || s == " " || s == "\n" {
		kind = "word" // a space, a return, a swiped or spoken word: its own step
	}
	n.mark(kind)
	n.addRaw(s)
}

func (n *NoteView) addRaw(s string) {
	if len(n.blocks) == 0 || n.blocks[len(n.blocks)-1].T != "text" {
		n.blocks = append(n.blocks, NoteBlock{T: "text"})
	}
	n.blocks[len(n.blocks)-1].Text += s
	n.follow = true
}

// del takes back the last thing added: a character, or a pen stroke.
func (n *NoteView) del(count int) {
	n.mark("del")
	n.delRaw(count)
}

func (n *NoteView) delRaw(count int) {
	for ; count > 0 && len(n.blocks) > 0; count-- {
		b := &n.blocks[len(n.blocks)-1]
		if b.T == "ink" {
			if len(b.Strokes) > 0 {
				b.Strokes = b.Strokes[:len(b.Strokes)-1]
			}
			if len(b.Strokes) == 0 {
				n.blocks = n.blocks[:len(n.blocks)-1]
			} else {
				*b = inkBlock(b.Strokes, b.W)
			}
			continue
		}
		if r := []rune(b.Text); len(r) > 0 {
			b.Text = string(r[:len(r)-1])
		}
		if b.Text == "" {
			n.blocks = n.blocks[:len(n.blocks)-1]
		}
	}
	n.follow = true
}

// save writes the note back to the highlight if anything changed.
func (n *NoteView) save(a *App) {
	if n.encode() == n.orig {
		return
	}
	var texts []string
	var strokes [][][3]int
	for i := range n.blocks {
		b := &n.blocks[i]
		if b.T == "text" {
			if t := strings.TrimSpace(b.Text); t != "" {
				texts = append(texts, t)
			}
		} else {
			strokes = append(strokes, b.Strokes...)
		}
	}
	if n.onSave != nil {
		n.onSave(strings.Join(texts, "\n\n"), append([]NoteBlock(nil), n.blocks...))
		n.orig = n.encode()
		return
	}
	if n.pad {
		f := scratchFile{Blocks: n.blocks, Text: strings.Join(texts, "\n\n"), TS: time.Now().UTC().Format(time.RFC3339)}
		if data, err := json.Marshal(f); err == nil {
			writeFileAtomic(scratchPath(a.Store), data)
		}
		a.Store.enqueueAny("scratchpad", "pad", f)
		n.orig = n.encode()
		return
	}
	// Text and Strokes are kept as well as Blocks: the server, the web
	// reader and agents read the plain text.
	switch {
	case len(texts) == 0 && len(strokes) == 0:
		n.h.Note = nil
	case len(texts) == 0:
		n.h.Note = &Note{Type: "pen", Strokes: strokes, Blocks: n.blocks}
	default:
		n.h.Note = &Note{Type: "text", Text: strings.Join(texts, "\n\n"), Strokes: strokes, Blocks: n.blocks}
	}
	a.Store.Update(n.h)
	n.orig = n.encode()
}

// leave: the control centre is taking the screen (a tap on the status bar);
// keep what is written, as closing would, without going anywhere.
func (n *NoteView) leave(a *App) {
	n.mic.end()
	n.save(a)
}

func (n *NoteView) close(a *App) {
	n.mic.end()
	n.save(a)
	if n.onClose != nil {
		n.onClose()
		return
	}
	a.CloseModal()
}

// text is the note's typed and spoken words, paragraphs apart.
func (n *NoteView) text() string {
	var texts []string
	for _, b := range n.blocks {
		if t := strings.TrimSpace(b.Text); b.T == "text" && t != "" {
			texts = append(texts, t)
		}
	}
	return strings.Join(texts, "\n\n")
}

// hasInk: some of the note is written with the pen.
func (n *NoteView) hasInk() bool {
	for _, b := range n.blocks {
		if b.T == "ink" && len(b.Strokes) > 0 {
			return true
		}
	}
	return false
}

// sendTo hands the note to onSend: its text, and its blocks when some of it
// is handwriting (the receiver reads the ink). Its draft is kept by onSave
// until the receiver says it arrived.
func (n *NoteView) sendTo(a *App) {
	n.mic.end()
	n.save(a)
	t := n.text()
	if t == "" && !n.hasInk() {
		Toast(a, "Nothing to send yet: write, type or dictate it")
		return
	}
	var blocks []NoteBlock
	if n.hasInk() {
		blocks = append(blocks, n.blocks...)
	}
	n.onSend(t, blocks)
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
	k.NeedSpace = func() bool { return textNeedsSpace(n.tail()) }
	k.AutoCap = func() bool { return capNext(n.tail()) }
	k.Tail = n.tail
	k.OnText = func(s string) image.Rectangle {
		n.add(s)
		return n.drawBody(a)
	}
	k.OnSwap = func(cnt int, s string) image.Rectangle {
		n.mark("word")
		n.delRaw(cnt)
		if s != "" {
			n.addRaw(s)
		}
		return n.drawBody(a)
	}
	k.OnKey = func(code string) image.Rectangle {
		switch code {
		case "bksp":
			n.del(1)
		case "enter":
			n.add("\n")
		}
		return n.drawBody(a)
	}
	n.keys = k
}

const (
	noteM    = 56
	noteBarH = 92 // the row of buttons under the text
)

func (n *NoteView) Render(a *App) {
	c := a.D.Canvas()
	r := n.rect
	FillRect(c, r, 255)
	HLine(c, 0, a.W, r.Min.Y, 5, 0)
	y := r.Min.Y + 18

	if n.pad || n.onSave != nil {
		title, face := "Scratchpad", H2
		if n.onSave != nil {
			tw := a.W - 2*noteM - 190
			if n.onSend != nil {
				tw -= 180
			}
			title, face = fitText(Bold, n.title, tw), Bold
		}
		if n.mic.status != "" && n.onSave != nil {
			title = fitText(Small, n.mic.status, a.W-2*noteM-190)
			face = Small
		}
		DrawStringTop(c, face, title, noteM, y+6, 0)
		if n.mic.status != "" && n.onSave == nil {
			x := noteM + Measure(H2, "Scratchpad") + 30
			DrawStringTop(c, Small, fitText(Small, n.mic.status, a.W-noteM-190-x), x, y+12, 0)
		}
		n.btns = []*Button{{R: image.Rect(a.W-noteM-160, r.Min.Y+14, a.W-noteM, r.Min.Y+78), Label: "done", Bold: true,
			OnTap: func() { n.close(a) }}}
		if n.onSend != nil {
			n.btns = append(n.btns, &Button{R: image.Rect(a.W-noteM-340, r.Min.Y+14, a.W-noteM-180, r.Min.Y+78), Label: "send",
				Fill: true, OnTap: func() { n.sendTo(a) }})
		}
		if n.pad { // hand the page to whoever is listening on the dev loop
			n.btns = append(n.btns, &Button{R: image.Rect(a.W-noteM-340, r.Min.Y+14, a.W-noteM-180, r.Min.Y+78), Label: "send",
				OnTap: func() { n.send(a) }})
			if n.sent != "" && n.mic.status == "" {
				x := noteM + Measure(H2, "Scratchpad") + 30
				DrawStringTop(c, Small, fitText(Small, n.sent, a.W-noteM-370-x), x, y+12, 0)
			}
		}
		n.swatches = n.swatches[:0]
		y = r.Min.Y + 92
		HLine(c, noteM, a.W-noteM, y, 1, 150)
	} else {
		y = n.drawHead(a, y)
	}

	// the bar under the text, then the keys if they are out
	bottom := r.Max.Y
	if n.keys != nil {
		n.keys.Place(a, r.Max.Y-KeysHeight())
		bottom = n.keys.Rect.Min.Y
	}
	bar := image.Rect(0, bottom-noteBarH, a.W, bottom)
	n.body = image.Rect(noteM, y+14, a.W-noteM, bar.Min.Y-8)
	// the pen is not held to the text's margins: it writes edge to edge
	n.ink = image.Rect(0, n.body.Min.Y, a.W, n.body.Max.Y)

	// left: the three keys worth having without the keyboard; right: the ways in
	bx := noteM
	left := func(label string, w int, tap func()) {
		n.btns = append(n.btns, &Button{R: image.Rect(bx, bar.Min.Y+10, bx+w, bar.Max.Y-12), Label: label, OnTap: tap})
		bx += w + 14
	}
	edit := func(f func()) func() {
		return func() {
			f()
			a.D.Refresh(n.drawBody(a), RefreshAuto)
		}
	}
	if n.keys == nil { // with the keyboard out these would only repeat its bottom row
		left("return", 150, edit(func() { n.add("\n") }))
		left("space", 150, edit(func() { n.add(" ") }))
		left(".", 84, edit(func() {
			if t := n.tail(); strings.HasSuffix(t, " ") { // "word ." -> "word."
				n.del(1)
			}
			n.add(". ")
		}))
		left("del", 104, edit(func() { n.del(1) }))
	}
	rx := a.W - noteM
	right := func(label string, w int, fill bool, tap func()) {
		n.btns = append(n.btns, &Button{R: image.Rect(rx-w, bar.Min.Y+10, rx, bar.Max.Y-12), Label: label, Fill: fill, OnTap: tap})
		rx -= w + 14
	}
	right("redo", 110, false, edit(func() { n.restore(&n.redo, &n.undo) }))
	right("undo", 110, false, edit(func() { n.restore(&n.undo, &n.redo) }))
	right("keys", 130, n.keys != nil, func() {
		n.showKeys(a, n.keys == nil)
		n.repaint(a)
	})
	if Mic != nil && Mic.Available() {
		right("mic", 130, n.mic.phase == 2, func() {
			n.mic.tap(a, func() { n.repaint(a) }, func(words string) {
				n.addWords(words)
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
	n.drawBody(a)
	if n.keys != nil {
		n.keys.Render(a)
	}
}

// drawHead draws what a highlight's note sits under — the passage, the
// highlight's colours, "remove" — and returns the y of the rule below them.
func (n *NoteView) drawHead(a *App, y int) int {
	c := a.D.Canvas()
	r := n.rect
	// what the note is about
	quote := strings.Join(strings.Fields(n.h.Text), " ")
	top := y
	y = WrapDrawMax(c, Small, "“"+quote+"”", noteM+18, y, a.W-2*noteM-18-190, 60, 2)
	FillRect(c, image.Rect(noteM, top+4, noteM+4, y-2), 0)
	n.btns = []*Button{{R: image.Rect(a.W-noteM-160, r.Min.Y+14, a.W-noteM, r.Min.Y+78), Label: "done", Bold: true,
		OnTap: func() { n.close(a) }}}
	y = max(y, r.Min.Y+84) + 10
	// on an instant, what is written here goes back to the agent that sent it
	if n.art != nil && n.art.def.Instant && n.art.def.AddedBy != "" {
		DrawTracked(c, Small, "THIS NOTE GOES BACK TO "+strings.ToUpper(authorName(n.art.def.AddedBy)), noteM, y, 60, 3)
		y += Small.Line + 12
	}

	// the highlight itself: colour, remove — and, between them, the mic's word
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
	if n.mic.status != "" {
		DrawStringTop(c, Small, fitText(Small, n.mic.status, a.W-noteM-x-20), x+10, y+8, 0)
	} else {
		// a word or a short phrase can be looked up (lookup.go); closing the
		// card comes back here
		if lookupable(n.h.Text) {
			lu := "look up"
			lx := x + 16
			DrawStringTop(c, Small, lu, lx+18, y+8, 0)
			n.btns = append(n.btns, &Button{R: image.Rect(lx, y-4, lx+Measure(Small, lu)+36, y+50), OnTap: func() {
				n.save(a) // the note is safe whatever happens on the card
				m := newLookupCard(a, n.h.Text)
				m.onClose = func() { a.ShowModal(n) }
				a.ShowModal(m)
			}})
		}
		DrawStringTop(c, Small, rm, a.W-noteM-rw-18, y+8, 0)
		n.btns = append(n.btns, &Button{R: image.Rect(a.W-noteM-rw-36, y-4, a.W-noteM, y+50), OnTap: func() {
			n.mic.end()
			a.Store.Delete(n.h.ID)
			a.CloseModal()
		}})
	}
	y += 46 + 16
	HLine(c, noteM, a.W-noteM, y, 1, 150)
	return y
}

// addWords appends dictated text, spaced and capitalised to fit what is there.
func (n *NoteView) addWords(words string) {
	t := n.tail()
	if capNext(t) {
		if r := []rune(words); len(r) > 0 {
			words = strings.ToUpper(string(r[:1])) + string(r[1:])
		}
	}
	if textNeedsSpace(t) {
		words = " " + words
	}
	n.add(words)
}

type noteLine struct {
	s   string
	h   int
	ink int // index of an ink block, or -1
	g   uint8
}

// drawBody sets the note — paragraphs in the reader's own face, handwriting
// where it was written — showing the end of it when it is longer than the
// space. Returns the area drawn.
func (n *NoteView) drawBody(a *App) image.Rectangle { return n.layBody(a, true) }

// layBody lays the note out (where each line and patch of ink is: inkTop,
// endY, the scroll position) and, with paint, draws it. Without paint it
// only brings that bookkeeping up to date, for when what is on the screen
// is already right: ink just written.
func (n *NoteView) layBody(a *App, paint bool) image.Rectangle {
	c := a.D.Canvas()
	if !paint {
		c = image.NewRGBA(image.Rectangle{}) // every drawing call clips to nothing
	}
	FillRect(c, n.ink, 255)
	f := rdBody
	gap := f.Line / 2
	var lines []noteLine
	for bi := range n.blocks {
		b := &n.blocks[bi]
		if b.T == "ink" {
			lines = append(lines, noteLine{h: n.inkHeight(b) + gap, ink: bi})
			continue
		}
		for pi, p := range strings.Split(b.Text, "\n") {
			wrapped := wrapLines(f, p, n.body.Dx())
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for i, w := range wrapped {
				h := f.Line
				if i == 0 && (pi > 0 || bi > 0) {
					h += gap // a paragraph starts here
				}
				lines = append(lines, noteLine{s: w, h: h, ink: -1})
			}
		}
	}
	// the caret sits on the last line of text, if text is what comes last
	if len(lines) > 0 && lines[len(lines)-1].ink < 0 {
		lines[len(lines)-1].s += "_"
	}
	if p := n.mic.partial; p != "" && n.mic.phase >= 2 { // the rough preview while speaking
		for i, w := range wrapLines(f, p, n.body.Dx()) {
			h := f.Line
			if i == 0 && len(lines) > 0 {
				h += gap
			}
			lines = append(lines, noteLine{s: w, h: h, ink: -1, g: 120})
		}
	}
	clear(n.inkTop)
	if len(lines) == 0 {
		DrawStringTop(c, Body, "Nothing written yet.", n.body.Min.X, n.body.Min.Y+6, 110)
		DrawStringTop(c, Small, "Speak (mic), type (keys), or just write here with the pen.", n.body.Min.X,
			n.body.Min.Y+6+Body.Line+4, 110)
		n.endY, n.overflow = n.body.Min.Y, false
		return n.ink
	}
	total := 0
	for _, l := range lines {
		total += l.h
	}
	// The view stays where it is while the pen is writing — the page must not
	// move under the nib. It moves when text is added out of sight (follow),
	// and when a finger scrolls it. Scrolling can run on past the end by
	// half a view, which is how to get clear space to write in.
	room := min(f.Line*2, n.body.Dy()/3)
	n.overflow = total+room > n.body.Dy()
	if n.follow {
		n.follow = false
		if end := max(total+room-n.body.Dy(), 0); total-n.top > n.body.Dy()-room || n.top > end {
			n.top = end
		}
	}
	// by hand the note can be taken further: until its last line is near the top
	if n.scrolled {
		n.top = clamp(n.top, 0, max(total-f.Line*2, 0))
	} else {
		n.top = clamp(n.top, 0, max(total-n.body.Dy()/2, 0))
	}
	off := n.top
	y := n.body.Min.Y - off
	for _, l := range lines {
		topY := y + l.h
		if l.ink >= 0 {
			top := y + gap/2
			n.inkTop[l.ink] = top
			if paint {
				n.drawInk(a, &n.blocks[l.ink], top)
			}
		} else if y+l.h-f.Line >= n.body.Min.Y && y+l.h <= n.body.Max.Y {
			DrawStringTop(c, f, l.s, n.body.Min.X, y+l.h-f.Line, l.g)
			if l.g == 0 { // struck twice: thin type reads grey on this panel
				DrawStringTop(c, f, l.s, n.body.Min.X+1, y+l.h-f.Line, 0)
			}
		}
		y = topY
	}
	n.endY = y
	if off > 0 { // there is more above
		FillRect(c, image.Rect(a.W-noteM+12, n.body.Min.Y, a.W-noteM+16, n.body.Min.Y+40), 0)
	}
	if total-off > n.body.Dy() { // and more below
		FillRect(c, image.Rect(a.W-noteM+12, n.body.Max.Y-40, a.W-noteM+16, n.body.Max.Y), 0)
	}
	return n.ink
}

// An ink block remembers the width it was written at; shown at another
// width (the device turned) it is scaled to fit.
func (n *NoteView) inkScale(b *NoteBlock) float64 {
	if b.W <= 0 || n.body.Dx() <= 0 {
		return 1
	}
	return float64(n.body.Dx()) / float64(b.W)
}

func (n *NoteView) inkHeight(b *NoteBlock) int { return int(float64(b.H)*n.inkScale(b) + 0.5) }

func (n *NoteView) drawInk(a *App, b *NoteBlock, top int) {
	c := a.D.Canvas()
	sc := n.inkScale(b)
	at := func(p [3]int) (float64, float64) {
		return float64(n.body.Min.X) + float64(p[0])*sc, float64(top) + float64(p[1])*sc
	}
	for _, st := range b.Strokes {
		InkStroke(c, st, at, sc, n.ink)
	}
}

// penStroke adds a finished stroke (screen coordinates) to the note: onto
// the handwriting it continues, or as a new patch after the text.
//
// It reports whether the stroke joined a patch, and where on the screen
// that patch's top then is: if the layout agrees, the ink is already drawn
// where it belongs and nothing needs repainting.
func (n *NoteView) penStroke(stroke [][3]int) (joined bool, top int) {
	last := len(n.blocks) - 1
	if last >= 0 && n.blocks[last].T == "ink" {
		b := &n.blocks[last]
		top, sc := n.inkTop[last], n.inkScale(b)
		for _, p := range stroke { // nothing may sit above the patch's top edge
			top = min(top, p[1]-8)
		}
		if shift := n.inkTop[last] - top; shift > 0 { // it grew upward: move what is there down
			for _, st := range b.Strokes {
				for i := range st {
					st[i][1] += int(float64(shift) / sc)
				}
			}
		}
		var rel [][3]int
		for _, p := range stroke {
			w := p[2]
			if w > 0 { // the patch is drawn at sc: store the width it has at full size
				w = clamp(int(float64(w)/sc+0.5), 1, 255)
			}
			rel = append(rel, [3]int{int(float64(p[0]-n.body.Min.X) / sc), int(float64(p[1]-top) / sc), w})
		}
		*b = inkBlock(append(b.Strokes, rel), b.W)
		n.top += n.inkTop[last] - top // the patch grew upward: keep the page still
		return sc == 1, top
	}
	top = n.endY + 8
	for _, p := range stroke {
		top = min(top, p[1]-8)
	}
	top = max(top, n.endY) // a new patch starts below what is already written
	var rel [][3]int
	shift := 0
	for _, p := range stroke {
		if p[1]-top < 8 {
			shift = max(shift, 8-(p[1]-top))
		}
	}
	for _, p := range stroke {
		rel = append(rel, [3]int{p[0] - n.body.Min.X, p[1] - top + shift, p[2]})
	}
	n.blocks = append(n.blocks, inkBlock([][][3]int{rel}, n.body.Dx()))
	return false, 0
}

// erase removes the strokes the eraser end touches.
func (n *NoteView) erase(pt image.Point) bool {
	hit := false
	for bi := len(n.blocks) - 1; bi >= 0; bi-- {
		b := &n.blocks[bi]
		top, ok := n.inkTop[bi]
		if b.T != "ink" || !ok {
			continue
		}
		sc := n.inkScale(b)
		var keep [][][3]int
		for _, st := range b.Strokes {
			near := false
			for _, p := range st {
				dx := n.body.Min.X + int(float64(p[0])*sc) - pt.X
				dy := top + int(float64(p[1])*sc) - pt.Y
				if dx*dx+dy*dy < 28*28 {
					near = true
					break
				}
			}
			if near {
				hit = true
			} else {
				keep = append(keep, st)
			}
		}
		if len(keep) == 0 {
			n.blocks = append(n.blocks[:bi], n.blocks[bi+1:]...)
		} else {
			*b = inkBlock(keep, b.W)
		}
	}
	return hit
}

// Type takes a key press from an external keyboard.
func (n *NoteView) Type(a *App, text, key string) {
	switch key {
	case "esc":
		n.close(a)
		return
	case "enter":
		n.add("\n")
	case "backspace", "delete":
		n.del(1)
	case "tab":
		n.add("    ")
	case "":
		n.add(text)
	default:
		return
	}
	a.D.Refresh(n.drawBody(a), RefreshPen)
}

// send hands the scratchpad to the development loop: the note is saved and
// a marker written beside it; `dev listen` on the Mac is waiting for that
// marker, takes the note and answers with pad-ack, which Tick is watching
// for. It travels over ssh, so the radio is raised if it is down. Nothing
// goes to the server by this.
func (n *NoteView) send(a *App) {
	n.unsaved = false
	n.save(a)
	now := time.Now()
	if err := writeFileAtomic(filepath.Join(a.Store.dir, "pad-sent"), []byte(now.UTC().Format(time.RFC3339Nano)+"\n")); err != nil {
		n.sent = "Couldn't send: " + shortErr(err)
		n.repaintHead(a)
		return
	}
	n.sent, n.sentAt, n.sentPoll = "Sent "+now.Format("15:04")+" · waiting to be picked up", now, now
	wifiTouch()
	if !WifiUp() {
		wifiSet(a, true, nil)
	}
	n.repaintHead(a)
}

// repaintHead redraws the strip above the note's body.
func (n *NoteView) repaintHead(a *App) {
	if a.modal != Modal(n) {
		return
	}
	n.Render(a)
	a.D.Refresh(image.Rect(0, n.rect.Min.Y, a.W, n.body.Min.Y), RefreshAuto)
}

// TouchCancel: the finger that was down was the hand holding the pen.
func (n *NoteView) TouchCancel(a *App) {
	n.delHeld, n.delRan = time.Time{}, false
	n.fingerAt = image.Pt(-1, -1)
	if n.keys != nil {
		n.keys.Cancel(a)
	}
}

// Tick: once the pen has stopped, the ink just written gets its grey pass.
//
// And a note is saved two seconds after it was last changed, not only when
// it is closed: what is written must survive the device restarting, the
// battery going or the app being replaced underneath it.
func (n *NoteView) Tick(a *App) {
	if !n.delHeld.IsZero() && a.touching && time.Now().After(n.delNext) && len(n.blocks) > 0 {
		n.delRan, n.delNext = true, time.Now().Add(90*time.Millisecond)
		n.del(1)
		a.D.Refresh(n.drawBody(a), RefreshFast)
	}
	if n.pad && time.Since(n.replyPoll) > time.Second { // a message written back from the Mac (dev reply)
		n.replyPoll = time.Now()
		path := filepath.Join(a.Store.dir, "pad-reply")
		if data, err := os.ReadFile(path); err == nil {
			os.Remove(path)
			if msg := strings.TrimSpace(string(data)); msg != "" {
				n.mark("word")
				if len(n.blocks) > 0 {
					n.addRaw("\n")
				}
				n.addRaw(msg)
				n.unsaved, n.sent = false, "Reply "+time.Now().Format("15:04")
				n.save(a)
				n.repaint(a)
			}
		}
	}
	if !n.sentAt.IsZero() && time.Since(n.sentPoll) > time.Second {
		n.sentPoll = time.Now()
		if st, err := os.Stat(filepath.Join(a.Store.dir, "pad-ack")); err == nil && !st.ModTime().Before(n.sentAt.Add(-time.Second)) {
			n.sentAt, n.sent = time.Time{}, "Picked up "+time.Now().Format("15:04")
			n.repaintHead(a)
		} else if time.Since(n.sentAt) > 45*time.Second {
			n.sentAt, n.sent = time.Time{}, "Sent, but no one is listening"
			n.repaintHead(a)
		}
	}
	if n.unsaved && n.stroke == nil && time.Since(n.changedAt) > 2*time.Second {
		n.unsaved = false
		n.save(a)
	}
	if !inkSoft {
		n.settle = image.Rectangle{}
	}
	if !n.settle.Empty() && n.stroke == nil && time.Since(n.penAt) > inkSettleAfter {
		a.D.Refresh(n.settle.Inset(-4).Intersect(n.ink), RefreshAuto)
		n.settle = image.Rectangle{}
	}
}

func (n *NoteView) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	if n.keys != nil && (pt.In(n.keys.Rect) || n.keys.path != nil) && n.stroke == nil {
		n.keys.Touch(a, t)
		return
	}
	// the pen writes in the note
	if (t.Pen || n.stroke != nil) && !t.Eraser && (pt.In(n.ink) || n.stroke != nil) {
		c := a.D.Canvas()
		x, y := clamp(t.X, n.ink.Min.X+3, n.ink.Max.X-4), clamp(t.Y, n.ink.Min.Y, n.ink.Max.Y-1)
		switch t.Kind {
		case TouchDown:
			n.nib, n.pen = Nib{}, inkPen{}
			p := n.nib.Point(x, y, t.Pressure, t.T)
			n.stroke = [][3]int{p}
			// the pen marks the page the moment it lands
			d := n.pen.add(c, float64(x), float64(y), inkW(p[2]), n.ink)
			a.D.Refresh(d.Intersect(a.D.Bounds()), RefreshPen)
			n.settle = n.settle.Union(d)
			n.dirty, n.flush = image.Rectangle{}, time.Now()
		case TouchMove:
			if n.stroke == nil {
				return
			}
			last := n.stroke[len(n.stroke)-1]
			if abs(x-last[0])+abs(y-last[1]) < 2 {
				return
			}
			p := n.nib.Point(x, y, t.Pressure, t.T)
			d := n.pen.add(c, float64(x), float64(y), inkW(p[2]), n.ink)
			n.dirty, n.settle = n.dirty.Union(d), n.settle.Union(d)
			n.stroke = append(n.stroke, p)
			if time.Since(n.flush) >= inkFlushEvery {
				a.D.Refresh(n.dirty.Intersect(a.D.Bounds()), RefreshPen)
				n.dirty, n.flush = image.Rectangle{}, time.Now()
			}
		case TouchUp:
			stroke := n.stroke
			n.stroke = nil
			if stroke == nil {
				return
			}
			// the line trails the pen by half a step: bring it up (a single
			// point becomes a dot — the one on an i, a full stop)
			n.dirty = n.dirty.Union(n.pen.end(c, n.ink))
			n.settle = n.settle.Union(n.dirty)
			n.mark("ink")
			joined, top := n.penStroke(stroke)
			n.layBody(a, false)
			if joined && n.inkTop[len(n.blocks)-1] == top {
				// It is on the screen already, where it belongs: writing
				// costs no repaint. The grey settling pass comes when the
				// pen has stopped (Tick).
				a.D.Refresh(n.dirty.Intersect(a.D.Bounds()), RefreshPen)
				n.dirty, n.penAt = image.Rectangle{}, time.Now()
				return
			}
			n.settle = image.Rectangle{}
			a.D.Refresh(n.drawBody(a), RefreshAuto)
		}
		return
	}
	if t.Eraser && pt.In(n.ink) {
		before := n.encode()
		if n.erase(pt) {
			n.undo, n.redo, n.lastEdit = append(n.undo, before), nil, ""
			n.unsaved, n.changedAt = true, time.Now()
			a.D.Refresh(n.drawBody(a), RefreshAuto)
		}
		return
	}
	if t.Kind == TouchDown {
		n.fingerAt = pt
		n.delHeld, n.delRan = time.Time{}, false
		for _, b := range n.btns { // "del" held down keeps deleting (Tick)
			if b.Label == "del" && pt.In(b.R) {
				n.delHeld, n.delNext = time.Now(), time.Now().Add(450*time.Millisecond)
			}
		}
	}
	if t.Kind != TouchUp {
		return
	}
	held := n.delRan
	n.delHeld, n.delRan = time.Time{}, false
	if held { // it has been deleting all along: lifting is not one more tap
		return
	}
	if !pt.In(n.rect) {
		n.close(a)
		return
	}
	if hitButtons(a, t, n.btns) {
		return
	}
	// a finger dragged up or down the note moves it by that much — also on
	// past its end, which is how to bring the place to write up from the
	// bottom of the screen, where a hand has nowhere to rest
	if dy := pt.Y - n.fingerAt.Y; n.fingerAt.In(n.ink) && abs(dy) > 50 && abs(dy) > 2*abs(pt.X-n.fingerAt.X) {
		n.top -= dy
		n.scrolled = true
		a.D.Refresh(n.drawBody(a), RefreshAuto)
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
	if pt.In(n.body) && n.overflow { // a finger: top half back, bottom half forward
		step := max(n.body.Dy()-rdBody.Line*2, rdBody.Line)
		if pt.Y < (n.body.Min.Y+n.body.Max.Y)/2 {
			n.top -= step
		} else {
			n.top += step
		}
		a.D.Refresh(n.drawBody(a), RefreshAuto)
	}
}

// textNeedsSpace: a word added to t now should be set off with a space.
func textNeedsSpace(t string) bool {
	return t != "" && !strings.HasSuffix(t, " ") && !strings.HasSuffix(t, "\n")
}

// capNext: the next letter after t starts a sentence.
func capNext(t string) bool {
	if t == "" || strings.HasSuffix(t, "\n") {
		return true
	}
	if !strings.HasSuffix(t, " ") { // "e.g" must not become "e.G"
		return false
	}
	t = strings.TrimRight(t, " ")
	if t == "" || strings.HasSuffix(t, "\n") {
		return true
	}
	switch t[len(t)-1] {
	case '.', '!', '?':
		return true
	}
	return false
}
