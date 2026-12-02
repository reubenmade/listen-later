package main

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The page after the last page. Going on from the end of a document does not
// drop you back into the list: it stops here first, where there are three
// things to leave behind, all optional — how it was, an answer to one
// question about this piece in particular, and what it connects to. Going on
// again goes back to the queue; going back returns to the text.
//
// What is left here is for the curator and the other agents as much as for
// you: it is sent as a "reflect" event and they read it (FEATURES.md END-01).

// reflNote is one of the page's two written answers: the note editor's
// blocks, and their typed text for everything that reads plain text.
type reflNote struct {
	Text   string      `json:"text,omitempty"`
	Blocks []NoteBlock `json:"blocks,omitempty"`
}

func (n reflNote) empty() bool { return n.Text == "" && len(n.Blocks) == 0 }

// ink is how many pen strokes the note holds.
func (n reflNote) ink() int {
	k := 0
	for _, b := range n.Blocks {
		if b.T == "ink" {
			k += len(b.Strokes)
		}
	}
	return k
}

// Reflection is what was left on that page for one document.
type Reflection struct {
	Article  string   `json:"article"`
	Rating   int      `json:"rating,omitempty"`   // 1..5, 0 = not given
	Question string   `json:"question,omitempty"` // the question that was asked
	Answer   reflNote `json:"answer"`
	Connects []string `json:"connects,omitempty"` // threads picked
	Connect  reflNote `json:"connect"`
	TS       string   `json:"ts"`
}

var reflRatings = []string{"not for me", "fine", "good", "very good", "one to keep"}

func reflPath(s *Store) string { return filepath.Join(s.dir, "reflections.json") }

func loadReflections(s *Store) map[string]*Reflection {
	m := map[string]*Reflection{}
	if data, err := os.ReadFile(reflPath(s)); err == nil {
		json.Unmarshal(data, &m)
	}
	return m
}

// reflQuestion is the question asked about this piece: the one the server's
// catalogue wrote for it, or, until it has one, one made from what you did
// with it.
func reflQuestion(a *App, def ArticleDef) string {
	if q := strings.TrimSpace(def.Question); q != "" {
		return q
	}
	notes, hl := 0, 0
	for _, h := range a.Store.ForArticle(def.ID) {
		hl++
		if h.Note != nil {
			notes++
		}
	}
	switch {
	case hl >= 2:
		return fmt.Sprintf("You marked %d passages. Which one would you still want in a year?", hl)
	case hl == 1:
		return "You marked one passage. Why that one?"
	}
	return "What is the one thing from this you would tell someone else?"
}

// ReflectPage is that page, drawn by the pager in place of the document.
type ReflectPage struct {
	art  *Article
	r    Reflection
	orig string
	btns []*Button
}

func newReflectPage(a *App, art *Article) *ReflectPage {
	p := &ReflectPage{art: art}
	if old := loadReflections(a.Store)[art.def.ID]; old != nil {
		p.r = *old
	}
	p.r.Article = art.def.ID
	if p.r.Question == "" || p.r.Answer.empty() { // an answered question stays the one that was answered
		p.r.Question = reflQuestion(a, art.def)
	}
	p.orig = p.encode()
	return p
}

func (p *ReflectPage) encode() string {
	data, _ := json.Marshal(p.r)
	return string(data)
}

// save keeps what has changed, here and (at the next sync) on the server.
func (p *ReflectPage) save(a *App) {
	if p.encode() == p.orig {
		return
	}
	p.r.TS = time.Now().UTC().Format(time.RFC3339)
	all := loadReflections(a.Store)
	all[p.r.Article] = &p.r
	a.Store.flushFile("reflections.json", all)
	// only the latest is worth sending
	old, _ := filepath.Glob(filepath.Join(a.Store.dir, "queue", "*-event-reflect-"+p.r.Article+".json"))
	for _, f := range old {
		os.Remove(f)
	}
	a.Store.enqueueAny("event", "reflect-"+p.r.Article, map[string]any{
		"type": "reflect", "article": p.r.Article, "ts": p.r.TS,
		"data": map[string]any{
			"rating": p.r.Rating, "question": p.r.Question,
			"answer": p.r.Answer.Text, "answer_ink": p.r.Answer.ink(), "answer_blocks": p.r.Answer.Blocks,
			"connects": p.r.Connects,
			"connect":  p.r.Connect.Text, "connect_ink": p.r.Connect.ink(), "connect_blocks": p.r.Connect.Blocks,
		},
	})
	p.orig = p.encode()
}

