package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Reading on paper (READ-16): the model. A book that carries its print
// edition's page breaks (printPage, from the server) can be read beside the
// owner's paper copy. The device keeps a running guess of where they are —
// the last place they confirmed, moved on at their reading pace — and they
// correct it with a page button when it drifts. Each correction teaches it
// their pace.
//
// Device-local (paper.json in the store): the mode each book opens in, the
// shift between the owner's printing and the ebook's page numbers, the pace,
// and the running clock. The place itself also goes to Store.Progress, so it
// syncs and the screen reader opens there.

const (
	paperDefaultWPM = 220.0
	paperMinWPM     = 60.0
	paperMaxWPM     = 800.0
	// paperIdleStop: the clock stops itself after this long without a touch
	// (the book was put down without saying so).
	paperIdleStop = 90 * time.Minute
)

type paperBook struct {
	Mode    string  `json:"mode,omitempty"` // "paper" | "screen" | "" (= screen)
	Shift   int     `json:"shift"`          // the owner's page number minus the ebook's
	Checked bool    `json:"checked"`        // the page numbers were checked against their copy
	WPM     float64 `json:"wpm,omitempty"`  // learned pace, words a minute
	// The place: global word FixWord at FixAt, moving on at WPM while Running.
	FixWord int       `json:"fix_word"`
	FixAt   time.Time `json:"fix_at"`
	Running bool      `json:"running"`
	Sure    bool      `json:"sure"` // FixWord was said by the owner, not guessed
	// The sitting under way: where it started and how long the clock has run.
	SessAt     time.Time `json:"sess_at,omitempty"`
	SessWord   int       `json:"sess_word"`
	SessActive float64   `json:"sess_active"` // minutes, up to FixAt
	SessFixes  int       `json:"sess_fixes"`
	LastTouch  time.Time `json:"last_touch,omitempty"`
	// TS is when Mode, Shift, Checked or WPM last changed, here or on
	// another client: the newest of the two wins on a sync.
	TS string `json:"ts,omitempty"`
}

// paperSync is what the server keeps of a book read on paper (the sync
// listing's per-document "paper"): the part of paperBook every client shares.
type paperSync struct {
	Mode    string  `json:"mode"`
	Shift   int     `json:"shift"`
	Checked bool    `json:"checked"`
	WPM     float64 `json:"wpm"`
	TS      string  `json:"ts"`
}

type paperStore struct {
	path  string
	Books map[string]*paperBook `json:"books"`
}

var paperState *paperStore

func paperStoreFor(s *Store) *paperStore {
	if paperState != nil && paperState.path == filepath.Join(s.dir, "paper.json") {
		return paperState
	}
	ps := &paperStore{path: filepath.Join(s.dir, "paper.json"), Books: map[string]*paperBook{}}
	if data, err := os.ReadFile(ps.path); err == nil {
		json.Unmarshal(data, ps)
		if ps.Books == nil {
			ps.Books = map[string]*paperBook{}
		}
	}
	paperState = ps
	return ps
}

func (ps *paperStore) book(id string) *paperBook {
	b := ps.Books[id]
	if b == nil {
		b = &paperBook{}
		ps.Books[id] = b
	}
	return b
}

func (ps *paperStore) save() {
	data, _ := json.MarshalIndent(ps, "", " ")
	writeFileAtomic(ps.path, data)
}

// paperMode: this book opens on paper.
func paperMode(s *Store, def *ArticleDef) bool {
	if len(def.Pages) == 0 {
		return false
	}
	b := paperStoreFor(s).Books[def.ID]
	return b != nil && b.Mode == "paper"
}

func setPaperMode(s *Store, id string, on bool) {
	ps := paperStoreFor(s)
	b := ps.book(id)
	mode := "screen"
	if on {
		mode = "paper"
	}
	if b.Mode != mode {
		b.Mode = mode
		ps.publish(s, id)
	}
	ps.save()
}

