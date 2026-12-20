package main

import (
	"encoding/json"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Pager implements the recursive navigation model from
// INTERACTION-PATTERNS.md §0:
//
//   - physical buttons  = lateral movement among siblings at this depth
//   - tap               = descend into the shown sibling's children
//   - long-press either button = ascend one level
//
// The top level loops (Summary → Index → Ponderings → Summary…); deeper
// levels clamp at their edges. Tap NEVER pages; buttons NEVER change depth.
// Each level remembers where you left it, so re-entering restores position.

type LevelKind int

const (
	LvlCategories LevelKind = iota // 0: Summary | Index cover | Deck cover
	LvlGroups                      // the queue grouped one way (Mode): its groups
	LvlPrune                       // the curator's drop proposals, to answer one by one
	LvlIndex                       // pages of the document list
	LvlArticle                     // one article's pages (leaf)
	LvlStats                       // reading stats (stats.go), from the band on Today
	LvlInstants                    // the instants page (instants.go), from the ribbon on the right edge
)

type Level struct {
	Kind LevelKind
	Idx  int      // sibling index at this depth
	Art  *Article // LvlArticle payload
	Mode string   // LvlGroups: "length" | "type" | "topic" | "source"
	// Peek: a document opened from a passage quoted elsewhere (a brief's
	// highlights, FEED-10), to look at the place and come back. Nothing done
	// here is reading: no open event, no session, no position, no finish.
	Peek bool
	// Passing: a list only passed through on the way into a document (the
	// desk's and Today's openings go by Everything). Finishing the document
	// skips it and goes straight back to the reading list.
	Passing bool
}

const longPress = 550 * time.Millisecond

// BtnSwap flips the physical page-button direction (config: swapbtn).
var BtnSwap bool

type Pager struct {
	levels    []Level
	ret       *returnPoint // see returnPoint
	retLoaded bool
	dash      *Dashboard
	arts      map[string]*Article // cached views: highlights/pagination persist
	last      map[string]int      // remembered sibling index per level identity
	hits      []indexHit          // tappable entries on the visible index page
	down      map[int]time.Time   // pressed-at per key code (long-press timing)

	coverHits []coverHit  // tap targets on the visible home-stack cover
	chrome    bool        // reader: status bar + running head called up
	swipeAt   image.Point // where the finger went down (page swipe)
	swiping   bool
	store     *Store
	groupsPer int // group rows per page on this screen shape
	prunePer  int
	ghost     int // page-turn ghosting accumulated since the last full flash
	attached  bool
	sess      *readSession // the sitting in progress, if a document is open
	reflect   *ReflectPage // the page after the last page, while it is up (reflect.go)
	instant   *InstantPrompt // "Need this again?", the same place for an instant (instants.go)
}

// readSession measures one sitting in one document, for the reading stats:
// ACTIVE seconds (a gap longer than idleCap between page turns counts as
// idleCap — you put the device down), and the pages and words actually read.
//
// A page counts as read only when you stayed on it long enough to have read
// it (readDwell). The words of a session are the words on those pages, not
// the span between the first and last page touched: a jump through the
// contents, a link to a note or a run of flicked pages is travel, not
// reading. Counting the span made a 95-second sitting in a long book report
// 137,000 words.
type readSession struct {
	art    *Article
	start  time.Time
	last   time.Time
	active time.Duration
	on     pageVisit             // the page in front of you since `last`
	dwell  map[int]time.Duration // time on each page, keyed by its first word
	seen   map[int]pageVisit     // what each of those pages held
}

// pageVisit is what one page held when you were on it. It is captured on
// arrival, because a change of font or margins repaginates the document
// under the session.
type pageVisit struct {
	lo, words, block int
}

const idleCap = 3 * time.Minute

// readMaxWPM is the fastest pace that still counts as reading. Average adult
// silent reading is about 240 words a minute; this is two and a half times
// that. A page left sooner than its words allow at this pace was skimmed or
// flicked past. (1,000 until 2026-12-03, when the owner ruled that anything
// that fast was not read; the server drops a sitting faster than this,
// pkm/reading.py READ_MAX_WPM.)
const readMaxWPM = 600

// readMinDwell is the least time on a page that counts, however few words it
// holds (the tail of a chapter, a page with one figure).
const readMinDwell = 2 * time.Second

// readDwell is how long a page of n words must stay up to count as read.
func readDwell(n int) time.Duration {
	if d := time.Duration(n) * time.Minute / readMaxWPM; d > readMinDwell {
		return d
	}
	return readMinDwell
}

// visit is what page pg holds, for the session.
func (s *Article) visit(pg int) pageVisit {
	pg = clamp(pg, 0, len(s.pages)-1)
	w := s.pages[pg].words
	if len(w) == 0 {
		return pageVisit{lo: -1 - pg, block: s.blockAt(pg)} // no words: its own key
	}
	return pageVisit{lo: w[0].Idx, words: w[len(w)-1].Idx - w[0].Idx + 1, block: w[0].Para}
}

func (p *Pager) startSession(a *Article, pg int) {
	p.sess = newSession(a, pg, wallNow())
}

func newSession(a *Article, pg int, now time.Time) *readSession {
	return &readSession{art: a, start: now, last: now, on: a.visit(pg),
		dwell: map[int]time.Duration{}, seen: map[int]pageVisit{}}
}

// tick credits the time since the last page change to the page that was up,
// then moves to page pg.
func (s *readSession) tick(pg int) { s.step(wallNow(), pg) }

func (s *readSession) step(now time.Time, pg int) {
	gap := now.Sub(s.last)
	if gap > idleCap {
		gap = idleCap
	}
	if gap > 0 {
		s.active += gap
		s.dwell[s.on.lo] += gap
		s.seen[s.on.lo] = s.on
	}
	s.last = now
	s.on = s.art.visit(pg)
}

// tally is what the sitting read: pages and words on pages that stayed up
// long enough to be read, and the range of blocks they cover (the block of
// the page you ended on when none did).
func (s *readSession) tally() (pages, words, blockLo, blockHi int) {
	pages, words, blockLo, blockHi, _ = s.tallyTime()
	return
}

// tallyTime is tally with the time spent on the pages read: the sitting's
// reading time. Time on pages flicked past, jumped through or left too soon
// is travel and is not reported.
func (s *readSession) tallyTime() (pages, words, blockLo, blockHi int, read time.Duration) {
	blockLo, blockHi = s.on.block, s.on.block
	first := true
	for k, d := range s.dwell {
		v := s.seen[k]
		if d < readDwell(v.words) {
			continue
		}
		pages++
		words += v.words
		read += d
		if first {
			blockLo, blockHi, first = v.block, v.block, false
		}
		blockLo, blockHi = min(blockLo, v.block), max(blockHi, v.block)
	}
	return
}

// endSession closes the sitting and queues it for the server. Called when you
// leave the document, when the device sleeps and when the app exits.
func (p *Pager) endSession(a *App) {
	s := p.sess
	if s == nil {
		return
	}
	p.sess = nil
	s.tick(s.art.cur)
	pages, words, blockLo, blockHi, read := s.tallyTime()
	secs := int(read.Seconds())
	if secs < 10 || words == 0 {
		return // a glance, or only travel (a jump, a link, flicking): not reading
	}
	a.Store.Event("session", s.art.def.ID, map[string]any{
		"seconds": secs, "pages": pages, "words": words,
		"local_day": s.start.Format("2006-01-02"), "started": s.start.UTC().Format(time.RFC3339),
		"block_from": blockLo, "block_to": blockHi,
	})
	habitSitting(s.start.Format("2006-01-02"), secs, words) // the Today band moves now, not at the next sync
	log.Printf("pager: session %q %ds, %d pages, %d words", s.art.def.Title, secs, pages, words)
}

// attach wires the pager into the app's hooks (it is the only screen that
// knows which document is open).
func (p *Pager) attach(a *App) {
	p.attached = true
	p.store = a.Store
	a.Background = func() { p.endSession(a) }
	a.selecting = func() bool { t := p.top(); return t.Kind == LvlArticle && t.Art.btnMode != btnNone }
	a.OnLayoutChange = func() { p.relayout(a) }
	a.OpenDoc = func() string {
		if t := p.top(); t.Kind == LvlArticle {
			return t.Art.def.ID
		}
		return ""
	}
	a.OnRemotePosition = func(block int) bool {
		t := p.top()
		if t.Kind != LvlArticle || t.Peek {
			return false
		}
		page := t.Art.pageForBlock(block)
		if page == t.Idx {
			return false
		}
		t.Idx, t.Art.cur = page, page
		return true
	}
	a.OnInstants = func() { p.openInstants(a) }
	a.OnInstant = func(id string) {
		if d := instantByID(id); d != nil {
			p.openInstantDef(a, *d)
		}
	}
	a.OnDocMenu = func() { p.docMenu(a) }
	a.OnGotoBlock = func(block int) { p.jump(a, block) }
	a.OnGotoNote = func(block int) { p.goToNote(a, block) }
	a.OnReturn = func() { p.goBack(a) }
	a.OnPeek = func(l docLink) { p.peek(a, l) }
	a.OnLink = func(l libLink, text string) { p.openLink(a, l, text) }
	a.ReturnLabel = func() string {
		if t := p.top(); t.Kind == LvlArticle && t.Peek {
			return "back to " + p.peekFrom()
		}
		return ""
	}
	a.ReturnPage = func() int {
		if t := p.top(); t.Kind == LvlArticle {
			if r, pg := p.retFor(a, t.Art); r != nil && pg != t.Art.cur {
				return pg + 1
			}
		}
		return 0
	}
	a.OnGoto = func(page int) {
		t := p.top()
		if t.Kind != LvlArticle {
			return
		}
		t.Idx = clamp(page, 0, len(t.Art.pages)-1)
		p.turned(a, t)
		p.ghost = 0
		a.Render(RefreshFull)
	}
}

// relayout re-flows the open document after a reader-settings change, keeping
// you on the paragraph you were reading. Cached views of other documents are
// dropped (they re-paginate when next opened).
func (p *Pager) relayout(a *App) {
	p.arts = map[string]*Article{}
	t := p.top()
	if t.Kind == LvlIndex {
		t.Idx = clamp(t.Idx, 0, len(indexPages)-1)
	}
	if t.Kind != LvlArticle {
		return
	}
	block := t.Art.blockAt(t.Idx)
	v := NewArticle(a, t.Art.def)
	p.arts[v.def.ID] = v
	if p.sess != nil && p.sess.art == t.Art {
		p.sess.art = v
	}
	t.Art = v
	t.Idx = v.pageForBlock(block)
	v.cur = t.Idx
}

// open descends into a document at the place you left it — on this device or
// any other (the store holds the newest position from the last sync).
func (p *Pager) open(a *App, art ArticleDef) { p.openAt(a, art, -1) }

// openAt opens a document at a block (a card naming where to start, FEED-06)
// instead of the reading position; block < 0 is the reading position.
func (p *Pager) openAt(a *App, art ArticleDef, block int) {
	if block < 0 && paperMode(a.Store, &art) {
		p.openPaper(a, art) // a book read beside its paper copy (READ-16)
		return
	}
	v, ok := p.arts[art.ID]
	if !ok {
		v = NewArticle(a, art)
		p.arts[art.ID] = v
	}
	lvl := Level{Kind: LvlArticle, Art: v}
	if block >= 0 {
		p.last[ident(&lvl)] = v.pageForBlock(block)
	} else if pr := a.Store.Progress[art.ID]; pr != nil && !pr.Finished {
		p.last[ident(&lvl)] = v.pageForBlock(pr.Block)
	}
	if !art.Instant { // an instant is not reading: no open, no sitting (the server leaves it out of the stats too)
		a.Store.Event("open", art.ID, map[string]any{"pages": len(v.pages)})
	}
	p.push(a, lvl)
	if !art.Instant {
		p.startSession(v, p.top().Idx)
	}
}

// jump moves to the page holding a block (contents list).
// returnPoint is where the reader left the text to look something up at the
// back of the book (a note). While one is set the reader shows a "back to
// p. N" button on every page, the document menu offers the same, and the
// reading position is not moved by wandering about in the notes. It is kept
// on the card, so sleep or a restart does not lose the way back.
type returnPoint struct {
	Art   string `json:"article"`
	Block int    `json:"block"`
	Word  int    `json:"word"` // the first word of the page that was left
}

func (p *Pager) retPath(a *App) string { return filepath.Join(a.Store.dir, "return.json") }

func (p *Pager) setReturn(a *App, r *returnPoint) {
	p.ret = r
	if r == nil {
		os.Remove(p.retPath(a))
		return
	}
	if data, err := json.Marshal(r); err == nil {
		writeFileAtomic(p.retPath(a), data)
	}
}

// retFor is the return point for the open document, with the page it is on
// now (pages move when the layout changes).
func (p *Pager) retFor(a *App, art *Article) (*returnPoint, int) {
	if !p.retLoaded {
		p.retLoaded = true
		var r returnPoint
		if data, err := os.ReadFile(p.retPath(a)); err == nil && json.Unmarshal(data, &r) == nil && r.Art != "" {
			p.ret = &r
		}
	}
	if p.ret == nil || art == nil || p.ret.Art != art.def.ID {
		return nil, 0
	}
	return p.ret, art.pageForWord(p.ret.Word, p.ret.Block)
}

// goToNote leaves the text for a block at the back, remembering the way back.
func (p *Pager) goToNote(a *App, block int) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	if t.Peek {
		p.jump(a, block) // peeking already: the way back is to the brief
		return
	}
	if r, _ := p.retFor(a, t.Art); r == nil { // a second hop from the notes keeps the first way back
		lo, _ := t.Art.wordSpan(t.Art.cur)
		p.setReturn(a, &returnPoint{Art: t.Art.def.ID, Block: t.Art.blockAt(t.Art.cur), Word: lo})
	}
	p.jump(a, block)
}

