//go:build sim

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// instantRig: a library of one article and two instants on a card, an app
// with the pager on Today, and the data dir for looking at what was queued.
type instantRig struct {
	a    *App
	p    *Pager
	dir  string
	save func()
}

func writeBody(t *testing.T, dir, id, title string, paras int) {
	t.Helper()
	var blocks []map[string]any
	for i := 0; i < paras; i++ {
		blocks = append(blocks, map[string]any{"t": "p", "text": strings.Repeat("Stir the onions slowly and keep the heat low. ", 12)})
	}
	data, _ := json.Marshal(map[string]any{"id": id, "title": title, "blocks": blocks})
	if err := os.WriteFile(filepath.Join(dir, "library", id+".json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func newInstantRig(t *testing.T) *instantRig {
	t.Helper()
	InitFonts()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	os.MkdirAll(filepath.Join(data, "library"), 0755)
	store := OpenStore(data)

	index := []libMeta{{ID: "art", Title: "A real article", Hash: "h1", Mins: 5, Words: 600}}
	soon := time.Now().UTC().Add(5 * time.Hour).Format(time.RFC3339)
	instants := []libMeta{
		{ID: "new", Title: "Pre-call card", Hash: "h2", Mins: 2, Words: 300, ExpiresAt: soon, AddedBy: "whip", Instant: true},
		{ID: "kept", Title: "Dal recipe", Hash: "h3", Mins: 3, Words: 400, Saved: true, AddedBy: "whip", Instant: true},
	}
	ij, _ := json.Marshal(index)
	os.WriteFile(filepath.Join(data, "library", "index.json"), ij, 0644)
	nj, _ := json.Marshal(instants)
	os.WriteFile(filepath.Join(data, "library", "instants.json"), nj, 0644)
	writeBody(t, data, "art", "A real article", 30)
	writeBody(t, data, "new", "Pre-call card", 30) // long enough to be several pages
	writeBody(t, data, "kept", "Dal recipe", 1)

	savedArticles, savedInstants := articles, instantDefs
	t.Cleanup(func() { articles, instantDefs = savedArticles, savedInstants })
	if LoadLibrary(data, store) != 1 {
		t.Fatalf("the queue should hold exactly the one article")
	}
	d := NewSimDisplay(filepath.Join(root, "out"), 1264, 1680)
	a := NewApp(d, store)
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)
	return &instantRig{a: a, p: p, dir: data}
}

func (r *instantRig) queued(substr string) []string {
	var out []string
	fs, _ := filepath.Glob(filepath.Join(r.dir, "queue", "*.json"))
	for _, f := range fs {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), substr) {
			out = append(out, string(b))
		}
	}
	return out
}

func (r *instantRig) toEnd(t *testing.T) {
	t.Helper()
	for i := 0; i < 500 && r.p.top().Idx < len(r.p.top().Art.pages)-1; i++ {
		r.p.lateral(r.a, 1)
	}
	if r.p.top().Idx != len(r.p.top().Art.pages)-1 {
		t.Fatalf("could not reach the last page")
	}
}

func TestInstantsNeverJoinTheQueue(t *testing.T) {
	r := newInstantRig(t)
	for _, d := range articles {
		if d.Instant || d.ID == "new" || d.ID == "kept" {
			t.Fatalf("instant %q is in the reading list", d.ID)
		}
	}
	if shownCount() != 1 {
		t.Fatalf("the index shows %d documents, want 1", shownCount())
	}
	if len(instantDefs) != 2 || !instantDefs[0].Instant || !instantDefs[1].Saved {
		t.Fatalf("instants loaded wrongly: %+v", instantDefs)
	}
	_ = r
}

func TestExpiredInstantIsNotListed(t *testing.T) {
	r := newInstantRig(t)
	idx := readInstantIndex(r.dir)
	idx[0].ExpiresAt = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	writeInstantIndex(r.dir, idx)
	LoadInstants(r.dir, r.a.Store)
	if len(instantDefs) != 1 || instantDefs[0].ID != "kept" {
		t.Fatalf("only the kept one should be left, got %+v", instantDefs)
	}
}

