//go:build sim

package main

import (
	"encoding/json"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"time"
)

// The simulator's reactive instant: the fixtures tools/reactive_testdata.py
// makes from the SERVER's own code (testdata/), put on the card the way a
// sync leaves them, so the screens below are drawn from exactly what a real
// server would send.

const rxFixtureID = "rx-cac-test"
const rxPopcornID = "rx-popcorn-test"

// rxInstallFixture puts the fixture reactive instant on the card (body, spec,
// picture, instants index) and returns its listing. fromDir: where testdata/ is.
func rxInstallFixture(dataDir, fromDir string) (libMeta, error) {
	return rxInstallNamed(dataDir, fromDir, "cac", rxFixtureID, "Decide before Friday: do we put more into ads?")
}

// rxInstallNamed: the same for any fixture tools/reactive_testdata.py makes
// (testdata/reactive-<name>.*), listed under id.
func rxInstallNamed(dataDir, fromDir, name, id, note string) (libMeta, error) {
	lib := libDir(dataDir)
	if err := os.MkdirAll(lib, 0755); err != nil {
		return libMeta{}, err
	}
	body, err := os.ReadFile(filepath.Join(fromDir, "reactive-"+name+".body.json"))
	if err != nil {
		return libMeta{}, err
	}
	raw, err := os.ReadFile(filepath.Join(fromDir, "reactive-"+name+".rx.json"))
	if err != nil {
		return libMeta{}, err
	}
	var f rxFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return libMeta{}, err
	}
	var m libMeta
	if err := json.Unmarshal(body, &m); err != nil {
		return libMeta{}, err
	}
	m.ID = id
	m.Instant, m.AddedBy, m.AddedNote = true, "whip", note
	m.ExpiresAt = time.Now().UTC().Add(20 * time.Hour).Format(time.RFC3339)
	m.Reactive = &rxMeta{V: 1, Hash: f.Hash, Rev: f.State.Rev}
	if err := writeFileAtomic(filepath.Join(lib, m.ID+".json"), body); err != nil {
		return m, err
	}
	if err := writeFileAtomic(rxPath(dataDir, m.ID), raw); err != nil {
		return m, err
	}
	for _, im := range f.Images {
		for _, ext := range []string{"png", "jpg"} {
			if img, err := os.ReadFile(filepath.Join(fromDir, "reactive-"+name+"-"+im.ID+"."+ext)); err == nil {
				if err := writeFileAtomic(rxImgPath(dataDir, m.ID, im.ID, im.SHA), img); err != nil {
					return m, err
				}
			}
		}
	}
	idx := append(readInstantIndex(dataDir), m)
	writeInstantIndex(dataDir, idx)
	return m, nil
}

// simPen is a scripted pen: hover, press the side button, slide, let go.
type simPen struct{ a *App }

func (p simPen) ev(kind TouchKind, x, y int, button, contact bool) {
	t := Touch{Kind: kind, X: x, Y: y, Pen: true, Button: button}
	if contact {
		t.Pressure = 2000
	}
	p.a.Dispatch(t)
}

func (p simPen) hover(x, y int) { p.ev(TouchHover, x, y, false, false) }
func (p simPen) scrub(x0, y, x1 int) {
	p.ev(TouchHover, x0, y, true, false)
	steps := 12
	for i := 1; i <= steps; i++ {
		p.ev(TouchHover, x0+(x1-x0)*i/steps, y, true, false)
	}
}
func (p simPen) release(x, y int) { p.ev(TouchHover, x, y, false, false) }

func (p simPen) tap(x, y int) {
	p.ev(TouchDown, x, y, false, true)
	p.ev(TouchUp, x, y, false, false)
}

// finger drag, as for a slider
func (p simPen) fingerDrag(x0, y, x1 int) {
	p.a.Dispatch(Touch{Kind: TouchDown, X: x0, Y: y, Pressure: 2000})
	for i := 1; i <= 10; i++ {
		p.a.Dispatch(Touch{Kind: TouchMove, X: x0 + (x1-x0)*i/10, Y: y, Pressure: 2000})
	}
	p.a.Dispatch(Touch{Kind: TouchUp, X: x1, Y: y})
}

func rxHitNamed(art *Article, kind, name string) *rxHit {
	for i := range art.rxv.hits {
		if art.rxv.hits[i].Kind == kind && art.rxv.hits[i].Name == name {
			return &art.rxv.hits[i]
		}
	}
	return nil
}

func centre(r image.Rectangle) (int, int) { return (r.Min.X + r.Max.X) / 2, (r.Min.Y + r.Max.Y) / 2 }