// peek opens the place a quoted passage comes from (FEED-10): the
// document at that page, on a level of its own above the one quoting it, so
// that the way back is the way up. The sitting in the quoting document ends
// here and a new one starts on the way back; none is kept for the peek.
func (p *Pager) peek(a *App, l docLink) {
	var def *ArticleDef
	for i := range articles {
		if articles[i].ID == l.Article {
			def = &articles[i]
			break
		}
	}
	if def == nil {
		Toast(a, "That document isn't on this device yet — sync first")
		return
	}
	if l.Open { // to read it: an ordinary open, one level up from the brief
		p.endSession(a)
		p.chrome = false
		p.open(a, *def)
		return
	}
	v, ok := p.arts[def.ID]
	if !ok {
		v = NewArticle(a, *def)
		p.arts[def.ID] = v
	}
	pg := v.pageForBlock(l.Block)
	if l.Word != nil {
		pg = v.pageForWord(*l.Word, l.Block)
	}
	p.endSession(a)
	p.chrome = false
	lvl := Level{Kind: LvlArticle, Art: v, Peek: true}
	p.pushQuiet(lvl)
	t := p.top()
	t.Idx, v.cur = pg, pg
	log.Printf("pager: peek %q block %d page %d", def.Title, l.Block, pg)
	a.Render(RefreshFull)
}

