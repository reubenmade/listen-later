package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// One state for the book, shared by every variant: where you are, the
// sessions you've read in, what you've marked and written. The variants are
// different ways of looking at and feeding the same record, so you can switch
// between them mid-book and compare without losing anything.

type Session struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end,omitempty"`
	From    Pos       `json:"from"`
	To      Pos       `json:"to"`
	Paused  float64   `json:"paused,omitempty"` // minutes not reading
	Variant string    `json:"variant"`
	Sure    bool      `json:"sure"` // the end position was confirmed, not guessed
	Fixes   []Fix     `json:"fixes,omitempty"`
	Leaves  []Leaf    `json:"leaves,omitempty"` // Shift's clicker
	Knocks  []Knock   `json:"knocks,omitempty"`
}

// Fix is a moment the reader's position was known for certain: ink or a mark
// on a page, a confirmed page, a click.
type Fix struct {
	At  time.Time `json:"at"`
	Pos Pos       `json:"pos"`
	Why string    `json:"why"`
}

// Leaf is one leaf turned (Shift): the spread now open.
type Leaf struct {
	At    time.Time `json:"at"`
	Left  string    `json:"left"` // page label on the left of the new spread
	Notch bool      `json:"notch,omitempty"`
	Gap   bool      `json:"gap,omitempty"` // suspiciously long: maybe a missed click
}

// Knock is "something here" with no locating at the time.
type Knock struct {
	At    time.Time `json:"at"`
	Guess Pos       `json:"guess"`
	Kind  string    `json:"kind,omitempty"` // object | query | granted (Docket)
}

func (s Session) Minutes() float64 {
	end := s.End
	if end.IsZero() {
		end = now()
	}
	m := end.Sub(s.Start).Minutes() - s.Paused
	if m < 0 {
		return 0
	}
	return m
}

// Mark is a highlight / star / question on a passage: a whole block, or a
// word range inside it.
type Mark struct {
	ID      string    `json:"id"`
	B       int       `json:"b"`
	From    int       `json:"from,omitempty"`
	To      int       `json:"to,omitempty"` // 0 = the whole block
	Kind    string    `json:"kind"`         // highlight | star | question | disagree
	At      time.Time `json:"at"`
	Variant string    `json:"variant"`
	Text    string    `json:"text,omitempty"` // a typed / chosen reply
}

// InkNote is pen writing anchored to a block. Points are relative to the
// block's top-left at the time of writing, so the note travels with the text
// whatever the layout.
type InkNote struct {
	ID      string        `json:"id"`
	B       int           `json:"b"`
	Strokes [][]kit.InkPt `json:"strokes"`
	At      time.Time     `json:"at"`
	Variant string        `json:"variant"`
	Kind    string        `json:"kind,omitempty"`  // margin | pad | because | sentence
	Page    string        `json:"page,omitempty"`  // the print page it was written on
	Ref     string        `json:"ref,omitempty"`   // what it answers
	Tag     string        `json:"tag,omitempty"`   // Pad's stamp: ! ? ✓
	Sheet   int           `json:"sheet,omitempty"` // Pad: which sheet of the pad
	Placed  bool          `json:"placed,omitempty"`
}

