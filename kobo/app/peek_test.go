//go:build sim

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A brief quoting a passage from a book: a tap on the quote opens the book at
// that passage; paging there records nothing (no open, no position, no
// session, no finish); the way back is the footer button, the document menu
// or a held button, and lands on the brief's page with a new sitting.
func TestPeekFromABriefRecordsNothing(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	d := NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680)
	store := OpenStore(filepath.Join(dir, "data"))
	saved := articles
	defer func() { articles = saved }()

	var book []string
	for i := 0; i < 60; i++ {
		book = append(book, strings.Repeat("The river carves the valley slowly and the sea waits. ", 12))
	}
	word := 40 * 12 * 10 // the first word of paragraph 40
	brief := ArticleDef{ID: "brief", Title: "Reading brief", Kind: "article",
		Paras: []string{"What you highlighted", "The river carves the valley slowly", "Your note: patience"},
		Kinds: []string{"h", "quote", "p"},
		Links: map[int]docLink{1: {Article: "book", Block: 40, Word: &word}}}
	articles = []ArticleDef{brief, {ID: "book", Title: "Rivers", Kind: "book", Paras: book}}

	a := NewApp(d, store)
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)
	p.open(a, articles[0])
	if p.sess == nil {
		t.Fatalf("the brief should be a sitting")
	}
	queued := func() []string {
		var out []string
		fs, _ := filepath.Glob(filepath.Join(dir, "data", "queue", "*.json"))
		for _, f := range fs {
			b, _ := os.ReadFile(f)
			if strings.Contains(string(b), `"book"`) {
				out = append(out, string(b))
			}
		}
		return out
	}

	// tap the quote
	s := p.top().Art
	var hit *pageWord
	for i := range s.pages[s.cur].words {
		if w := &s.pages[s.cur].words[i]; w.Para == 1 {
			hit = w
			break
		}
	}
	if hit == nil {
		t.Fatalf("the quote is not laid out")
	}
	x, y := (hit.R.Min.X+hit.R.Max.X)/2, (hit.R.Min.Y+hit.R.Max.Y)/2
	a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
	a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	top := p.top()
	if !top.Peek || top.Art.def.ID != "book" {
		t.Fatalf("a tap on the quote should peek at the book, top is %+v", top)
	}
	if lo, hi := top.Art.wordSpan(top.Idx); word < lo || word > hi {
		t.Fatalf("peek opened on words %d..%d, want the page with word %d", lo, hi, word)
	}
	if a.ReturnLabel() != "back to the brief" {
		t.Fatalf("footer label %q", a.ReturnLabel())
	}
	if p.sess != nil {
		t.Fatalf("a peek is not a sitting")
	}

	// page through to the end and past it
	for i := 0; i < 200; i++ {
		p.Key(a, KeyEvent{Code: 194, Press: true})
		p.Key(a, KeyEvent{Code: 194, Press: false})
	}
	time.Sleep(10 * time.Millisecond)
	if q := queued(); len(q) != 0 {
		t.Fatalf("peeking recorded %d ops for the book: %v", len(q), q)
	}
	if pr := store.Progress["book"]; pr != nil {
		t.Fatalf("peeking moved the book's position: %+v", pr)
	}
	if p.reflect != nil {
		t.Fatalf("the end of a peek is not the end of the reading")
	}

	// back
	a.OnReturn()
	if top := p.top(); top.Peek || top.Art.def.ID != "brief" {
		t.Fatalf("back should land on the brief, top is %+v", top)
	}
	if p.sess == nil || p.sess.art.def.ID != "brief" {
		t.Fatalf("back on the brief is a new sitting")
	}
	if a.ReturnLabel() != "" {
		t.Fatalf("no way back once back")
	}
	// a link to read a document opens it as reading, and back is up to the brief
	a.OnPeek(docLink{Article: "book", Block: -1, Open: true})
	if top := p.top(); top.Peek || top.Art.def.ID != "book" || p.sess == nil || a.ReturnLabel() != "" {
		t.Fatalf("an open link should open the book to read, top %+v", top)
	}
	p.ascend(a)
	if top := p.top(); top.Art == nil || top.Art.def.ID != "brief" || p.sess == nil || p.sess.art.def.ID != "brief" {
		t.Fatalf("up from a read link lands on the brief")
	}
	// opening the book for real afterwards starts where its own position is
	p.ascend(a)
	p.open(a, articles[1])
	if top := p.top(); top.Peek || top.Idx != 0 {
		t.Fatalf("the book opened normally should start at its own place, got page %d peek=%v", top.Idx, top.Peek)
	}
}
