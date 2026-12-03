//go:build sim

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// AGENT-04: an agent's reply to a highlight the owner made long ago comes as
// a card on Today. A tap looks at the passage (a peek: nothing recorded),
// with the reply open over it, and puts the card away; back lands on Today.
func TestNoteCardPeeksAndShowsTheReply(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if o := os.Getenv("SIM_OUT"); o != "" { // keep the pictures
		out = o
	}
	d := NewSimDisplay(out, 1264, 1680)
	store := OpenStore(filepath.Join(dir, "data"))
	savedA, savedN, savedF := articles, agentNotes, feed
	defer func() { articles, agentNotes, feed = savedA, savedN, savedF }()

	var book []string
	for i := 0; i < 60; i++ {
		book = append(book, strings.Repeat("The river carves the valley slowly and the sea waits. ", 12))
	}
	articles = []ArticleDef{{ID: "book", Title: "Rivers", Kind: "book", Paras: book}}
	s, e, para := 40*120, 40*120+5, 40
	reply := AgentNote{ID: "n-1", Article: "book", Author: "grokbot", Parent: "hl-old", Start: &s, End: &e, Para: &para,
		Text: "The river carves the valley", CreatedAt: "2026-12-03T10:00:00Z"}
	reply.Note.Text = "Erosion is the patient kind of power."
	again := AgentNote{ID: "n-2", Article: "book", Author: "grokbot", Parent: "n-1", CreatedAt: "2026-12-03T10:05:00Z"}
	again.Note.Text = "And it never hurries."
	agentNotes = map[string][]AgentNote{"book": {reply, again}}
	if th := threadsFor("book"); len(th) != 1 || th[0].ID != "n-1" {
		t.Fatalf("a reply to the owner's highlight should start a thread on the page, got %+v", th)
	}
	if r := repliesTo("book", "n-1"); len(r) != 1 || r[0].ID != "n-2" {
		t.Fatalf("the thread should hold the second reply, got %+v", r)
	}

	feed = []Card{{ID: "c-1", Agent: "grokbot", AgentName: "GrokBot", Kind: "quote", Title: "Replied to your highlight",
		Body: []byte(`{"article_id":"book","text":"The river carves the valley","yours":"patience","reply":"Erosion is the patient kind of power.",` +
			`"note":"GrokBot: Erosion","note_id":"n-2","block":40,"word":4800,"peek":true}`),
		Actions: []string{"open", "done", "dismiss"}}}

	a := NewApp(d, store)
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)
	d.Snap("note-card")

	var tap *cardHit
	for i := range p.dash.hits {
		if p.dash.hits[i].Card == "c-1" && p.dash.hits[i].R.Dy() > 100 {
			tap = &p.dash.hits[i]
		}
	}
	if tap == nil {
		t.Fatalf("the note card has no tap target: %+v", p.dash.hits)
	}
	tap.Act()
	top := p.top()
	if !top.Peek || top.Art.def.ID != "book" {
		t.Fatalf("a tap should peek at the book, top is %+v", top)
	}
	if lo, hi := top.Art.wordSpan(top.Idx); 4800 < lo || 4800 > hi {
		t.Fatalf("peek opened on words %d..%d, want 4800", lo, hi)
	}
	ns, ok := a.modal.(*NoteSheet)
	if !ok || ns.note.ID != "n-1" {
		t.Fatalf("the thread should open over the passage at its top, modal %T", a.modal)
	}
	a.Render(RefreshFull)
	d.Snap("note-card-peek")
	if a.ReturnLabel() != "back to Today" {
		t.Fatalf("footer label %q", a.ReturnLabel())
	}
	if !feed[0].Gone {
		t.Fatalf("the card should be put away once looked at")
	}
	fs, _ := filepath.Glob(filepath.Join(dir, "data", "queue", "*.json"))
	var acts []string
	for _, f := range fs {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), `"book"`) && !strings.Contains(string(b), "card-action") {
			t.Fatalf("peeking recorded reading: %s", b)
		}
		if strings.Contains(string(b), `"card-action"`) {
			acts = append(acts, string(b))
		}
	}
	if len(acts) != 2 || !strings.Contains(strings.Join(acts, ""), `"done"`) {
		t.Fatalf("want open + done card actions, got %v", acts)
	}
	if store.Progress["book"] != nil {
		t.Fatalf("the book's place moved")
	}
	a.CloseModal()
	a.OnReturn()
	if p.top().Kind == LvlArticle {
		t.Fatalf("back should land on Today")
	}
}