type State struct {
	Pos      Pos       `json:"pos"`
	PosAt    time.Time `json:"pos_at"`
	PosSure  bool      `json:"pos_sure"`
	Sessions []Session `json:"sessions"`
	Open     *Session  `json:"open,omitempty"`
	Marks    []Mark    `json:"marks"`
	Notes    []InkNote `json:"notes"`
	// PageShift is paper page minus ebook page, if the owner's copy is a
	// different printing (learned when they correct a guess).
	PageShift  int    `json:"page_shift"`
	Calibrated bool   `json:"calibrated"`
	LastDoor   string `json:"last_door,omitempty"`
	// Per-variant scratch (game scores, answered questions, …).
	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

type Store struct {
	path string
	S    State
	seq  int
	// OnSave runs after every save (the reubenOS desk summary).
	OnSave func()
}

func OpenStore(dir string) *Store {
	os.MkdirAll(dir, 0o755)
	st := &Store{path: filepath.Join(dir, "state.json")}
	if raw, err := os.ReadFile(st.path); err == nil {
		if err := json.Unmarshal(raw, &st.S); err != nil {
			log.Printf("state: %v (starting fresh, old file kept)", err)
			os.Rename(st.path, st.path+".bad")
		}
	}
	if st.S.Extra == nil {
		st.S.Extra = map[string]json.RawMessage{}
	}
	return st
}

// Save writes atomically and fsyncs: FAT loses unsynced writes on a hard
// restart.
func (st *Store) Save() {
	raw, _ := json.MarshalIndent(st.S, "", " ")
	tmp := st.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		log.Printf("save: %v", err)
		return
	}
	f.Write(raw)
	f.Sync()
	f.Close()
	os.Rename(tmp, st.path)
	if st.OnSave != nil {
		st.OnSave()
	}
}

func (st *Store) ID(prefix string) string {
	st.seq++
	return fmt.Sprintf("%s-%d-%d", prefix, now().Unix(), st.seq)
}