// peekFrom names where a peek goes back to: the brief that quoted the
// passage, or Today, where a card about a note opened it (AGENT-04).
func (p *Pager) peekFrom() string {
	if t := p.top(); t.Kind == LvlArticle && t.Art.def.Web != "" {
		n := len(p.levels)
		switch {
		case n >= 2 && p.levels[n-2].Kind == LvlArticle && p.levels[n-2].Art.def.Web != "":
			return "the last page"
		case n >= 2 && p.levels[n-2].Kind == LvlArticle:
			return "the text"
		}
		return "where you were"
	}
	if n := len(p.levels); n >= 2 && p.levels[n-2].Kind == LvlArticle {
		return "the brief"
	}
	return "Today"
}

// goBack returns to where the text was left.
func (p *Pager) goBack(a *App) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	if t.Peek {
		p.ascend(a) // back to the brief, on the page it was left at
		return
	}
	r, pg := p.retFor(a, t.Art)
	if r == nil {
		return
	}
	p.setReturn(a, nil)
	t.Idx = pg
	p.turned(a, t)
	a.Render(RefreshFull)
}

func (p *Pager) jump(a *App, block int) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	t.Idx = t.Art.pageForBlock(block)
	p.turned(a, t)
	a.Render(RefreshFull)
}

// immersive: a document is open with its top chrome hidden.
func (p *Pager) immersive() bool {
	return p.top().Kind == LvlArticle && !p.chrome && p.reflect == nil && p.instant == nil
}

