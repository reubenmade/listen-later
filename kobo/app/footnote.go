package main

import (
	"image"
	"regexp"
	"strings"
)

// A note from the back of the book, shown where its number was tapped. The
// server pairs the numbers in the text with the notes (libBlock.Refs); this
// is the sheet that shows one, so that reading a note does not mean losing
// the page.
type FootSheet struct {
	title string
	text  string
	to    int // the paragraph the note is in
	page  int // of the sheet, when the note is long
	pages int
	rect  image.Rectangle
	btns  []*Button
	jump  func(block int)
}

var noteLead = regexp.MustCompile(`^\s*\d{1,3}[.\)\]:]?\s+`)

// a note's number alone on its line, the note in the paragraph after it (as
// books converted from print leave their footnotes)
var bareNumber = regexp.MustCompile(`^\s*\d{1,3}[.\)\]:]?\s*$`)

func showFootnote(a *App, s *Article, w *pageWord) {
	r := []rune(w.S)
	num := string(r[w.RefAt : w.RefAt+w.RefLen])
	if w.RefTo < 0 || w.RefTo >= len(s.def.Paras) {
		return
	}
	fs := &FootSheet{title: "Note " + num, text: noteText(&s.def, w.RefTo), to: w.RefTo}
	h := a.H * 42 / 100
	// away from the word, so the sentence it belongs to stays readable
	if (w.R.Min.Y+w.R.Max.Y)/2 > a.H/2 {
		fs.rect = image.Rect(0, 0, a.W, h)
	} else {
		fs.rect = image.Rect(0, a.H-h, a.W, a.H)
	}
	if a.OnGotoNote != nil {
		fs.jump = a.OnGotoNote
	}
	a.ShowModal(fs)
}

func (f *FootSheet) Rect() image.Rectangle { return f.rect }

func (f *FootSheet) Render(a *App) {
	c := a.D.Canvas()
	r := f.rect
	FillRect(c, r, 255)
	if r.Min.Y == 0 {
		HLine(c, 0, a.W, r.Max.Y-5, 5, 0)
	} else {
		HLine(c, 0, a.W, r.Min.Y, 5, 0)
	}
	m := ccM
	y := r.Min.Y + 24
	DrawStringTop(c, H2, f.title, m, y, 0)
	f.btns = []*Button{{R: image.Rect(a.W-m-170, r.Min.Y+16, a.W-m, r.Min.Y+86), Label: "close", OnTap: func() { a.CloseModal() }}}
	if f.jump != nil {
		f.btns = append(f.btns, &Button{R: image.Rect(a.W-m-170-250, r.Min.Y+16, a.W-m-190, r.Min.Y+86), Label: "go to notes",
			OnTap: func() { a.modal = nil; f.jump(f.to) }})
	}
	y += H2.Line + 34
	// paged by lines: e-ink does not scroll
	lineH := Body.Line
	per := max((r.Max.Y-28-y-70)/lineH, 3)
	lines := wrapLines(Body, f.text, a.W-2*m)
	f.pages = max((len(lines)+per-1)/per, 1)
	f.page = clamp(f.page, 0, f.pages-1)
	for i := f.page * per; i < len(lines) && i < (f.page+1)*per; i++ {
		DrawStringTop(c, Body, lines[i], m, y, 0)
		y += lineH
	}
	if f.pages > 1 {
		by := r.Max.Y - 86
		f.btns = append(f.btns,
			&Button{R: image.Rect(m, by, m+150, by+64), Label: "prev", OnTap: func() { f.page--; a.Render(RefreshAuto) }},
			&Button{R: image.Rect(m+170, by, m+320, by+64), Label: "next", OnTap: func() { f.page++; a.Render(RefreshAuto) }})
		DrawStringTop(c, Small, itoa(f.page+1)+" / "+itoa(f.pages), m+350, by+18, 90)
	}
	for _, b := range f.btns {
		b.Draw(c)
	}
}

func (f *FootSheet) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	if !image.Pt(t.X, t.Y).In(f.rect) {
		a.CloseModal()
		return
	}
	hitButtons(a, t, f.btns)
}

// noteText is the note that starts at paragraph to, and what belongs to it:
// the paragraphs after, up to the next numbered one. A number alone on its
// line is followed by its note, whatever that note begins with.
func noteText(def *ArticleDef, to int) string {
	kindOf := func(i int) string {
		if i < len(def.Kinds) {
			return def.Kinds[i]
		}
		return "p"
	}
	var parts []string
	i := to + 1
	if bareNumber.MatchString(def.Paras[to]) {
		if i < len(def.Paras) && kindOf(i) != "h" && strings.TrimSpace(def.Paras[i]) != "" {
			parts = append(parts, strings.TrimSpace(def.Paras[i]))
			i++
		}
	} else {
		parts = append(parts, noteLead.ReplaceAllString(def.Paras[to], ""))
	}
	for ; i < len(def.Paras) && len(parts) < 4; i++ {
		t := strings.TrimSpace(def.Paras[i])
		if t == "" || kindOf(i) == "h" || noteLead.MatchString(t) || bareNumber.MatchString(t) {
			break
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n")
}