// publish sends the shared part of a book's paper state (mode, page shift,
// pace) as one "paper" event, so the other clients open it the same way.
// The caller saves.
func (ps *paperStore) publish(s *Store, id string) {
	b := ps.book(id)
	mode := b.Mode
	if mode != "paper" {
		mode = "screen"
	}
	b.TS = time.Now().UTC().Format(time.RFC3339)
	data := map[string]any{"mode": mode, "shift": b.Shift, "checked": b.Checked}
	if b.WPM > 0 {
		data["wpm"] = math.Round(b.WPM*10) / 10
	}
	s.Event("paper", id, data)
}

// adoptServerPaper takes another client's newer paper state for each book
// in the listing. Reports whether anything changed.
func adoptServerPaper(s *Store, metas []libMeta) bool {
	ps := paperStoreFor(s)
	changed := false
	for _, m := range metas {
		p := m.Paper
		if p == nil || p.TS == "" {
			continue
		}
		theirs, err := time.Parse(time.RFC3339, p.TS)
		if err != nil {
			continue
		}
		b := ps.Books[m.ID]
		if b != nil && b.TS != "" {
			if mine, err := time.Parse(time.RFC3339, b.TS); err == nil && !theirs.After(mine) {
				continue
			}
		}
		b = ps.book(m.ID)
		b.Mode, b.Shift, b.Checked, b.TS = p.Mode, p.Shift, p.Checked, p.TS
		if p.WPM >= paperMinWPM && p.WPM <= paperMaxWPM {
			b.WPM = p.WPM
		}
		changed = true
	}
	if changed {
		ps.save()
	}
	return changed
}

func (b *paperBook) wpm() float64 {
	if b.WPM <= 0 {
		return paperDefaultWPM
	}
	return b.WPM
}

// Guess is the global word the owner has probably reached by now.
func (b *paperBook) Guess(now time.Time) int {
	if !b.Running || b.FixAt.IsZero() || now.Before(b.FixAt) {
		return b.FixWord
	}
	return b.FixWord + int(now.Sub(b.FixAt).Minutes()*b.wpm())
}

// active is how long the clock has run this sitting, in minutes.
func (b *paperBook) active(now time.Time) float64 {
	m := b.SessActive
	if b.Running && now.After(b.FixAt) {
		m += now.Sub(b.FixAt).Minutes()
	}
	return m
}

// Start begins (or resumes) the clock from the current place.
func (b *paperBook) Start(now time.Time) {
	if b.Running {
		return
	}
	if b.SessAt.IsZero() {
		b.SessAt, b.SessWord, b.SessActive, b.SessFixes = now, b.FixWord, 0, 0
	}
	b.FixAt, b.Running = now, true
}

// Stop freezes the clock where the guess has reached.
func (b *paperBook) Stop(now time.Time, limit int) {
	if !b.Running {
		return
	}
	b.SessActive = b.active(now)
	b.FixWord = min(b.Guess(now), limit)
	b.FixAt, b.Running, b.Sure = now, false, false
}

// Fix: the owner says they are at word w. Their pace is learned from the
// whole sitting so far (a correction says as much about the minutes before
// it as about now).
func (b *paperBook) Fix(now time.Time, w int) {
	mins := b.active(now)
	b.SessActive = mins
	if b.Running && !b.SessAt.IsZero() && mins >= 3 && w > b.SessWord {
		obs := float64(w-b.SessWord) / mins
		if obs >= paperMinWPM && obs <= paperMaxWPM {
			if b.WPM <= 0 {
				b.WPM = obs
			} else {
				b.WPM = 0.6*b.WPM + 0.4*obs
			}
		}
	}
	b.FixWord, b.FixAt, b.Sure = w, now, true
	b.SessFixes++
}

// ---- the book's pages ----------------------------------------------------------

// paperBookIndex is a book's words and print pages, indexed.
type paperBookIndex struct {
	def   *ArticleDef
	start []int // global word at which each paragraph starts
	total int
	pages []int // global word at which each print page starts
}

func newPaperIndex(def *ArticleDef) *paperBookIndex {
	x := &paperBookIndex{def: def, start: make([]int, len(def.Paras)+1)}
	w := 0
	for i, p := range def.Paras {
		x.start[i] = w
		if def.kindOf(i) != "img" {
			w += len(strings.Fields(p))
		}
	}
	x.start[len(def.Paras)] = w
	x.total = w
	for _, pg := range def.Pages {
		x.pages = append(x.pages, x.global(pg.Block, pg.Word))
	}
	return x
}