// TopTap handles a tap along the top edge before the status bar gets it. In
// a document the top is hidden: the first tap brings the status bar and
// running head up; with them up, the status bar opens the control center as
// everywhere else, and the running head opens the document menu.
func (p *Pager) TopTap(a *App, t Touch) bool {
	if p.top().Kind != LvlArticle || t.Y >= readerHeadH || p.reflect != nil || p.instant != nil {
		return false
	}
	if !p.chrome {
		// Only the top strip changes. One grey pass: the running head is
		// set in grey, which the fast black-and-white waveform breaks up into
		// fragments, and a second pass over pixels whose values have not
		// changed since the first does nothing to repair them.
		p.chrome = true
		art := p.top().Art
		art.chrome = true
		art.drawHead(a)
		a.D.Refresh(image.Rect(0, 0, a.W, readerHeadH), RefreshGC16Part)
		return true
	}
	if t.Y >= StatusBarH+statusTapSlop {
		p.docMenu(a)
		return true
	}
	return false // the status bar itself
}

// turned records the new position after any page change in a document.
func (p *Pager) turned(a *App, t *Level) {
	p.chrome = false // turning the page puts the chrome away
	if t.Peek {
		t.Art.cur = t.Idx // looking, not reading: nothing is recorded
		return
	}
	n := len(t.Art.pages)
	p.last[ident(t)] = t.Idx
	t.Art.cur = t.Idx
	if p.sess != nil {
		p.sess.tick(t.Idx)
	}
	// Away at the back looking at a note: the place in the text is where the
	// reading is, not here. Arriving back on that page by any route ends the
	// excursion.
	if r, pg := p.retFor(a, t.Art); r != nil {
		if t.Idx != pg {
			return
		}
		p.setReturn(a, nil)
	}
	done := t.Idx == n-1 && n > 1
	a.Store.SetProgress(t.Art.def.ID, t.Art.blockAt(t.Idx), t.Art.pct(t.Idx), done)
	if done && !t.Art.def.Instant {
		a.Store.Event("finish", t.Art.def.ID, map[string]any{"pages": n})
	}
}

