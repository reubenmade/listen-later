//go:build sim

package main

import (
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// countDisplay records every refresh the app asks the panel for.
type countDisplay struct {
	*SimDisplay
	refreshes []rxRefresh
}

type rxRefresh struct {
	R    image.Rectangle
	Mode RefreshMode
}

func (c *countDisplay) Refresh(r image.Rectangle, m RefreshMode) {
	c.refreshes = append(c.refreshes, rxRefresh{r, m})
}

type rxRig struct {
	a   *App
	p   *Pager
	d   *countDisplay
	dir string
	art *Article
	pen simPen
}

// newRxRig: a card with one article and the fixture reactive instant, opened.
func newRxRig(t *testing.T) *rxRig {
	t.Helper()
	return newRxRigFor(t, "cac", rxFixtureID)
}

// newRxRigFor: the same rig opened on any fixture of tools/reactive_testdata.py.
func newRxRigFor(t *testing.T, name, id string) *rxRig {
	t.Helper()
	InitFonts()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	os.MkdirAll(filepath.Join(data, "library"), 0755)
	store := OpenStore(data)
	ij, _ := json.Marshal([]libMeta{{ID: "art", Title: "A real article", Hash: "h1", Mins: 5, Words: 600}})
	os.WriteFile(filepath.Join(data, "library", "index.json"), ij, 0644)
	writeBody(t, data, "art", "A real article", 30)
	if _, err := rxInstallNamed(data, "testdata", name, id, "a note"); err != nil {
		t.Fatal(err)
	}
	savedArticles, savedInstants := articles, instantDefs
	rxLoaded = map[string]map[string]*rxSaved{}
	t.Cleanup(func() {
		articles, instantDefs = savedArticles, savedInstants
		rxLoaded = map[string]map[string]*rxSaved{}
	})
	LoadLibrary(data, store)
	d := &countDisplay{SimDisplay: NewSimDisplay(filepath.Join(root, "out"), 1264, 1680)}
	a := NewApp(d, store)
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)
	def := instantByID(id)
	if def == nil || def.Reactive == nil {
		t.Fatalf("the reactive instant did not load: %v", def)
	}
	p.openInstantDef(a, *def)
	art := p.top().Art
	if art == nil || art.def.Reactive == nil {
		t.Fatal("it did not open as a reactive instant")
	}
	return &rxRig{a: a, p: p, d: d, dir: data, art: art, pen: simPen{a}}
}

func (r *rxRig) goTo(page int) {
	r.art.cur, r.p.top().Idx = page, page
	r.a.Render(RefreshFull)
}

// pageOf: the first page holding something (a hit kind and variable).
func (r *rxRig) pageOf(kind, name string) bool {
	for i := range r.art.pages {
		r.goTo(i)
		if rxHitNamed(r.art, kind, name) != nil {
			return true
		}
	}
	return false
}

func (r *rxRig) queued(substr string) []string {
	var out []string
	fs, _ := filepath.Glob(filepath.Join(r.dir, "queue", "*.json"))
	for _, f := range fs {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), substr) {
			out = append(out, string(b))
		}
	}
	return out
}

func (r *rxRig) tick(wait time.Duration) {
	time.Sleep(wait)
	r.a.Tick()
}

// The device counts the words of every block as the server's plain-text body
// does, so a highlight anywhere means the same on every client.
func TestRxWordsAgreeWithTheServersPlainText(t *testing.T) {
	r := newRxRig(t)
	body, err := os.ReadFile("testdata/reactive-cac.body.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc libArticle
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Blocks) != len(r.art.def.Reactive.Spec.Blocks) {
		t.Fatalf("%d paragraphs for %d blocks", len(doc.Blocks), len(r.art.def.Reactive.Spec.Blocks))
	}
	want, got := 0, map[int]int{}
	for _, b := range doc.Blocks {
		want += len(strings.Fields(b.Text))
	}
	for _, pg := range r.art.pages {
		for _, w := range pg.words {
			got[w.Para]++
		}
	}
	for i, b := range doc.Blocks {
		k := r.art.def.Reactive.Spec.Blocks[i].T
		if k == "heading" || k == "prose" || k == "callout" {
			if n := len(strings.Fields(b.Text)); got[i] != n {
				t.Errorf("block %d (%s): %d words here, %d in the plain text", i, k, got[i], n)
			}
		}
	}
	if r.art.nWords != want {
		t.Errorf("the document counts %d words here and %d in the plain text", r.art.nWords, want)
	}
	if r.art.nWords != doc.Words && doc.Words != 0 {
		t.Errorf("listing says %d words, layout counts %d", doc.Words, r.art.nWords)
	}
}