func TestRibbonOpensTheInstantsPage(t *testing.T) {
	r := newInstantRig(t)
	if !r.a.showsInstantTab() {
		t.Fatalf("the ribbon should show on Today")
	}
	tab := r.a.instantTabRect()
	x, y := (tab.Min.X+tab.Max.X)/2, (tab.Min.Y+tab.Max.Y)/2
	r.a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
	r.a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	if r.p.top().Kind != LvlInstants {
		t.Fatalf("a tap on the ribbon should open the instants page, top is %v", r.p.top().Kind)
	}
	if r.a.showsInstantTab() {
		t.Fatalf("the ribbon should not show on the instants page itself")
	}
	r.a.D.(*SimDisplay).Snap("instants-page")
	// the page lists both, newest first, and a tap opens the reader
	if len(r.p.coverHits) != 2 {
		t.Fatalf("want a row for each of two instants, got %d", len(r.p.coverHits))
	}
	h := r.p.coverHits[0].R
	x, y = (h.Min.X+h.Max.X)/2, (h.Min.Y+h.Max.Y)/2
	r.a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
	r.a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
	if top := r.p.top(); top.Kind != LvlArticle || top.Art.def.ID != "new" {
		t.Fatalf("a tap on the first row should open that instant, top is %+v", top)
	}
	if r.a.showsInstantTab() {
		t.Fatalf("the ribbon stays away from the reader")
	}
	if r.p.sess != nil {
		t.Fatalf("reading an instant is not a sitting")
	}
}

func TestEmptyInstantsPageExplainsItself(t *testing.T) {
	r := newInstantRig(t)
	instantDefs = nil
	r.p.openInstants(r.a)
	if r.p.top().Kind != LvlInstants || len(r.p.coverHits) != 0 {
		t.Fatalf("an empty page has nothing to tap")
	}
	r.a.D.(*SimDisplay).Snap("instants-empty")
}

func TestEndOfInstantAsksAndSkipLeavesLifeAlone(t *testing.T) {
	r := newInstantRig(t)
	r.p.openInstantDef(r.a, instantDefs[0])
	r.toEnd(t)
	r.p.lateral(r.a, 1)
	if r.p.instant == nil || r.p.reflect != nil {
		t.Fatalf("the last page of an instant should ask \"Need this again?\", not reflect")
	}
	r.a.D.(*SimDisplay).Snap("instant-prompt")
	r.p.lateral(r.a, 1) // on without choosing
	if r.p.instant != nil || r.p.top().Kind == LvlArticle {
		t.Fatalf("paging on should leave the instant")
	}
	if got := r.queued(`"instant"`); len(got) != 0 {
		t.Fatalf("skipping must queue nothing, queued %v", got)
	}
	if len(r.queued(`"finish"`)) != 0 {
		t.Fatalf("an instant is never finished")
	}
}

func TestEndOfInstantChoices(t *testing.T) {
	for _, c := range []struct{ life string }{{"hour"}, {"day"}, {"week"}, {"forever"}, {"archive"}} {
		r := newInstantRig(t)
		r.p.openInstantDef(r.a, instantDefs[0])
		r.toEnd(t)
		r.p.lateral(r.a, 1)
		r.p.instant.choose(r.a, r.p, c.life)
		if r.p.instant != nil || r.p.top().Kind == LvlArticle {
			t.Fatalf("%s: a choice should leave the instant", c.life)
		}
		got := r.queued(`"instant"`)
		if len(got) != 1 || !strings.Contains(got[0], `"life": "`+c.life+`"`) || !strings.Contains(got[0], `"article": "new"`) {
			t.Fatalf("%s: queued %v", c.life, got)
		}
		d := instantByID("new")
		switch c.life {
		case "archive":
			if d != nil {
				t.Fatalf("archived instant is still listed")
			}
		case "forever":
			if d == nil || !d.Saved || d.ExpiresAt != "" {
				t.Fatalf("forever: %+v", d)
			}
		default:
			exp, err := time.Parse(time.RFC3339, d.ExpiresAt)
			want := instantLives[c.life]
			if err != nil || d.Saved || time.Until(exp) < want-time.Minute || time.Until(exp) > want+time.Minute {
				t.Fatalf("%s: expires %q (%v)", c.life, d.ExpiresAt, err)
			}
		}
	}
}