func (st *Store) GetExtra(key string, v any) bool {
	raw, ok := st.S.Extra[key]
	if !ok {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

func (st *Store) PutExtra(key string, v any) {
	raw, _ := json.Marshal(v)
	st.S.Extra[key] = raw
}

// ---- position & pace ----------------------------------------------------------

const defaultWPM = 210.0 // dense non-fiction on paper

// WPM is the owner's reading pace, learned from sessions whose end was
// confirmed. Recent sessions count most.
func (st *Store) WPM(b *Book) float64 {
	words, mins, wt := 0.0, 0.0, 1.0
	for i := len(st.S.Sessions) - 1; i >= 0 && wt > 0.05; i-- {
		s := st.S.Sessions[i]
		if !s.Sure || s.Minutes() < 3 {
			continue
		}
		d := float64(b.WordAt(s.To) - b.WordAt(s.From))
		if d <= 0 {
			continue
		}
		words += d * wt
		mins += s.Minutes() * wt
		wt *= 0.7
	}
	if mins < 5 {
		return defaultWPM
	}
	w := words / mins
	return float64(clamp(int(w), 80, 600))
}

// Guess is where the reader probably is now: the open session's start plus
// minutes read at their pace. Without a session, the last known position.
func (st *Store) Guess(b *Book) Pos {
	return st.GuessAt(b, now())
}

// GuessAt walks from the session's last fix at the reader's pace.
func (st *Store) GuessAt(b *Book, t time.Time) Pos {
	s := st.S.Open
	if s == nil {
		return st.S.Pos
	}
	from, at := s.From, s.Start
	for _, f := range s.Fixes {
		if !f.At.After(t) {
			from, at = f.Pos, f.At
		}
	}
	if t.Before(at) {
		return from
	}
	w := b.WordAt(from) + int(t.Sub(at).Minutes()*st.WPM(b))
	return b.PosAtWord(w)
}

// Spread is how far the guess may be off, in pages, at t.
func (st *Store) Spread(t time.Time) int {
	s := st.S.Open
	if s == nil {
		return 1
	}
	at := s.Start
	for _, f := range s.Fixes {
		if !f.At.After(t) {
			at = f.At
		}
	}
	return 1 + int(t.Sub(at).Minutes()/12)
}

// AddFix records a certain position in the open session.
func (st *Store) AddFix(p Pos, why string) {
	if st.S.Open == nil {
		return
	}
	st.S.Open.Fixes = append(st.S.Open.Fixes, Fix{At: now(), Pos: p, Why: why})
	st.Save()
}

// Interp places a moment in the session by interpolating between fixes (the
// start and end included) — better than the live guess once the end is known.
func Interp(b *Book, s Session, t time.Time) Pos {
	type pt struct {
		t time.Time
		w int
	}
	pts := []pt{{s.Start, b.WordAt(s.From)}}
	for _, f := range s.Fixes {
		pts = append(pts, pt{f.At, b.WordAt(f.Pos)})
	}
	if !s.End.IsZero() {
		pts = append(pts, pt{s.End, b.WordAt(s.To)})
	}
	for i := 1; i < len(pts); i++ {
		a, c := pts[i-1], pts[i]
		if !t.After(c.t) {
			span := c.t.Sub(a.t).Seconds()
			if span <= 0 {
				return b.PosAtWord(c.w)
			}
			f := t.Sub(a.t).Seconds() / span
			return b.PosAtWord(a.w + int(f*float64(c.w-a.w)))
		}
	}
	return b.PosAtWord(pts[len(pts)-1].w)
}

// GuessRange is the window the reader is likely in, widening with time read
// (pace varies ±30%).
func (st *Store) GuessRange(b *Book) (Pos, Pos) {
	s := st.S.Open
	if s == nil {
		p := st.S.Pos
		return p, b.PosAtWord(b.WordAt(p) + 300)
	}
	from := b.WordAt(s.From)
	dw := s.Minutes() * st.WPM(b)
	return b.PosAtWord(from + int(dw*0.65)), b.PosAtWord(from + int(dw*1.35) + 250)
}

func (st *Store) SetPos(p Pos, sure bool) {
	st.S.Pos = p
	st.S.PosAt = now()
	st.S.PosSure = sure
}

func (st *Store) StartSession(variant string) {
	if st.S.Open != nil {
		return
	}
	st.S.Open = &Session{Start: now(), From: st.S.Pos, Variant: variant}
	st.Save()
}

// EndSession closes the open session at p (sure = the owner confirmed it).
func (st *Store) EndSession(p Pos, sure bool) {
	if st.S.Open == nil {
		return
	}
	s := *st.S.Open
	s.End = now()
	s.To = p
	s.Sure = sure
	st.S.Sessions = append(st.S.Sessions, s)
	st.S.Open = nil
	st.SetPos(p, sure)
	st.Save()
}

// PaperPage is the page the owner holds for an ebook page label (and back).
func (st *Store) PaperPage(label string) string {
	if n := PageNumber(label); n > 0 && st.S.PageShift != 0 {
		return fmt.Sprint(n + st.S.PageShift)
	}
	return label
}

func (st *Store) EbookPage(paper int) string {
	return fmt.Sprint(paper - st.S.PageShift)
}

// ReadTotal is minutes read across all sessions.
func (st *Store) ReadTotal() float64 {
	m := 0.0
	for _, s := range st.S.Sessions {
		m += s.Minutes()
	}
	if st.S.Open != nil {
		m += st.S.Open.Minutes()
	}
	return m
}

func (st *Store) MarksIn(from, to int) []Mark {
	var out []Mark
	for _, m := range st.S.Marks {
		if m.B >= from && m.B < to {
			out = append(out, m)
		}
	}
	return out
}

func (st *Store) ToggleMark(b int, kind, variant string) bool {
	for i, m := range st.S.Marks {
		if m.B == b && m.Kind == kind && m.To == 0 {
			st.S.Marks = append(st.S.Marks[:i], st.S.Marks[i+1:]...)
			st.Save()
			return false
		}
	}
	st.S.Marks = append(st.S.Marks, Mark{ID: st.ID("m"), B: b, Kind: kind, At: now(), Variant: variant})
	st.Save()
	return true
}

func (st *Store) HasMark(b int, kind string) bool {
	for _, m := range st.S.Marks {
		if m.B == b && (kind == "" || m.Kind == kind) {
			return true
		}
	}
	return false
}

func (st *Store) NotesFor(b int) []InkNote {
	var out []InkNote
	for _, n := range st.S.Notes {
		if n.B == b {
			out = append(out, n)
		}
	}
	return out
}

// now is swappable so the simulator can fast-forward a reading session.
var now = time.Now
