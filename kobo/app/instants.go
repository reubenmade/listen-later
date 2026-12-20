package main

import (
	"encoding/json"
	"image"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Instants: ephemeral documents an agent pushes to the reader (a recipe, a
// card before a call) — "a paper printer for agents, but e-ink". They are
// documents, not cards, and they live apart from the queue:
//
//	<data>/library/instants.json   their own index (the server's "instants" key)
//	<data>/library/<id>.json       the body, fetched like any document's
//
// They are never in `articles`, so the reading list, the groups, the review
// list and the curator's views cannot show them. What this file holds:
//
//   - the list (instantDefs) and its page (LvlInstants, RenderInstants);
//   - the ribbon on the right edge that opens it (drawInstantTab);
//   - "Need this again?", the page at the end of an instant (InstantPrompt),
//     which sends the owner's choice as an "instant" op;
//   - (chord.go) the both-page-buttons chord that fetches and shows what is waiting.

// instantDefs: the live instants, newest first (server order).
var instantDefs []ArticleDef

// instantLives are the lives the owner can give an instant, and the words on
// the buttons. "forever" and "archive" are not durations.
var instantLives = map[string]time.Duration{"hour": time.Hour, "day": 24 * time.Hour, "week": 7 * 24 * time.Hour}

func readInstantIndex(dataDir string) []libMeta {
	var idx []libMeta
	if data, err := os.ReadFile(filepath.Join(libDir(dataDir), "instants.json")); err == nil {
		if err := json.Unmarshal(data, &idx); err != nil {
			log.Printf("instants: corrupt index: %v", err)
		}
	}
	return idx
}

func writeInstantIndex(dataDir string, idx []libMeta) {
	data, err := json.MarshalIndent(idx, "", " ")
	if err == nil {
		err = writeFileAtomic(filepath.Join(libDir(dataDir), "instants.json"), data)
	}
	if err != nil {
		log.Printf("instants: could not write the index: %v", err)
	}
}

// instantLive: kept forever, or not yet past its expiry. The server sweeps
// the expired ones too; this is for the time between syncs.
func instantLive(m libMeta, now time.Time) bool {
	if m.Saved || m.ExpiresAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, m.ExpiresAt)
	return err != nil || t.After(now)
}

// LoadInstants reads the instants on the card into instantDefs. Never touches
// `articles`.
func LoadInstants(dataDir string, store *Store) {
	var out []ArticleDef
	now := time.Now()
	for _, m := range readInstantIndex(dataDir) {
		if !instantLive(m, now) {
			continue
		}
		if p := m.Progress; p != nil && store != nil {
			store.MergeServerProgress(m.ID, p.Block, p.Word, p.Pct, p.Finished, p.TS)
		}
		def, ok := defFromLib(dataDir, m)
		if !ok {
			continue // listed but not fetched yet
		}
		def.Instant, def.Saved = true, m.Saved
		out = append(out, def)
	}
	instantDefs = out
}

func instantByID(id string) *ArticleDef {
	for i := range instantDefs {
		if instantDefs[i].ID == id {
			return &instantDefs[i]
		}
	}
	return nil
}

// setInstantLife is the owner's choice: queue it for the server and apply it
// here at once, so the list is right before the next sync. life is "hour",
// "day", "week", "forever" or "archive".
func setInstantLife(a *App, id, life string) {
	a.Store.InstantLife(id, life)
	dir := a.Store.dir
	var out []libMeta
	for _, m := range readInstantIndex(dir) {
		if m.ID == id {
			switch life {
			case "archive":
				continue
			case "forever":
				m.Saved, m.ExpiresAt = true, ""
			default:
				m.Saved = false
				m.ExpiresAt = time.Now().UTC().Add(instantLives[life]).Format(time.RFC3339)
			}
		}
		out = append(out, m)
	}
	writeInstantIndex(dir, out)
	LoadInstants(dir, a.Store)
	log.Printf("instants: %s -> %s", id, life)
}

// ------------------------------------------------------------ the page

const qInstantH = 150

func instantsPerPage(a *App) int { return max((contentRect(a).Dy()-qHeadH+40)/qInstantH, 2) }

// instantsPerPageCached: rows per page as last laid out, for the pager's
// page count (set when the page is opened and drawn; the shape can change on rotation).
var instantsPerPageCached = 5

// drawRibbon: a bookmark ribbon, w by h, with a swallowtail cut in its end.
func drawRibbon(c *image.RGBA, x, y, w, h int, g uint8) {
	FillRect(c, image.Rect(x, y, x+w, y+h), g)
	notch := w / 2
	mid := x + w/2
	for k := 0; k < notch; k++ {
		hw := (w / 2) * (notch - k) / notch
		HLine(c, mid-hw, mid+hw, y+h-1-k, 1, 255)
	}
}

// RenderInstants draws one page of the instants page: newest first; one
// that was kept forever carries a ribbon and says so. A tap opens it in the
// ordinary reader.
func RenderInstants(a *App, p *Pager, page int, r image.Rectangle) []coverHit {
	c := a.D.Canvas()
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	right := ""
	if n := len(instantDefs); n > 0 {
		right = plural(n, "instant")
	}
	y := queueHeader(c, r, "Instants", right, true)
	HLine(c, x0, x1, y, 2, 0)
	y += 18
	if len(instantDefs) == 0 {
		DrawStringTop(c, Bold, "Nothing here right now.", x0, y+20, 0)
		y += Bold.Line + 40
		y = WrapDrawMax(c, Body, "Instants are things your assistants send you to use now and then let go: a recipe while you cook, a card before a call. They stay for a day unless you keep them.", x0, y, x1-x0, 60, 6)
		WrapDrawMax(c, Body, "To fetch any that are waiting, press both page buttons together.", x0, y+Body.Line, x1-x0, 90, 3)
		return nil
	}
	per := instantsPerPage(a)
	instantsPerPageCached = per
	var hits []coverHit
	for _, d := range instantDefs[min(page*per, len(instantDefs)):min((page+1)*per, len(instantDefs))] {
		d := d
		row := image.Rect(x0, y, x1, y+qInstantH)
		x := x0
		if d.Saved {
			drawRibbon(c, x0, y+14, 14, 44, 0)
			x += 30
		}
		fig := fmtDur(max(d.Mins, 1))
		fw := Measure(Small, fig)
		DrawStringTop(c, Bold, fitText(Bold, d.Title, x1-x-fw-40), x, y+12, 0)
		DrawStringTop(c, Small, fig, x1-fw, y+20, 0)
		sub := "kept"
		if !d.Saved {
			sub = expiryLabel(d.ExpiresAt)
		}
		if d.AddedBy != "" {
			sub = "from " + authorName(d.AddedBy) + "  ·  " + sub
		}
		if d.Reactive != nil {
			sub = "interactive  ·  " + sub
		}
		DrawStringTop(c, Small, fitText(Small, sub, x1-x), x, y+12+Bold.Line+4, 90)
		if d.Dek != "" {
			DrawStringTop(c, Small, fitText(Small, d.Dek, x1-x), x, y+12+Bold.Line+Small.Line+8, 140)
		}
		HLine(c, x0, x1, y+qInstantH-12, 1, 200)
		doc := d
		hits = append(hits, coverHit{row, func() { p.openInstantDef(a, doc) }})
		y += qInstantH
	}
	return hits
}

// ---------------------------------------------------------- the ribbon

const (
	instantTabW = 44
	instantTabH = 150
)

// showsInstantTab: the ribbon is on the pager's own surfaces (Today, the
// queue and its lists, the stats) and not inside a document — reading is
// immersive, and the right margin there is where notes are written — nor on
// the instants page, which it would only open again.
func (a *App) showsInstantTab() bool {
	p, ok := a.top().(*Pager)
	if !ok || a.modal != nil {
		return false
	}
	k := p.top().Kind
	return k != LvlArticle && k != LvlInstants
}

func (a *App) instantTabRect() image.Rectangle {
	y := StatusBarH + 120
	return image.Rect(a.W-instantTabW, y, a.W, y+instantTabH)
}

// drawInstantTab draws the ribbon on the right edge (never the left, which is
// the frontlight's): ink with a count when instants are waiting, a pale
// outline of the same ribbon when none are, so the page is always reachable.
func (a *App) drawInstantTab() {
	if !a.showsInstantTab() {
		return
	}
	c := a.D.Canvas()
	r := a.instantTabRect()
	n := len(instantDefs)
	if n == 0 {
		drawRibbon(c, r.Min.X, r.Min.Y, instantTabW, instantTabH, 225)
		return
	}
	drawRibbon(c, r.Min.X, r.Min.Y, instantTabW, instantTabH, 0)
	s := "9+"
	if n < 10 {
		s = string(rune('0' + n))
	}
	DrawStringTop(c, Bold, s, r.Min.X+(instantTabW-Measure(Bold, s))/2, r.Min.Y+16, 255)
}

// instantTabTap opens the instants page when the ribbon is tapped.
func (a *App) instantTabTap(t Touch) bool {
	if t.Kind != TouchUp || t.Pen || !a.showsInstantTab() || a.OnInstants == nil {
		return false
	}
	if !image.Pt(t.X, t.Y).In(a.instantTabRect().Inset(-22)) {
		return false
	}
	a.OnInstants()
	return true
}

// ------------------------------------------------------- the pager's part

// openInstants goes to the instants page, from wherever the pager is. Up from
// it returns there.
func (p *Pager) openInstants(a *App) {
	if p.top().Kind == LvlInstants {
		a.Render(RefreshFull)
		return
	}
	p.leaveReading(a)
	instantsPerPageCached = instantsPerPage(a)
	p.last["instants"] = 0
	p.push(a, Level{Kind: LvlInstants})
}

// openInstantDef opens an instant in the ordinary reader.
func (p *Pager) openInstantDef(a *App, def ArticleDef) {
	p.leaveReading(a)
	p.openAt(a, def, -1)
}

// leaveReading closes the sitting of the document on screen (and the page
// after its last page) before something else is opened over it.
func (p *Pager) leaveReading(a *App) {
	if p.top().Kind == LvlArticle {
		rxFlush(a.Store, 0) // inputs changed in a reactive instant go up at once (reactive.go)
		p.dropReflect(a)
		p.instant = nil
		p.endSession(a)
	}
}

// ---------------------------------------------------------- the end prompt

// InstantPrompt is the page after the last page of an instant, in place of
// the reflection a document gets: "Need this again?". A choice is queued for
// the server and the instant is left; paging on without choosing leaves its
// life as it was.
type InstantPrompt struct {
	def  ArticleDef
	btns []*Button
}

func newInstantPrompt(a *App, def ArticleDef) *InstantPrompt {
	return &InstantPrompt{def: def}
}

func (ip *InstantPrompt) choose(a *App, p *Pager, life string) {
	rxFlush(a.Store, 0)
	setInstantLife(a, ip.def.ID, life)
	p.instant = nil
	p.endSession(a)
	if len(p.levels) > 1 {
		p.levels = p.levels[:len(p.levels)-1]
	}
	if t := p.top(); t.Kind == LvlInstants {
		t.Idx = clamp(t.Idx, 0, max(p.count(t)-1, 0))
	}
	a.Render(RefreshFull)
}

func (ip *InstantPrompt) Render(a *App) {
	c := a.D.Canvas()
	p, _ := a.top().(*Pager)
	m, w := reflM, a.W-2*reflM
	ip.btns = ip.btns[:0]
	y := StatusBarH + 80
	DrawStringTop(c, Small, "THE END OF AN INSTANT", m, y, 90)
	y += Small.Line + 6
	y = WrapDrawMax(c, H1, "Need this again?", m, y, w, 0, 1)
	y = WrapDrawMax(c, Body, ip.def.Title, m, y+10, w, 90, 2)
	if lbl := expiryLabel(ip.def.ExpiresAt); lbl != "" && !ip.def.Saved {
		DrawStringTop(c, Small, lbl+" unless you say", m, y+8, 120)
		y += Small.Line + 8
	}
	y += 40
	HLine(c, m, a.W-m, y, 2, 0)
	y += 44

	gap := 16
	bw := (w - 3*gap) / 4
	for i, o := range []struct{ label, life string }{{"1 hour", "hour"}, {"1 day", "day"}, {"1 week", "week"}, {"Forever", "forever"}} {
		o := o
		x := m + i*(bw+gap)
		ip.btns = append(ip.btns, &Button{R: image.Rect(x, y, x+bw, y+110), Label: o.label, Fill: o.life == "forever", Bold: true,
			OnTap: func() {
				if p != nil {
					ip.choose(a, p, o.life)
				}
			}})
	}
	y += 110 + 28
	ip.btns = append(ip.btns, &Button{R: image.Rect(m, y, m+bw*2+gap, y+86), Label: "Archive",
		OnTap: func() {
			if p != nil {
				ip.choose(a, p, "archive")
			}
		}})
	y += 86 + 48
	WrapDrawMax(c, Small, "Press on without choosing and it stays as it is. Forever keeps it on the instants page, out of your reading list.", m, y, w, 110, 3)
	for _, b := range ip.btns {
		b.Draw(c)
	}
}

func (ip *InstantPrompt) Touch(a *App, t Touch) {
	if t.Kind == TouchUp {
		hitButtons(a, t, ip.btns)
	}
}