// docMenu is the sheet behind a tap on the running head.
func (p *Pager) docMenu(a *App) {
	t := p.top()
	if t.Kind != LvlArticle {
		return
	}
	def := t.Art.def
	items := []sheetItem{
		{Label: "Back to the queue", Sub: "or hold a page button", OnTap: func() {
			a.modal = nil
			p.ascend(a)
		}},
		{Label: "Reading layout", Sub: "font · size · spacing · margins", OnTap: func() { a.ShowModal(NewLayoutPanel(a)) }},
	}
	if t.Peek {
		items[0] = sheetItem{Label: "Back to " + p.peekFrom(), Sub: "you are looking, not reading: nothing here moves your place", OnTap: func() {
			a.modal = nil
			p.ascend(a)
		}}
	} else if r, pg := p.retFor(a, t.Art); r != nil {
		items = append([]sheetItem{{Label: fmt.Sprintf("Back to p. %d", pg+1), Sub: "where you left the text for the notes", OnTap: func() {
			a.modal = nil
			p.goBack(a)
		}}}, items...)
	}
	if len(def.TOC) > 0 {
		items = append(items, sheetItem{Label: "Contents", Sub: fmt.Sprintf("%d sections", len(def.TOC)), OnTap: func() {
			var toc []sheetItem
			for _, e := range def.TOC {
				e := e
				pg := t.Art.pageForBlock(e.Block)
				toc = append(toc, sheetItem{Label: e.Title, Sub: fmt.Sprintf("p. %d", pg+1), OnTap: func() {
					a.modal = nil
					p.jump(a, e.Block)
				}})
			}
			a.ShowModal(NewListSheet(a, "Contents", toc))
		}})
	}
	if len(def.Pages) > 0 {
		items = append(items, sheetItem{Label: "Read on paper", Sub: "beside your copy, on its side · opens this way from now on", OnTap: func() {
			a.modal = nil
			p.endSession(a)
			if len(p.levels) > 1 {
				p.levels = p.levels[:len(p.levels)-1]
			}
			setPaperMode(a.Store, def.ID, true)
			p.openPaper(a, def)
		}})
	}
	if def.Web != "" {
		web := append([]sheetItem{{Label: "Save to queue", Sub: shortURL(def.Web), OnTap: func() { p.saveWeb(a, def.Web) }}}, p.webMenu(a, def)...)
		items = append(web, items...)
	}
	if it, ok := p.sourceItem(a, def); ok {
		items = append(items, it)
	}
	if n := len(threadsFor(def.ID)); n > 0 {
		items = append(items, sheetItem{Label: "Notes from agents", Sub: plural(n, "note"), OnTap: func() { p.notesMenu(a, t.Art) }})
	}
	if def.Instant {
		// an instant's life is the owner's to set, not "kept" by being read: the
		// same choice as at its end, and a way out that sends it away
		items = append(items,
			sheetItem{Label: "Need this again?", Sub: "1 hour · 1 day · 1 week · forever", OnTap: func() {
				a.modal = nil
				p.chrome = false
				p.instant = newInstantPrompt(a, def)
				a.Render(RefreshFull)
			}},
			sheetItem{Label: "Archive", Sub: "let it go now", OnTap: func() {
				a.modal = nil
				setInstantLife(a, def.ID, "archive")
				p.leaveDoc(a)
			}})
		a.ShowModal(NewListSheet(a, def.Title, items))
		return
	}
	if lbl := expiryLabel(def.ExpiresAt); lbl != "" {
		items = append(items, sheetItem{Label: "Keep this", Sub: lbl + " unless kept  ·  sent by " + authorName(def.AddedBy), OnTap: func() {
			a.Store.Event("keep", def.ID, nil)
			for i := range articles {
				if articles[i].ID == def.ID {
					articles[i].ExpiresAt = ""
				}
			}
			t.Art.def.ExpiresAt = ""
			a.modal = nil
			a.Render(RefreshAuto)
			Toast(a, "Kept — it won't expire")
		}})
	}
	if def.Web != "" { // a page looked at is not in the library: nothing to finish or archive
		a.ShowModal(NewListSheet(a, def.Title, items))
		return
	}
	if pr := a.Store.Progress[def.ID]; pr == nil || !pr.Finished {
		items = append(items, sheetItem{Label: "Mark as finished", OnTap: func() {
			a.Store.SetProgress(def.ID, t.Art.blockAt(t.Idx), t.Art.pct(t.Idx), true)
			a.Store.Event("finish", def.ID, map[string]any{"manual": true})
			a.modal = nil
			p.leaveDoc(a)
		}})
	}
	items = append(items, sheetItem{Label: "Archive", Sub: "remove from the queue", OnTap: func() {
		a.Store.Archive(def.ID)
		a.modal = nil
		p.leaveDoc(a)
		a.StartSync(false)
	}})
	a.ShowModal(NewListSheet(a, def.Title, items))
}

// dropArchived takes archived documents out of the in-memory library.
func (p *Pager) dropArchived(a *App) {
	var kept []ArticleDef
	for _, d := range articles {
		if pr := a.Store.Progress[d.ID]; pr != nil && pr.Archived {
			continue
		}
		kept = append(kept, d)
	}
	articles = kept
	topicN = nil
	rebuildIndex(a.Store)
}

// leaveDoc goes back up to the index after a document was finished/archived,
// with the index rebuilt for its new state.
func (p *Pager) leaveDoc(a *App) {
	p.dropReflect(a)
	p.instant = nil
	p.endSession(a)
	if len(p.levels) > 1 {
		p.levels = p.levels[:len(p.levels)-1]
	}
	p.skipPassing()
	kept := articles[:0]
	for _, d := range articles {
		if pr := a.Store.Progress[d.ID]; pr != nil && pr.Archived {
			continue
		}
		kept = append(kept, d)
	}
	articles = kept
	rebuildIndex(a.Store)
	if t := p.top(); t.Kind == LvlIndex {
		t.Idx = clamp(t.Idx, 0, len(indexPages)-1)
	}
	a.Render(RefreshFull)
}

// atIndex: the library is on screen (so a sync that changed it should repaint).
func (a *App) atIndex() bool {
	p, ok := a.top().(*Pager)
	if !ok {
		return false
	}
	k := p.top().Kind
	return k == LvlIndex || k == LvlCategories
}

func NewPager() *Pager {
	p := &Pager{
		levels: []Level{{Kind: LvlCategories}},
		dash:   NewDashboard(),
		arts:   map[string]*Article{},
		last:   map[string]int{},
		down:   map[int]time.Time{},
	}
	p.dash.pager = p
	return p
}

func (p *Pager) top() *Level { return &p.levels[len(p.levels)-1] }

// count returns how many siblings the level has.
func (p *Pager) count(l *Level) int {
	switch l.Kind {
	case LvlCategories:
		return 2
	case LvlGroups:
		n := len(buildGroups(p.store, l.Mode))
		per := max(p.groupsPer, 1)
		return max((n+per-1)/per, 1)
	case LvlPrune:
		per := max(p.prunePer, 1)
		return max((len(pruneList(p.store))+per-1)/per, 1)
	case LvlIndex:
		return len(indexPages)
	case LvlInstants:
		per := max(instantsPerPageCached, 1)
		return max((len(instantDefs)+per-1)/per, 1)
	case LvlArticle:
		return len(l.Art.pages)
	}
	if l.Kind == LvlStats {
		return statsPages
	}
	return 1
}