// A layout never depends on where the inputs are: it must not reflow mid-scrub,
// and the owner's inputs must not move a highlight or a note.
func TestRxLayoutDoesNotDependOnTheInputs(t *testing.T) {
	r := newRxRig(t)
	rects := func() []image.Rectangle {
		var out []image.Rectangle
		for _, pg := range r.art.pages {
			for _, w := range pg.words {
				out = append(out, w.R)
			}
			for _, pl := range pg.rx {
				out = append(out, pl.R)
			}
		}
		return out
	}
	before := rects()
	d := r.art.def.Reactive
	d.setNum("spend", 20000)
	d.setNum("cac", 40)
	d.setNum("churn", 1)
	d.setChoice("channel", "podcast")
	r.art.paginate(r.a)
	after := rects()
	if len(before) != len(after) {
		t.Fatalf("%d placed things, then %d", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("thing %d moved from %v to %v when the inputs changed", i, before[i], after[i])
		}
	}
}

func TestRxScrubWithPenAndSideButton(t *testing.T) {
	r := newRxRig(t)
	d := r.art.def.Reactive
	if !r.pageOf("tok", "spend") {
		t.Fatal("no scrubbable value on any page")
	}
	h := rxHitNamed(r.art, "tok", "spend")
	x, y := centre(h.R)
	start, newBefore := d.num("spend"), d.Env["new"]
	r.pen.hover(x, y)
	r.pen.scrub(x, y, x+170)
	if got := d.num("spend"); got <= start {
		t.Fatalf("scrubbing right should raise the spend: %v -> %v", start, got)
	}
	if d.Env["new"] <= newBefore {
		t.Errorf("customers a month should follow the spend: %v -> %v", newBefore, d.Env["new"])
	}
	if d.num("spend") != rxSnap(d.vars["spend"], d.num("spend")) {
		t.Errorf("the value is off the step grid: %v", d.num("spend"))
	}
	r.pen.release(x+170, y)
	if r.art.rxv.holds() {
		t.Error("letting go of the button should end the scrub")
	}
	// scrubbing far past the end stays in range
	h = rxHitNamed(r.art, "tok", "spend")
	x, y = centre(h.R)
	r.pen.scrub(x, y, x+5000)
	r.pen.release(x+5000, y)
	if d.num("spend") != 20000 {
		t.Errorf("clamped to the maximum, got %v", d.num("spend"))
	}
	// a calc is not touchable
	if rxHitNamed(r.art, "tok", "new") != nil {
		t.Error("a computed value must not be a scrub target")
	}
}

func TestRxSliderWithAFingerAndNoPageTurn(t *testing.T) {
	r := newRxRig(t)
	d := r.art.def.Reactive
	if !r.pageOf("slider", "churn") {
		t.Fatal("no slider")
	}
	s := rxHitNamed(r.art, "slider", "churn")
	sy := s.R.Min.Y + Small.Line + 8 + 34
	page := r.art.cur
	r.pen.fingerDrag(s.Track[0]+10, sy, s.Track[1]-10)
	if d.num("churn") < 14 {
		t.Errorf("dragged to the right end, churn is %v", d.num("churn"))
	}
	if r.p.top().Art.cur != page || r.p.top().Kind != LvlArticle {
		t.Error("a finger dragging a slider must not turn the page")
	}
}

func TestRxChoiceByTap(t *testing.T) {
	r := newRxRig(t)
	d := r.art.def.Reactive
	if !r.pageOf("opt", "channel") {
		t.Fatal("no options")
	}
	for _, h := range r.art.rxv.hits {
		if h.Kind == "opt" && h.Opt == "search" {
			x, y := centre(h.R)
			r.pen.tap(x, y)
		}
	}
	if d.State["channel"] != "search" {
		t.Fatalf("channel is %v", d.State["channel"])
	}
	if got := d.Env["cac_eff"]; got < 152 || got > 154 { // 180 * 0.85
		t.Errorf("the choice should feed the computed cost: %v", got)
	}
}

