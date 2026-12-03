package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func paperTestDef() ArticleDef {
	return ArticleDef{ID: "b", Kind: "book",
		Paras: []string{"Chapter One", "one two three four five six seven eight nine ten.", "", "eleven twelve thirteen fourteen fifteen."},
		Kinds: []string{"h", "p", "img", "p"},
		Pages: []printPage{{"ix", 0, 0}, {"1", 1, 4}, {"2", 3, 0}}}
}

func TestPaperIndex(t *testing.T) {
	d := paperTestDef()
	x := newPaperIndex(&d)
	if x.total != 17 || x.pages[1] != 6 || x.pages[2] != 12 {
		t.Fatalf("total %d pages %v", x.total, x.pages)
	}
	if b, w := x.local(12); b != 3 || w != 0 {
		t.Fatalf("local(12) = %d,%d: a figure holds no words, the place is after it", b, w)
	}
	if x.pageAt(11) != 1 || x.pageAt(12) != 2 {
		t.Fatalf("pageAt")
	}
	if got := x.words(0, 4); got != "Chapter One — one" {
		t.Fatalf("words across a heading: %q", got)
	}
	// the owner's copy numbers two higher
	if x.paperLabel(1, 2) != "3" || x.paperLabel(0, 2) != "ix" || x.pageForPaper("4", 2) != 2 || x.pageForPaper("2", 2) != -1 {
		t.Fatalf("shifted labels")
	}
	if x.lastLabel(0) != "2" {
		t.Fatalf("lastLabel %q", x.lastLabel(0))
	}
}

func TestPaperPace(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	b := &paperBook{FixWord: 1000}
	b.Start(t0)
	if g := b.Guess(t0.Add(10 * time.Minute)); g != 1000+int(10*paperDefaultWPM) {
		t.Fatalf("guess at the default pace: %d", g)
	}
	b.Fix(t0.Add(10*time.Minute), 1000+3000) // read 300 a minute
	if b.WPM != 300 {
		t.Fatalf("first correction sets the pace: %v", b.WPM)
	}
	if g := b.Guess(t0.Add(20 * time.Minute)); g != 4000+3000 {
		t.Fatalf("moves on from the correction at the learned pace: %d", g)
	}
	b.Stop(t0.Add(20*time.Minute), 1<<30)
	if b.Running || b.FixWord != 7000 || b.Guess(t0.Add(time.Hour)) != 7000 {
		t.Fatalf("stopped clock does not move")
	}
	b.Fix(t0.Add(time.Hour), 100) // a correction while stopped teaches nothing
	if b.WPM != 300 {
		t.Fatalf("pace changed while stopped: %v", b.WPM)
	}
}

func TestPaperStateSyncs(t *testing.T) {
	dir := t.TempDir()
	st := OpenStore(dir)
	paperState = nil
	setPaperMode(st, "b", true)
	q, _ := filepath.Glob(filepath.Join(dir, "queue", "*-event-*.json"))
	if len(q) != 1 {
		t.Fatalf("turning paper on sends one paper event, got %d", len(q))
	}
	data, _ := os.ReadFile(q[0])
	if !strings.Contains(string(data), `"type": "paper"`) || !strings.Contains(string(data), `"mode": "paper"`) {
		t.Fatalf("event: %s", data)
	}
	setPaperMode(st, "b", true) // no change, nothing sent
	if q, _ := filepath.Glob(filepath.Join(dir, "queue", "*-event-*.json")); len(q) != 1 {
		t.Fatalf("an unchanged mode was sent again")
	}
	mine := paperStoreFor(st).Books["b"].TS
	// an older state from the server is ignored; a newer one is taken whole
	old := &paperSync{Mode: "screen", Shift: 5, TS: "2020-01-01T00:00:00Z"}
	if adoptServerPaper(st, []libMeta{{ID: "b", Paper: old}}) {
		t.Fatalf("adopted an older state")
	}
	newer := &paperSync{Mode: "screen", Shift: -2, Checked: true, WPM: 250, TS: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	if !adoptServerPaper(st, []libMeta{{ID: "b", Paper: newer}, {ID: "c"}}) {
		t.Fatalf("did not adopt a newer state")
	}
	b := paperStoreFor(st).Books["b"]
	if b.Mode != "screen" || b.Shift != -2 || !b.Checked || b.WPM != 250 || b.TS == mine {
		t.Fatalf("adopted %+v", b)
	}
	def := ArticleDef{ID: "b", Pages: []printPage{{"1", 0, 0}}}
	if paperMode(st, &def) {
		t.Fatalf("the book should now open on screen")
	}
	paperState = nil // reloads from paper.json
	if paperStoreFor(st).Books["b"].Shift != -2 {
		t.Fatalf("not saved")
	}
}