// simReactive: a reactive instant opened from the instants page, page by page,
// then driven: scrub a value, drag a slider, pick an option.
func simReactive(a *App, pg *Pager, d *SimDisplay) {
	savedInstants := instantDefs
	defer func() { instantDefs = savedInstants }()
	if _, err := rxInstallFixture(a.Store.dir, "testdata"); err != nil {
		log.Printf("sim: FAIL reactive fixture: %v", err)
		return
	}
	LoadInstants(a.Store.dir, a.Store)
	def := instantByID(rxFixtureID)
	if def == nil || def.Reactive == nil {
		log.Printf("sim: FAIL the reactive instant did not load")
		return
	}
	pg.openInstants(a)
	d.Snap("reactive-instants-list")
	pg.openInstantDef(a, *def)
	art := pg.top().Art
	if art == nil || art.def.Reactive == nil {
		log.Printf("sim: FAIL the reactive instant did not open")
		return
	}
	log.Printf("sim: reactive instant: %d pages", len(art.pages))
	pen := simPen{a}

	// every page, as the owner first finds it
	for i := range art.pages {
		art.cur = i
		pg.top().Idx = i
		a.Render(RefreshFull)
		d.Snap(fmt.Sprintf("reactive-page%d", i+1))
	}

	// scrub the ad spend in the sentence on page 1, with the pen
	art.cur, pg.top().Idx = 0, 0
	a.Render(RefreshFull)
	h := rxHitNamed(art, "tok", "spend")
	if h == nil {
		log.Printf("sim: FAIL no scrubbable value on page 1")
		return
	}
	x, y := centre(h.R)
	pen.hover(x, y)
	d.Snap("reactive-hover")
	pen.scrub(x, y, x+220)
	time.Sleep(rxPaintEvery + 20*time.Millisecond) // the device's loop ticks between events
	a.Tick()
	d.Snap("reactive-scrubbing")
	pen.release(x+220, y)
	time.Sleep(rxSettleWait + 20*time.Millisecond)
	a.Tick()
	d.Snap("reactive-scrubbed")
	log.Printf("sim: spend scrubbed to %v, new customers %s", def.Reactive.State["spend"], def.Reactive.text("new"))

	// the choice, on a page that has one
	for i := range art.pages {
		art.cur, pg.top().Idx = i, i
		a.Render(RefreshFull)
		if o := rxHitNamed(art, "opt", "channel"); o != nil {
			for k := range art.rxv.hits {
				if art.rxv.hits[k].Kind == "opt" && art.rxv.hits[k].Opt == "podcast" {
					ox, oy := centre(art.rxv.hits[k].R)
					pen.tap(ox, oy)
				}
			}
			d.Snap("reactive-choice")
			break
		}
	}
	// the slider, with a finger
	for i := range art.pages {
		art.cur, pg.top().Idx = i, i
		a.Render(RefreshFull)
		if s := rxHitNamed(art, "slider", "churn"); s != nil {
			_, sy := centre(s.R)
			sy = s.R.Min.Y + Small.Line + 8 + 34
			pen.fingerDrag(s.Track[0]+10, sy, s.Track[0]+(s.Track[1]-s.Track[0])*3/4)
			d.Snap("reactive-slider")
			break
		}
	}
	rxFlush(a.Store, 0)
	pg.ascend(a)
}

// simPopcorn: the showcase document, "Why popcorn pops", every page in colour
// as the owner first finds it, then the temperature value scrubbed with the pen.
func simPopcorn(a *App, pg *Pager, d *SimDisplay) {
	savedInstants := instantDefs
	defer func() { instantDefs = savedInstants }()
	if _, err := rxInstallNamed(a.Store.dir, "testdata", "popcorn", rxPopcornID, "The popcorn lecture: why some kernels refuse."); err != nil {
		log.Printf("sim: FAIL popcorn fixture: %v", err)
		return
	}
	LoadInstants(a.Store.dir, a.Store)
	def := instantByID(rxPopcornID)
	if def == nil || def.Reactive == nil {
		log.Printf("sim: FAIL the popcorn instant did not load")
		return
	}
	pg.openInstants(a)
	pg.openInstantDef(a, *def)
	art := pg.top().Art
	if art == nil || art.def.Reactive == nil {
		log.Printf("sim: FAIL the popcorn instant did not open")
		return
	}
	log.Printf("sim: popcorn: %d pages", len(art.pages))
	for i := range art.pages {
		art.cur, pg.top().Idx = i, i
		a.Render(RefreshFull)
		d.Snap(fmt.Sprintf("popcorn-page%02d", i+1))
	}
	// scrub the temperature wherever it is first written as a value in the prose
	pen := simPen{a}
	for i := range art.pages {
		art.cur, pg.top().Idx = i, i
		a.Render(RefreshFull)
		if h := rxHitNamed(art, "tok", "temp"); h != nil {
			x, y := centre(h.R)
			pen.hover(x, y)
			pen.scrub(x, y, x-160)
			time.Sleep(rxPaintEvery + 20*time.Millisecond)
			a.Tick()
			pen.release(x-160, y)
			time.Sleep(rxSettleWait + 20*time.Millisecond)
			a.Tick()
			d.Snap("popcorn-scrubbed")
			log.Printf("sim: popcorn temp scrubbed to %v, pressure %s", def.Reactive.State["temp"], def.Reactive.text("pressure"))
			break
		}
	}
	rxFlush(a.Store, 0)
	pg.ascend(a)
}