// Inputs are saved to the card first, queued for the server later (and once on
// leaving), whole, with the time they were set; nothing is lost on a restart.
func TestRxInputsPersistFirstThenQueue(t *testing.T) {
	r := newRxRig(t)
	d := r.art.def.Reactive
	r.pageOf("tok", "spend")
	h := rxHitNamed(r.art, "tok", "spend")
	x, y := centre(h.R)
	r.pen.scrub(x, y, x+120)
	r.pen.release(x+120, y)
	if len(r.queued("reactive-state")) != 0 {
		t.Fatal("nothing should be queued for the server the instant a value changes")
	}
	saved, err := os.ReadFile(rxStatePath(r.dir))
	if err != nil || !strings.Contains(string(saved), `"pending":true`) || !strings.Contains(string(saved), rxFixtureID) {
		t.Fatalf("the change must be on the card at once: %v %s", err, saved)
	}
	// a restart before anything was sent: the inputs come back, still pending
	want := d.num("spend")
	rxLoaded = map[string]map[string]*rxSaved{}
	instantDefs = nil
	LoadInstants(r.dir, r.a.Store)
	again := instantByID(rxFixtureID).Reactive
	if again.num("spend") != want || !again.pending {
		t.Fatalf("after a restart: spend %v (want %v), pending %v", again.num("spend"), want, again.pending)
	}
	// quiet for a few seconds, the op is queued; leaving would do the same at once
	again.changed = time.Now().Add(-time.Minute)
	rxFlush(r.a.Store, rxSendQuiet)
	ops := r.queued("reactive-state")
	if len(ops) != 1 {
		t.Fatalf("want one reactive-state op, got %d", len(ops))
	}
	var op struct {
		Op   string
		Data struct {
			Article string
			Vars    map[string]any
			TS      string
		}
	}
	json.Unmarshal([]byte(ops[0]), &op)
	if op.Op != "reactive-state" || op.Data.Article != rxFixtureID || op.Data.Vars["spend"] != want || op.Data.TS == "" {
		t.Errorf("the op: %+v", op)
	}
	if len(op.Data.Vars) != 5 {
		t.Errorf("the whole set goes each time, got %v", op.Data.Vars)
	}
	if again.pending {
		t.Error("sent, so no longer pending")
	}
	rxFlush(r.a.Store, 0)
	if len(r.queued("reactive-state")) != 1 {
		t.Error("nothing new to send: no second op")
	}
}

func TestRxLeavingSendsAtOnce(t *testing.T) {
	r := newRxRig(t)
	r.pageOf("opt", "channel")
	for _, h := range r.art.rxv.hits {
		if h.Kind == "opt" && h.Opt == "podcast" {
			x, y := centre(h.R)
			r.pen.tap(x, y)
		}
	}
	r.p.leaveReading(r.a)
	if len(r.queued("reactive-state")) != 1 {
		t.Fatalf("leaving the document should queue the choice, got %d ops", len(r.queued("reactive-state")))
	}
}

// Never a refresh per input event: a long scrub is a handful of bounded
// refreshes and one settling pass, never the whole screen.
func TestRxRefreshDiscipline(t *testing.T) {
	r := newRxRig(t)
	r.pageOf("tok", "spend")
	h := rxHitNamed(r.art, "tok", "spend")
	x, y := centre(h.R)
	r.d.refreshes = nil
	events := 0
	r.pen.ev(TouchHover, x, y, true, false)
	for i := 0; i < 200; i++ { // a fast, long scrub: 200 events inside a quarter second
		r.pen.ev(TouchHover, x+i, y, true, false)
		events++
	}
	during := len(r.d.refreshes)
	if during > 3 {
		t.Errorf("%d screen updates for %d pen events inside one paint interval", during, events)
	}
	r.tick(rxPaintEvery + 20*time.Millisecond) // the trailing paint: the last value is never lost
	r.pen.release(x+200, y)
	r.tick(rxSettleWait + 20*time.Millisecond)
	full := r.a.D.Bounds()
	settled := false
	for _, f := range r.d.refreshes {
		if f.R.Dx()*f.R.Dy() >= full.Dx()*full.Dy()/2 {
			t.Errorf("a scrub refreshed %v: only what changed may be sent", f.R)
		}
		if f.Mode == RefreshGC16Part {
			settled = true
		}
	}
	if !settled {
		t.Error("no settling pass after the gesture")
	}
	if n := len(r.d.refreshes); n > 8 {
		t.Errorf("%d refreshes for one scrub", n)
	}
	if r.art.def.Reactive.num("spend") <= 8000 {
		t.Error("the trailing paint should have kept the final value")
	}
}