// ident names a level for position persistence.
func ident(l *Level) string {
	switch l.Kind {
	case LvlGroups:
		return "groups:" + l.Mode
	case LvlPrune:
		return "prune"
	case LvlIndex:
		return "index"
	case LvlArticle:
		if l.Peek {
			return "peek:" + l.Art.def.ID // never the document's own remembered page
		}
		return "article:" + l.Art.def.ID
	case LvlStats:
		return "stats"
	case LvlInstants:
		return "instants"
	}
	return "categories"
}

// ------------------------------------------------------------- rendering

// contentRect is the region between status bar and chrome strip.
func contentRect(a *App) image.Rectangle {
	return image.Rect(0, StatusBarH, a.W, a.H-ChromeH)
}

func (p *Pager) Render(a *App) {
	if !p.attached {
		p.attach(a)
	}
	t := p.top()
	switch t.Kind {
	case LvlCategories:
		switch t.Idx {
		case 0:
			p.dash.Render(a)
		case 1:
			DrawStatusBar(a)
			p.hits = nil
			p.coverHits = RenderQueueCover(a, p, contentRect(a))
		}
	case LvlGroups:
		DrawStatusBar(a)
		p.groupsPer = groupsPerPage(a)
		p.coverHits = RenderGroups(a, p, t.Mode, t.Idx, contentRect(a))
	case LvlPrune:
		DrawStatusBar(a)
		p.prunePer = prunePerPage(a)
		p.coverHits = RenderPrune(a, p, t.Idx, contentRect(a))
	case LvlIndex:
		DrawStatusBar(a)
		p.hits = RenderIndexPage(a, t.Idx, contentRect(a).Inset(8))
	case LvlStats:
		DrawStatusBar(a)
		p.coverHits = RenderStats(a, p, t.Idx, contentRect(a))
	case LvlInstants:
		DrawStatusBar(a)
		p.coverHits = RenderInstants(a, p, t.Idx, contentRect(a))
	case LvlArticle:
		if p.reflect != nil {
			DrawStatusBar(a)
			p.reflect.Render(a)
			return
		}
		if p.instant != nil {
			DrawStatusBar(a)
			p.instant.Render(a)
			return
		}
		t.Art.cur = t.Idx
		t.Art.chrome = p.chrome
		t.Art.Render(a)
		t.Art.drawFoot(a)
		return // a document draws its own, much quieter, footer
	}
	p.drawChrome(a)
}

// drawChrome is the footer of every screen but a document: where you are,
// and which page of how many.
func (p *Pager) drawChrome(a *App) {
	c := a.D.Canvas()
	var crumb []string
	for i := range p.levels {
		l := &p.levels[i]
		switch l.Kind {
		case LvlCategories:
			if l.Idx == 0 {
				crumb = append(crumb, "Today")
			} else {
				crumb = append(crumb, "Reading")
			}
		case LvlGroups:
			crumb = append(crumb, modeTitle(l.Mode))
		case LvlPrune:
			crumb = append(crumb, "Review to drop")
		case LvlStats:
			crumb = append(crumb, "Your reading")
		case LvlInstants:
			crumb = append(crumb, "Instants")
		case LvlIndex:
			if libFilter.Group != "" {
				crumb = append(crumb, libFilter.Key)
			} else {
				crumb = append(crumb, "Everything")
			}
		}
	}
	y := a.H - 44
	HLine(c, qM, a.W-qM, y-14, 1, 200)
	t := p.top()
	right := ""
	if n := p.count(t); n > 1 {
		right = fmt.Sprintf("%d / %d", t.Idx+1, n)
		if t.Kind == LvlCategories { // Today's pages count as pages of the surface
			at := p.dash.pages
			if t.Idx == 0 {
				at = p.dash.page
			}
			right = fmt.Sprintf("%d / %d", at+1, p.dash.pages+n-1)
		}
	}
	DrawStringTop(c, Small, fitText(Small, strings.Join(crumb, "  ›  "), a.W-2*qM-Measure(Small, right)-30), qM, y, 100)
	DrawStringTop(c, Small, right, a.W-qM-Measure(Small, right), y, 100)
}

// ------------------------------------------------------------ navigation

func (p *Pager) push(a *App, l Level) {
	p.pushQuiet(l)
	a.Render(RefreshFull)
}

// pushQuiet descends a level without painting it — for passing through a
// level on the way somewhere else (the cover's "continue reading" goes
// through the queue so that going back up lands there, but must not flash it).
func (p *Pager) pushQuiet(l Level) {
	if v, ok := p.last[ident(&l)]; ok {
		l.Idx = clamp(v, 0, p.count(&l)-1)
	}
	p.ghost = 0 // descending repaints with a full flash
	p.levels = append(p.levels, l)
	log.Printf("pager: descend -> %s [%d]", ident(&l), l.Idx)
}