// threads offered as connections: this document's own first, then the rest
// of the curator's, as many as fit three rows.
func (p *ReflectPage) threads() []string {
	var out []string
	seen := map[string]bool{}
	add := func(n string) {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range p.r.Connects {
		add(n)
	}
	for _, n := range p.art.def.Threads {
		add(n)
	}
	for _, t := range curation.Threads {
		add(t.Name)
	}
	return out
}

const reflM = 70

func (p *ReflectPage) Render(a *App) {
	c := a.D.Canvas()
	def := p.art.def
	m, w := reflM, a.W-2*reflM
	p.btns = p.btns[:0]
	y := StatusBarH + 44

	DrawStringTop(c, Small, "FINISHED", m, y, 90)
	y += Small.Line + 6
	y = WrapDrawMax(c, H1, def.Title, m, y, w, 0, 2)
	hl, notes := 0, 0
	for _, h := range a.Store.ForArticle(def.ID) {
		hl++
		if h.Note != nil {
			notes++
		}
	}
	facts := []string{}
	if by := cleanByline(def.Byline); by != "" {
		facts = append(facts, by)
	}
	facts = append(facts, plural(len(p.art.pages), "page"))
	if hl > 0 {
		facts = append(facts, plural(hl, "highlight"))
	}
	if notes > 0 {
		facts = append(facts, plural(notes, "note"))
	}
	DrawStringTop(c, Small, fitText(Small, strings.Join(facts, "  ·  "), w), m, y+4, 90)
	y += Small.Line + 34
	HLine(c, m, a.W-m, y, 2, 0)
	y += 30

	// how it was
	DrawStringTop(c, Bold, "How was it?", m, y, 0)
	y += Bold.Line + 14
	gap := 14
	bw := (w - 4*gap) / 5
	for i, label := range reflRatings {
		i := i
		p.btns = append(p.btns, &Button{R: image.Rect(m+i*(bw+gap), y, m+i*(bw+gap)+bw, y+84), Label: label,
			Fill: p.r.Rating == i+1, OnTap: func() {
				if p.r.Rating == i+1 {
					p.r.Rating = 0
				} else {
					p.r.Rating = i + 1
				}
				p.repaint(a)
			}})
	}
	y += 84 + 44

	// the question about this piece
	y = WrapDrawMax(c, Bold, p.r.Question, m, y, w, 0, 3) + 14
	y = p.noteBox(a, y, 250, &p.r.Answer, p.r.Question) + 44

	// what it connects to
	DrawStringTop(c, Bold, "What does this connect to?", m, y, 0)
	y += Bold.Line + 14
	x, rows := m, 1
	for _, name := range p.threads() {
		name := name
		cw := Measure(Body, name) + 44
		if cw > w {
			continue
		}
		if x+cw > a.W-m {
			if rows == 3 {
				break
			}
			rows++
			x, y = m, y+74+12
		}
		on := false
		for _, n := range p.r.Connects {
			on = on || n == name
		}
		p.btns = append(p.btns, &Button{R: image.Rect(x, y, x+cw, y+74), Label: name, Fill: on, OnTap: func() {
			var keep []string
			had := false
			for _, n := range p.r.Connects {
				if n == name {
					had = true
				} else {
					keep = append(keep, n)
				}
			}
			if !had {
				keep = append(keep, name)
			}
			p.r.Connects = keep
			p.repaint(a)
		}})
		x += cw + 12
	}
	if x > m {
		y += 74 + 18
	}
	foot := a.H - 96
	y = p.noteBox(a, y, max(min(250, foot-30-y), 130), &p.r.Connect, "What does this connect to?")

	for _, b := range p.btns {
		if b.Label != "" {
			b.Draw(c)
		}
	}
	HLine(c, m, a.W-m, foot, 1, 150)
	left, right := "‹  back to the text", "on to the queue  ›"
	DrawStringTop(c, Small, left, m, foot+22, 90)
	DrawStringTop(c, Small, right, a.W-m-Measure(Small, right), foot+22, 90)
}

// noteBox draws one answer — its words, or how to start — in a box that
// opens the note editor on it. Returns the y below the box.
func (p *ReflectPage) noteBox(a *App, y, h int, n *reflNote, title string) int {
	c := a.D.Canvas()
	box := image.Rect(reflM, y, a.W-reflM, y+h)
	StrokeRect(c, box, 2, 120)
	tx, ty := box.Min.X+24, box.Min.Y+18
	if n.empty() {
		DrawStringTop(c, Body, "tap to write — pen or keyboard", tx, ty, 150)
	} else {
		lines := wrapLines(Body, strings.ReplaceAll(n.Text, "\n\n", "\n"), box.Dx()-48)
		room := (h - 36) / Body.Line
		if k := n.ink(); k > 0 {
			room--
			DrawStringTop(c, Small, "+ handwriting", tx, box.Max.Y-18-Small.Line, 90)
		}
		for i := 0; i < len(lines) && i < room; i++ {
			ln := lines[i]
			if i == room-1 && len(lines) > room {
				ln = fitText(Body, ln+" …", box.Dx()-48)
			}
			DrawStringTop(c, Body, ln, tx, ty, 0)
			ty += Body.Line
		}
	}
	p.btns = append(p.btns, &Button{R: box, OnTap: func() {
		v := &NoteView{title: title, inkTop: map[int]int{}, follow: true}
		v.blocks = append(v.blocks, n.Blocks...)
		v.orig = v.encode()
		v.onSave = func(text string, blocks []NoteBlock) {
			n.Text, n.Blocks = text, blocks
			p.save(a)
		}
		v.rect = image.Rect(0, a.H*20/100, a.W, a.H)
		a.ShowModal(v)
	}})
	return box.Max.Y
}

func (p *ReflectPage) repaint(a *App) {
	p.save(a)
	a.Render(RefreshAuto)
}

func (p *ReflectPage) Touch(a *App, t Touch) {
	if t.Kind == TouchUp {
		hitButtons(a, t, p.btns)
	}
}