// Old builds and old documents: no spec, or a spec that does not match its
// body, is plain text as it always was.
func TestRxOldCardsAndMismatchesAreJustText(t *testing.T) {
	r := newRxRig(t)
	// the listing without the "reactive" key: what a server before this sent
	idx := readInstantIndex(r.dir)
	for i := range idx {
		idx[i].Reactive = nil
	}
	writeInstantIndex(r.dir, idx)
	rxLoaded = map[string]map[string]*rxSaved{}
	LoadInstants(r.dir, r.a.Store)
	if d := instantByID(rxFixtureID); d == nil || d.Reactive != nil || len(d.Paras) != 12 {
		t.Fatalf("without the key it is plain text: %+v", d)
	}
	// a spec for another body (paragraphs and blocks differ)
	idx[0].Reactive = &rxMeta{V: 1}
	writeInstantIndex(r.dir, idx)
	raw, _ := os.ReadFile(rxPath(r.dir, rxFixtureID))
	var f rxFile
	json.Unmarshal(raw, &f)
	f.Spec.Blocks = f.Spec.Blocks[:5]
	bad, _ := json.Marshal(f)
	os.WriteFile(rxPath(r.dir, rxFixtureID), bad, 0644)
	LoadInstants(r.dir, r.a.Store)
	if d := instantByID(rxFixtureID); d == nil || d.Reactive != nil {
		t.Fatal("a spec that does not match its body must be ignored")
	}
	// a version this build does not draw
	f.V, f.Spec.V = 2, 2
	json.Unmarshal(raw, &f)
	f.Spec.V = 2
	bad, _ = json.Marshal(f)
	os.WriteFile(rxPath(r.dir, rxFixtureID), bad, 0644)
	LoadInstants(r.dir, r.a.Store)
	if d := instantByID(rxFixtureID); d == nil || d.Reactive != nil {
		t.Fatal("a newer spec version than this build draws must fall back to the text")
	}
	// and the plain article still opens and paginates
	a := NewArticle(r.a, *instantByID(rxFixtureID))
	if len(a.pages) == 0 || a.nWords == 0 {
		t.Error("the plain text did not paginate")
	}
}

func TestRxServerAndLocalInputsTheNewerWins(t *testing.T) {
	r := newRxRig(t)
	var f rxFile
	raw, _ := os.ReadFile(rxPath(r.dir, rxFixtureID))
	json.Unmarshal(raw, &f)
	set := func(ts string, spend float64) {
		f.State.Vars, f.State.TS = map[string]any{"spend": spend}, ts
		b, _ := json.Marshal(f)
		os.WriteFile(rxPath(r.dir, rxFixtureID), b, 0644)
		instantDefs = nil
		LoadInstants(r.dir, r.a.Store)
	}
	// nothing local: the server's
	rxLoaded = map[string]map[string]*rxSaved{}
	set("2026-12-20T10:00:00Z", 12000)
	if got := instantByID(rxFixtureID).Reactive.num("spend"); got != 12000 {
		t.Fatalf("the server's inputs when there are none here: %v", got)
	}
	// ours, newer
	rxLoaded[r.a.Store.dir] = map[string]*rxSaved{rxFixtureID: {Vars: map[string]any{"spend": 4000.0}, TS: "2026-12-20T11:00:00Z"}}
	set("2026-12-20T10:00:00Z", 12000)
	if got := instantByID(rxFixtureID).Reactive.num("spend"); got != 4000 {
		t.Fatalf("our newer inputs: %v", got)
	}
	// the server's, newer
	set("2026-12-20T12:00:00Z", 9000)
	if got := instantByID(rxFixtureID).Reactive.num("spend"); got != 9000 {
		t.Fatalf("a newer server copy: %v", got)
	}
}