func (p *Pager) ascend(a *App) {
	if len(p.levels) <= 1 {
		log.Printf("pager: ascend at surface (no-op)")
		return
	}
	t := p.top()
	p.last[ident(t)] = t.Idx
	p.chrome = false
	finished := t.Kind == LvlArticle && p.reflect != nil // up from the page after the last page
	p.dropReflect(a)
	p.instant = nil // up from an instant's end leaves its life as it was
	if t.Kind == LvlArticle {
		p.endSession(a)
		rebuildIndex(a.Store) // its status line (and maybe its filter bucket) changed
	}
	p.levels = p.levels[:len(p.levels)-1]
	if finished {
		p.skipPassing()
	}
	if nt := p.top(); nt.Kind == LvlIndex {
		nt.Idx = clamp(nt.Idx, 0, len(indexPages)-1)
	}
	if nt := p.top(); t.Kind == LvlArticle && nt.Kind == LvlArticle && !nt.Peek {
		nt.Art.cur = nt.Idx
		p.startSession(nt.Art, nt.Idx) // back from a document the brief opened: reading the brief again
	}
	log.Printf("pager: ascend -> %s [%d]", ident(p.top()), p.top().Idx)
	a.Render(RefreshFull)
}

// skipPassing: after a document is finished, a list it was only opened
// through (the desk's or Today's way in passes by Everything) is skipped, so
// you land back on the reading list rather than on Everything.
func (p *Pager) skipPassing() {
	if t := p.top(); len(p.levels) > 1 && t.Kind == LvlIndex && t.Passing {
		p.levels = p.levels[:len(p.levels)-1]
		p.levels[0].Idx = 1 // the Reading desk
	}
}

// dropReflect puts the page after the last page away, keeping what was left on it.
func (p *Pager) dropReflect(a *App) {
	if p.reflect != nil {
		p.reflect.save(a)
		p.reflect = nil
	}
}

func (p *Pager) lateral(a *App, dir int) {
	t := p.top()
	if p.instant != nil {
		// "Need this again?": on without choosing leaves the instant as it is;
		// back is the text
		if dir > 0 {
			p.ascend(a)
		} else {
			p.instant = nil
			a.Render(RefreshFull)
		}
		return
	}
	if p.reflect != nil {
		// on from the page after the last page is the queue; back is the text
		if dir > 0 {
			p.ascend(a)
		} else {
			p.dropReflect(a)
			a.Render(RefreshFull)
		}
		return
	}
	// Today is as many pages as the day's cards need: walk them first
	if t.Kind == LvlCategories && t.Idx == 0 {
		if pg := p.dash.page + dir; pg >= 0 && pg < p.dash.pages {
			p.dash.page = pg
			a.Render(RefreshFull)
			return
		}
	}
	n := p.count(t)
	next := t.Idx + dir
	if t.Kind == LvlCategories {
		next = (next + n) % n // the surface loops
		// arriving at Today: its first page going on, its last coming back
		if next == 0 {
			p.dash.page = 0
			if dir < 0 {
				p.dash.page = p.dash.pages - 1
			}
		}
	} else {
		next = clamp(next, 0, n-1) // inner levels clamp at their edges
	}
	if next == t.Idx {
		// "back" on the first page of a list leaves the list
		if dir < 0 && (t.Kind == LvlGroups || t.Kind == LvlPrune || t.Kind == LvlIndex || t.Kind == LvlStats || t.Kind == LvlInstants) {
			p.ascend(a)
		}
		// on from the last page of a document: the page after the last page
		// (reflect.go). Not while away at the back looking at a note — the
		// end of the notes is not the end of the reading.
		if dir > 0 && t.Kind == LvlArticle && !t.Peek {
			if r, _ := p.retFor(a, t.Art); r == nil && t.Art.def.Instant {
				// an instant has no reflection and is never "finished": it asks
				// whether it is needed again (instants.go)
				p.chrome = false
				p.instant = newInstantPrompt(a, t.Art.def)
				a.Render(RefreshFull)
			} else if r == nil {
				if pr := a.Store.Progress[t.Art.def.ID]; pr == nil || !pr.Finished { // a one-page document
					a.Store.SetProgress(t.Art.def.ID, t.Art.blockAt(t.Idx), t.Art.pct(t.Idx), true)
					a.Store.Event("finish", t.Art.def.ID, map[string]any{"pages": n})
				}
				p.chrome = false
				p.reflect = newReflectPage(a, t.Art)
				a.Render(RefreshFull)
			}
		}
		return
	}
	from, hadChrome := t.Idx, p.chrome
	t.Idx = next
	p.last[ident(t)] = next
	mode := RefreshFull
	if t.Kind == LvlArticle {
		p.turned(a, t)
		mode = p.turnRefresh(a, t.Art, from, next, hadChrome)
	}
	a.Render(mode)
}

// ghostBudget: how much quiet page-turning the screen takes before it needs
// a cleaning flash.
const ghostBudget = 8

// turnRefresh picks how to repaint a page turn. A full flash is the only
// thing that leaves the screen truly clean, and the most tiring thing to
// read through, so it is spent only where it buys something:
//
//	flash  (GC16, whole screen)  an image on either page, the chrome was up,
//	                             or the ghost budget has run out
//	clean  (GC16, changed pixels) highlights or pen marks on either page:
//	                             greys and colour are driven properly, no flash
//	quiet  (driver's choice)     plain text to plain text
//
// Quiet and clean turns leave a little behind; each adds to a running score
// (clean costs more — there was more on the page) and the flash comes when
// the score reaches the budget.
func (p *Pager) turnRefresh(a *App, art *Article, from, to int, hadChrome bool) RefreshMode {
	w := max(art.pageWeight(a, from), art.pageWeight(a, to))
	why := ""
	switch {
	case w == 2:
		why = "image"
	case hadChrome:
		why = "chrome"
	case p.ghost >= ghostBudget:
		why = "budget"
	}
	if why != "" {
		log.Printf("turn: flash (%s), ghost was %d", why, p.ghost)
		p.ghost = 0
		if w == 2 && art.pageWeight(a, to) == 2 {
			return RefreshColorFull // a picture is arriving: the colour waveform
		}
		return RefreshFull
	}
	if w == 1 {
		p.ghost += 3
		return RefreshGC16Part
	}
	p.ghost++
	return RefreshAuto
}