func (x *paperBookIndex) global(block, word int) int {
	block = clamp(block, 0, len(x.def.Paras)-1)
	return min(x.start[block]+max(word, 0), x.start[block+1])
}

// local is the paragraph holding global word w and the word within it.
func (x *paperBookIndex) local(w int) (block, word int) {
	w = clamp(w, 0, max(x.total-1, 0))
	lo, hi := 0, len(x.def.Paras)-1
	for lo < hi { // last paragraph starting at or before w
		mid := (lo + hi + 1) / 2
		if x.start[mid] <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	for lo < len(x.def.Paras)-1 && x.start[lo+1] == x.start[lo] && x.start[lo] == w && x.def.kindOf(lo) == "img" {
		lo++ // a figure holds no words: the place is the text after it
	}
	return lo, w - x.start[lo]
}

// pageAt is the index of the print page holding global word w.
func (x *paperBookIndex) pageAt(w int) int {
	i := 0
	for j, s := range x.pages {
		if s <= w {
			i = j
		} else {
			break
		}
	}
	return i
}

// pageEnd is the first word after page i.
func (x *paperBookIndex) pageEnd(i int) int {
	if i+1 < len(x.pages) {
		return x.pages[i+1]
	}
	return x.total
}

// words is n words from global word w.
func (x *paperBookIndex) words(w, n int) string {
	b, off := x.local(w)
	var out []string
	for b < len(x.def.Paras) && len(out) < n {
		f := strings.Fields(x.def.Paras[b])
		for off < len(f) && len(out) < n {
			out = append(out, f[off])
			off++
		}
		if x.def.kindOf(b) == "h" && len(f) > 0 && len(out) < n {
			out = append(out, "—") // a heading runs on into its text: mark the join
		}
		b, off = b+1, 0
	}
	return strings.Join(out, " ")
}

// sentence is the first sentence from global word w (at most max words).
func (x *paperBookIndex) sentence(w, maxWords int) string {
	s := x.words(w, maxWords)
	f := strings.Fields(s)
	for i, word := range f {
		if i >= 6 && strings.ContainsAny(word[len(word)-1:], ".?!") {
			return strings.Join(f[:i+1], " ")
		}
	}
	if len(f) == maxWords {
		return s + " …"
	}
	return s
}

// ---- page numbers: the owner's copy against the ebook ----------------------

func isRoman(s string) bool {
	return s != "" && strings.Trim(strings.ToLower(s), "ivxlcdm") == ""
}

// paperLabel is page i as the owner's copy numbers it.
func (x *paperBookIndex) paperLabel(i int, shift int) string {
	l := x.def.Pages[clamp(i, 0, len(x.def.Pages)-1)].Label
	if n, err := strconv.Atoi(l); err == nil {
		return strconv.Itoa(n + shift)
	}
	return l
}

// pageForPaper finds the page the owner's copy calls label (-1: none).
func (x *paperBookIndex) pageForPaper(label string, shift int) int {
	label = strings.ToLower(strings.TrimSpace(label))
	if n, err := strconv.Atoi(label); err == nil {
		label = strconv.Itoa(n - shift)
	}
	for i, p := range x.def.Pages {
		if p.Label == label {
			return i
		}
	}
	return -1
}

// lastLabel is the book's last numbered page, as the owner's copy has it.
func (x *paperBookIndex) lastLabel(shift int) string {
	for i := len(x.def.Pages) - 1; i >= 0; i-- {
		if _, err := strconv.Atoi(x.def.Pages[i].Label); err == nil {
			return x.paperLabel(i, shift)
		}
	}
	return ""
}

// checkPage is a good page to check the numbering against: the first
// numbered page that opens a chapter, past the front matter.
func (x *paperBookIndex) checkPage() int {
	heads := map[int]bool{}
	for _, t := range x.def.TOC {
		heads[t.Block] = true
	}
	first := -1
	for i, p := range x.def.Pages {
		if _, err := strconv.Atoi(p.Label); err != nil {
			continue
		}
		if first < 0 {
			first = i
		}
		if p.Word == 0 && (heads[p.Block] || x.def.kindOf(p.Block) == "h") {
			return i
		}
	}
	return max(first, 0)
}