// Margin ink, highlights and the end-of-instant prompt are the reader's own and
// keep working on a reactive instant.
func TestRxInkAndTheEndPromptStillWork(t *testing.T) {
	r := newRxRig(t)
	r.goTo(0)
	var line *pageWord
	for i := range r.art.pages[0].words {
		if w := &r.art.pages[0].words[i]; w.Style == 0 {
			line = w
			break
		}
	}
	if line == nil {
		t.Fatal("no text on the first page")
	}
	before := len(r.a.Store.Margins)
	y := line.R.Min.Y + 10
	r.a.Dispatch(Touch{Kind: TouchDown, X: 24, Y: y, Pen: true, Pressure: 2000})
	for i := 1; i <= 8; i++ {
		r.a.Dispatch(Touch{Kind: TouchMove, X: 24 + i*4, Y: y + i*8, Pen: true, Pressure: 2000})
	}
	r.a.Dispatch(Touch{Kind: TouchUp, X: 56, Y: y + 64, Pen: true})
	if len(r.a.Store.Margins) != before+1 {
		t.Fatalf("a pen stroke in the margin of a reactive instant should be saved as ink (%d -> %d)", before, len(r.a.Store.Margins))
	}
	mi := r.a.Store.Margins[len(r.a.Store.Margins)-1]
	if mi.Article != rxFixtureID || mi.Para != line.Para {
		t.Errorf("ink is anchored to %s para %d, want %s para %d", mi.Article, mi.Para, rxFixtureID, line.Para)
	}
	if len(r.queued("add-margin")) != 1 {
		t.Error("the ink was not queued for the server (it is how a note reaches the sender)")
	}
	// on to the last page, and past it: "Need this again?"
	for i := 0; i < len(r.art.pages)+1 && r.p.instant == nil; i++ {
		r.p.lateral(r.a, 1)
	}
	if r.p.instant == nil {
		t.Fatal("the end of a reactive instant must still ask \"Need this again?\"")
	}
	r.p.instant.choose(r.a, r.p, "week")
	if len(r.queued(`"life": "week"`)) != 1 {
		t.Error("the life choice was not queued")
	}
}

// The picture and the spec reach the card by sync, the spec file last.
func TestRxSyncFetchesSpecAndPictures(t *testing.T) {
	raw, _ := os.ReadFile("testdata/reactive-cac.rx.json")
	var f rxFile
	json.Unmarshal(raw, &f)
	img, _ := os.ReadFile("testdata/reactive-cac-funnel.png")
	if len(img) == 0 {
		// The PNG fixtures are binary and may be absent from a text-only
		// snapshot of the repo; sync only needs non-empty picture bytes
		// (it never decodes them), so stand in some.
		img = []byte("stand-in picture bytes")
	}
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits[req.URL.Path]++
		if req.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 401)
			return
		}
		switch {
		case req.URL.Path == "/api/kobo/reactive/doc1":
			w.Write(raw)
		case req.URL.Path == "/api/kobo/reactive/doc1/img/funnel":
			w.Write(img)
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.MkdirAll(libDir(dir), 0755)
	c := SyncConfig{Server: srv.URL, Token: "tok", Device: "t"}
	m := libMeta{ID: "doc1", Reactive: &rxMeta{V: 1, Hash: f.Hash, Rev: 0}}
	var res SyncResult
	if err := syncReactive(c, dir, m, &res); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(rxPath(dir, "doc1")); err != nil {
		t.Fatal("the spec was not left on the card")
	}
	if st, err := os.Stat(rxImgPath(dir, "doc1", "funnel", f.Images[0].SHA)); err != nil || st.Size() != int64(len(img)) {
		t.Fatal("the picture was not left on the card")
	}
	// up to date: nothing is fetched again
	if err := syncReactive(c, dir, m, &res); err != nil || hits["/api/kobo/reactive/doc1"] != 1 {
		t.Errorf("a current copy was fetched again: %v %v", err, hits)
	}
	// a changed spec (new hash) is fetched again
	m.Reactive.Hash = "changed"
	syncReactive(c, dir, m, &res)
	if hits["/api/kobo/reactive/doc1"] != 2 {
		t.Errorf("a new spec was not fetched: %v", hits)
	}
	// a picture missing from the card is fetched even when the spec is current
	os.Remove(rxImgPath(dir, "doc1", "funnel", f.Images[0].SHA))
	m.Reactive.Hash = f.Hash
	syncReactive(c, dir, m, &res)
	if hits["/api/kobo/reactive/doc1/img/funnel"] < 2 {
		t.Errorf("a lost picture was not fetched again: %v", hits)
	}
}

// The prune at the end of a sync must keep what belongs to a listed instant and
// drop what does not.
func TestRxFilesBelongToTheirDocument(t *testing.T) {
	for name, id := range map[string]string{
		"abc.rx.json":               "abc",
		"abc.json":                  "abc",
		"abc-rximg-funnel-1f2e.dat": "abc",
		"abc-img3.dat":              "abc",
	} {
		if got := libFileID(name); got != id {
			t.Errorf("%s belongs to %q, not %q", name, id, got)
		}
	}
}