// Key implements the button grammar: short press = lateral, long press =
// ascend. Long-press is a timing check on release — the buttons are
// exclusively grabbed and deliver both edges (FIELD-NOTES §2).
func (p *Pager) Key(a *App, e KeyEvent) {
	prev := e.Code == 193 || e.Code == 104
	next := e.Code == 194 || e.Code == 109
	if BtnSwap != buttonsFlipped(a.D.Turn()) {
		prev, next = next, prev
	}
	if !prev && !next {
		return
	}
	if e.Press {
		p.down[e.Code] = wallNow()
		return
	}
	at, ok := p.down[e.Code]
	if !ok {
		return // the hold already acted (Tick), or the press was never seen
	}
	held := time.Since(at)
	delete(p.down, e.Code)
	if held >= longPress {
		p.ascend(a)
		return
	}
	if prev {
		p.lateral(a, -1)
	} else {
		p.lateral(a, +1)
	}
}

// Tick: time passing with nothing touched (a finger held on a word, a page
// button held down).
func (p *Pager) Tick(a *App) {
	// A page button held long enough goes up a level then and there — not
	// when it is let go, which made the hold feel like nothing had happened.
	for code, at := range p.down {
		if time.Since(at) >= longPress {
			delete(p.down, code) // its release now does nothing
			p.ascend(a)
			return
		}
	}
	if t := p.top(); t.Kind == LvlArticle {
		t.Art.Tick(a)
	}
}

// CancelKeys forgets the page buttons now held: a chord (instants.go) is not
// a page turn or a hold, so the press that came first must do nothing when
// it is let go.
func (p *Pager) CancelKeys() { p.down = map[int]time.Time{} }

// TouchCancel: the finger that was down was the hand holding the pen.
func (p *Pager) TouchCancel(a *App) {
	p.swiping = false
	if t := p.top(); t != nil && t.Art != nil {
		t.Art.TouchCancel(a)
	}
}

func (p *Pager) Touch(a *App, t Touch) {
	top := p.top()

	// A finger swipe sideways turns the page, like the page buttons: left to
	// go on, right to go back. Fingers only — the pen writes, and a
	// side-button stroke is a highlight or a margin push.
	if !t.Pen && !t.Button && !t.Eraser {
		switch t.Kind {
		case TouchDown:
			p.swipeAt, p.swiping = image.Pt(t.X, t.Y), true
		case TouchUp:
			if top.Kind == LvlArticle && (top.Art.btnMode != btnNone || top.Art.rxv.holds()) {
				p.swiping = false // a held finger dragging out a highlight, or a slider
			}
			if p.swiping {
				p.swiping = false
				dx, dy := t.X-p.swipeAt.X, t.Y-p.swipeAt.Y
				if abs(dx) >= 110 && abs(dx) > 2*abs(dy) {
					if dx < 0 {
						p.lateral(a, +1)
					} else {
						p.lateral(a, -1)
					}
					return // not a tap
				}
			}
		}
	} else {
		p.swiping = false
	}
	if p.reflect != nil {
		p.reflect.Touch(a, t)
		return
	}
	if p.instant != nil {
		p.instant.Touch(a, t)
		return
	}

	// the back button in a list's header
	if k := top.Kind; (k == LvlGroups || k == LvlPrune || k == LvlIndex || k == LvlStats || k == LvlInstants) &&
		t.Kind == TouchUp && image.Pt(t.X, t.Y).In(queueBack) {
		p.ascend(a)
		return
	}
	switch top.Kind {
	case LvlCategories:
		switch top.Idx {
		case 0:
			p.dash.Touch(a, t)
		case 1:
			if t.Kind == TouchUp {
				for _, h := range p.coverHits {
					if image.Pt(t.X, t.Y).In(h.R) {
						h.Act()
						return
					}
				}
			}
		}
	case LvlGroups, LvlPrune, LvlStats, LvlInstants:
		if t.Kind == TouchUp {
			for _, h := range p.coverHits {
				if image.Pt(t.X, t.Y).In(h.R) {
					h.Act()
					return
				}
			}
		}
	case LvlIndex:
		if t.Kind != TouchUp {
			return
		}
		for _, ch := range indexChips {
			if image.Pt(t.X, t.Y).In(ch.R) {
				ch.Set()
				rebuildIndex(a.Store)
				top.Idx = 0
				p.last["index"] = 0
				a.Render(RefreshAuto)
				return
			}
		}
		for _, h := range p.hits {
			if image.Pt(t.X, t.Y).In(h.R) {
				p.open(a, articles[h.Art])
				return
			}
		}
	case LvlArticle:
		top.Art.Touch(a, t)
		top.Idx = top.Art.cur // keep level index honest if anything moves it
	}
}
