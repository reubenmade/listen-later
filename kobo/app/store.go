package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Note attached to a highlight. Pen notes keep raw strokes so the server
// can run handwriting-to-text on them later.
type Note struct {
	Type string `json:"type"` // "text" | "pen"
	Text string `json:"text,omitempty"`
	// Every pen stroke in the note. A point is [x, y, w]: w is the line's
	// width there in tenths of a pixel (nib.go), absent or 0 in ink made
	// before 2026-12-02, which is drawn at one width. Readers that take a
	// point as [x, y] keep working.
	Strokes [][][3]int `json:"strokes,omitempty"`
	// Blocks is the note as it was made: text and handwriting in order.
	// Text and Strokes above are kept alongside for readers that want one
	// plain text (the server, agents) — Blocks is what the device draws.
	Blocks []NoteBlock `json:"blocks,omitempty"`
}

// NoteBlock is a run of text (paragraphs separated by newlines) or a patch
// of handwriting (points relative to the patch, at the width it was made).
type NoteBlock struct {
	T       string     `json:"t"` // "text" | "ink"
	Text    string     `json:"text,omitempty"`
	Strokes [][][3]int `json:"strokes,omitempty"` // points are [x, y, w], as in Note
	W       int        `json:"w,omitempty"`
	H       int        `json:"h,omitempty"`
}

type Highlight struct {
	ID        string `json:"id"`
	Article   string `json:"article"`
	Start     int    `json:"start"` // word index range within the article
	End       int    `json:"end"`
	Text      string `json:"text"`
	Color     string `json:"color,omitempty"` // hlPalette name
	Note      *Note  `json:"note,omitempty"`
	CreatedAt string `json:"created_at"`
}

// MarginInk is one pen stroke written in an article's margin gutter,
// anchored to the nearest paragraph (the anchor is what a future gloss
// pass cares about; the page/coords are what rendering cares about).
type MarginInk struct {
	ID      string `json:"id"`
	Article string `json:"article"`
	Page    int    `json:"page"`
	Para    int    `json:"para"` // paragraph index within the article
	// Anchored ink (Anchored=true): stroke Y values are relative to the top
	// of the line holding global word AnchorWord, so the ink follows its
	// paragraph through any re-layout (font size, pushed margins). X stays
	// absolute — ink lives in the page's margins. Older strokes are absolute
	// and belong to Page.
	Anchored   bool     `json:"anchored,omitempty"`
	AnchorWord int      `json:"anchor_word,omitempty"`
	Stroke     [][3]int `json:"stroke"` // [x, y, w]: see Note.Strokes
	// Word-relative ink (Pts set): every point is tied to a word, so the
	// stroke survives any re-layout — rotation, font size, pushed margins.
	// A point is {word, kind, u, v, line, w}:
	//   kind 0  on the text, flowing: u = permille across that word. Used for
	//           underlines and strike-throughs, which re-wrap with the words.
	//   kind 1  left margin:  u = px left of the paragraph's left edge
	//   kind 2  right margin: u = px right of the paragraph's right edge
	//   kind 3  rigid, on the text: u = px right of the word's left edge
	//   v       permille of the line height below the top of the word's line
	//   line    which line the point was on when drawn (to spot a re-wrap)
	//   w       the line's width there, tenths of a pixel (0 or absent: the
	//           plain width; see Note.Strokes)
	// px values are in LH-sized lines and scale with the line height.
	Pts       [][6]int `json:"pts,omitempty"`
	LH        int      `json:"lh,omitempty"`
	CreatedAt string   `json:"created_at"`
}

// PonderInk is one pen stroke on a pondering notebook page.
type PonderInk struct {
	ID        string   `json:"id"`
	Pondering int      `json:"pondering"`
	Page      int      `json:"page"` // 0 = the summary card itself
	Stroke    [][3]int `json:"stroke"`
	CreatedAt string   `json:"created_at"`
}

// Store persists annotations to disk and mirrors every mutation into a
// queue directory. A future sync worker drains queue/ to the listen-later
// server; the app never blocks on the network. (In this build nothing
// drains it — the data is fake and stays local.)
// Progress is where you are in one document: a BLOCK index (+ word), never a
// page — it means the same thing at any font size and on any client.
type Progress struct {
	Block    int     `json:"block"`
	Word     int     `json:"word"`
	Pct      float64 `json:"pct"`
	Finished bool    `json:"finished"`
	TS       string  `json:"ts"`
	Archived bool    `json:"archived,omitempty"`
}

type Store struct {
	dir        string
	Highlights []Highlight
	Margins    []MarginInk
	Ponders    []PonderInk
	Progress   map[string]*Progress
	// Shifts: per article, per paragraph, how many tab stops the left and
	// right edges of that paragraph are pushed in — room made beside a
	// passage for notes (the margin-boosting gesture).
	Shifts map[string]map[int][2]int
}

func OpenStore(dir string) *Store {
	s := &Store{dir: dir}
	os.MkdirAll(filepath.Join(dir, "queue"), 0755)
	load := func(name string, v any) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			if err := json.Unmarshal(data, v); err != nil {
				log.Printf("store: corrupt %s, starting fresh: %v", name, err)
			}
		}
	}
	load("highlights.json", &s.Highlights)
	load("margins.json", &s.Margins)
	load("ponderink.json", &s.Ponders)
	load("shifts.json", &s.Shifts)
	if s.Shifts == nil {
		s.Shifts = map[string]map[int][2]int{}
	}
	load("progress.json", &s.Progress)
	if s.Progress == nil {
		s.Progress = map[string]*Progress{}
	}
	return s
}

func (s *Store) path() string { return filepath.Join(s.dir, "highlights.json") }

func (s *Store) flush() {
	s.flushFile("highlights.json", s.Highlights)
}

func (s *Store) flushFile(name string, v any) {
	data, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(filepath.Join(s.dir, name), data, 0644); err != nil {
		log.Printf("store: write %s: %v", name, err)
	}
}

func (s *Store) enqueue(op string, h Highlight) {
	item := struct {
		Op        string    `json:"op"`
		Highlight Highlight `json:"highlight"`
	}{op, h}
	data, _ := json.MarshalIndent(item, "", "  ")
	name := fmt.Sprintf("%d-%s-%s.json", time.Now().UnixMilli(), op, h.ID)
	if err := os.WriteFile(filepath.Join(s.dir, "queue", name), data, 0644); err != nil {
		log.Printf("store: queue write: %v", err)
	}
}

func (s *Store) Add(h Highlight) {
	h.ID = fmt.Sprintf("hl-%d", time.Now().UnixNano())
	h.CreatedAt = time.Now().Format(time.RFC3339)
	s.Highlights = append(s.Highlights, h)
	s.flush()
	s.enqueue("add", h)
	log.Printf("store: added %s (%q, note=%v)", h.ID, h.Text, h.Note != nil)
}

// Update replaces an existing highlight (note edits) and queues the change.
func (s *Store) Update(h Highlight) {
	for i := range s.Highlights {
		if s.Highlights[i].ID == h.ID {
			s.Highlights[i] = h
			s.flush()
			s.enqueue("update", h)
			log.Printf("store: updated %s (note=%v)", h.ID, h.Note != nil)
			return
		}
	}
}

func (s *Store) Delete(id string) {
	for i, h := range s.Highlights {
		if h.ID == id {
			s.Highlights = append(s.Highlights[:i], s.Highlights[i+1:]...)
			s.flush()
			s.enqueue("delete", h)
			return
		}
	}
}

func (s *Store) ForArticle(article string) []Highlight {
	var out []Highlight
	for _, h := range s.Highlights {
		if h.Article == article {
			out = append(out, h)
		}
	}
	return out
}

// ------------------------------------------------------------- margin ink

func (s *Store) AddMargin(m MarginInk) {
	m.ID = fmt.Sprintf("mg-%d", time.Now().UnixNano())
	m.CreatedAt = time.Now().Format(time.RFC3339)
	s.Margins = append(s.Margins, m)
	s.flushFile("margins.json", s.Margins)
	s.enqueueAny("add-margin", m.ID, m)
	log.Printf("store: margin ink %s (art=%s page=%d para=%d, %d pts)",
		m.ID, m.Article, m.Page, m.Para, len(m.Stroke)+len(m.Pts))
}

func (s *Store) MarginForPage(article string, page int) []MarginInk {
	var out []MarginInk
	for _, m := range s.Margins {
		if m.Article == article && m.Page == page {
			out = append(out, m)
		}
	}
	return out
}

func (s *Store) MarginForArticle(article string) []MarginInk {
	var out []MarginInk
	for _, m := range s.Margins {
		if m.Article == article {
			out = append(out, m)
		}
	}
	return out
}

// ------------------------------------------------------------ ponder ink

func (s *Store) AddPonderInk(p PonderInk) {
	p.ID = fmt.Sprintf("pk-%d", time.Now().UnixNano())
	p.CreatedAt = time.Now().Format(time.RFC3339)
	s.Ponders = append(s.Ponders, p)
	s.flushFile("ponderink.json", s.Ponders)
	s.enqueueAny("add-ponder-ink", p.ID, p)
	log.Printf("store: ponder ink %s (pond=%d page=%d, %d pts)",
		p.ID, p.Pondering, p.Page, len(p.Stroke))
}

func (s *Store) PonderInkFor(pond, page int) []PonderInk {
	var out []PonderInk
	for _, p := range s.Ponders {
		if p.Pondering == pond && p.Page == page {
			out = append(out, p)
		}
	}
	return out
}

// PonderTouches counts distinct ink events on a pondering — the cheap
// dwell/engagement signal the card footer shows as tick marks.
func (s *Store) PonderTouches(pond int) int {
	n := 0
	for _, p := range s.Ponders {
		if p.Pondering == pond {
			n++
		}
	}
	return n
}

// SetProgress records the reading position and queues it for the server. Only
// the newest position per document is worth sending, so older queued ones are
// dropped first.
func (s *Store) SetProgress(article string, block int, pct float64, finished bool) {
	p := s.Progress[article]
	if p == nil {
		p = &Progress{}
		s.Progress[article] = p
	}
	p.Block, p.Word, p.Pct = block, 0, pct
	p.Finished = p.Finished || finished
	p.TS = time.Now().UTC().Format(time.RFC3339)
	s.flushFile("progress.json", s.Progress)
	old, _ := filepath.Glob(filepath.Join(s.dir, "queue", "*-progress-"+article+".json"))
	for _, f := range old {
		os.Remove(f)
	}
	s.enqueueAny("progress", article, map[string]any{
		"article": article, "block": p.Block, "word": 0, "pct": p.Pct, "finished": p.Finished, "ts": p.TS,
	})
}

// MergeServerProgress adopts the server's position when it is newer than ours
// (you read further on another device).
func (s *Store) MergeServerProgress(article string, block, word int, pct float64, finished bool, ts string) {
	p := s.Progress[article]
	if p != nil && p.TS >= ts {
		return
	}
	archived := p != nil && p.Archived
	s.Progress[article] = &Progress{Block: block, Word: word, Pct: pct, Finished: finished, TS: ts, Archived: archived}
	s.flushFile("progress.json", s.Progress)
}

// Shift returns a paragraph's pushed-in tab stops (left, right).
func (s *Store) Shift(article string, para int) (int, int) {
	v := s.Shifts[article][para]
	return v[0], v[1]
}

// SetShift records a paragraph's pushed margins and queues it for the server.
func (s *Store) SetShift(article string, para, left, right int) {
	if s.Shifts[article] == nil {
		s.Shifts[article] = map[int][2]int{}
	}
	if left == 0 && right == 0 {
		delete(s.Shifts[article], para)
	} else {
		s.Shifts[article][para] = [2]int{left, right}
	}
	s.flushFile("shifts.json", s.Shifts)
	id := fmt.Sprintf("shift-%s-%d", article, para)
	s.enqueueAny("para-margin", id, map[string]any{
		"id": id, "article": article, "para": para, "left": left, "right": right,
		"created_at": time.Now().Format(time.RFC3339),
	})
}

// DeleteMargin removes one margin-ink stroke (the pen's eraser end).
func (s *Store) DeleteMargin(id string) {
	for i, m := range s.Margins {
		if m.ID == id {
			s.Margins = append(s.Margins[:i], s.Margins[i+1:]...)
			s.flushFile("margins.json", s.Margins)
			s.enqueueAny("delete-margin", id, map[string]any{"id": id, "article": m.Article})
			return
		}
	}
}

// DeletePonderInk removes one notebook stroke.
func (s *Store) DeletePonderInk(id string) {
	for i, p := range s.Ponders {
		if p.ID == id {
			s.Ponders = append(s.Ponders[:i], s.Ponders[i+1:]...)
			s.flushFile("ponderink.json", s.Ponders)
			s.enqueueAny("delete-ponder-ink", id, map[string]any{"id": id})
			return
		}
	}
}

// pendingOps lists the ids that still have an op waiting to be sent (or one
// the server refused): for those this device's copy is the newer one.
func (s *Store) pendingOps(ops ...string) map[string]bool {
	out := map[string]bool{}
	for _, dir := range []string{"queue", "queue-failed"} {
		files, _ := os.ReadDir(filepath.Join(s.dir, dir))
		for _, f := range files {
			name := strings.TrimSuffix(f.Name(), ".json")
			for _, op := range ops {
				if i := strings.Index(name, "-"+op+"-"); i >= 0 {
					out[name[i+len(op)+2:]] = true
				}
			}
		}
	}
	return out
}

// MergeHighlights brings the highlights in line with the server's after a
// sync: ones made on another client are added, ones changed there (a colour,
// a note) replace this device's copy, and, when the server's list is
// complete, ones removed there are removed here. A highlight with a change
// still waiting to be sent is left alone. Returns how many changed.
func (s *Store) MergeHighlights(remote []Highlight, complete bool) int {
	pending := s.pendingOps("add", "update", "delete")
	at := map[string]int{}
	for i, h := range s.Highlights {
		at[h.ID] = i
	}
	seen := map[string]bool{}
	n := 0
	for _, h := range remote {
		if h.ID == "" {
			continue
		}
		seen[h.ID] = true
		if pending[h.ID] {
			continue
		}
		i, have := at[h.ID]
		if !have {
			at[h.ID] = len(s.Highlights)
			s.Highlights = append(s.Highlights, h)
			n++
			continue
		}
		ours, _ := json.Marshal(s.Highlights[i])
		theirs, _ := json.Marshal(h)
		if !bytes.Equal(ours, theirs) {
			s.Highlights[i] = h
			n++
		}
	}
	if complete {
		var kept, gone []Highlight
		for _, h := range s.Highlights {
			if seen[h.ID] || pending[h.ID] {
				kept = append(kept, h)
			} else {
				gone = append(gone, h)
			}
		}
		if len(gone) > 0 {
			// kept aside rather than lost, in case the server was wrong
			var old []Highlight
			if data, err := os.ReadFile(filepath.Join(s.dir, "highlights-removed.json")); err == nil {
				json.Unmarshal(data, &old)
			}
			s.flushFile("highlights-removed.json", append(old, gone...))
			s.Highlights = kept
			n += len(gone)
			log.Printf("store: %d highlights removed on another client", len(gone))
		}
	}
	if n > 0 {
		s.flush()
	}
	return n
}

// Restore un-hides documents that were archived here and have since been
// restored on another client: the server lists them again and no archive of
// ours is still waiting to be sent.
func (s *Store) Restore(listed []string) {
	pending := s.pendingOps("archive")
	changed := false
	for _, id := range listed {
		if p := s.Progress[id]; p != nil && p.Archived && !pending[id] {
			p.Archived = false
			changed = true
		}
	}
	if changed {
		s.flushFile("progress.json", s.Progress)
	}
}

// Archive hides a document here and tells the server to archive it.
func (s *Store) Archive(article string) {
	p := s.Progress[article]
	if p == nil {
		p = &Progress{}
		s.Progress[article] = p
	}
	p.Archived = true
	s.flushFile("progress.json", s.Progress)
	s.enqueueAny("archive", article, map[string]any{"article": article})
}

// InstantLife queues the owner's choice at the end of an instant: life is
// "hour" | "day" | "week" | "forever" | "archive" (the server's "instant" op,
// pkm/device.py). The id carries the choice so two choices in a row are two files.
func (s *Store) InstantLife(article, life string) {
	s.enqueueAny("instant", fmt.Sprintf("%s-%s-%d", article, life, time.Now().UnixNano()), map[string]any{
		"article": article, "life": life, "ts": time.Now().UTC().Format(time.RFC3339),
	})
}

// Event records an engagement event (open, finish…) for the server's trail —
// the raw material for deciding later what is worth keeping.
func (s *Store) Event(typ, article string, data map[string]any) {
	id := fmt.Sprintf("ev%d", time.Now().UnixNano())
	s.enqueueAny("event", id, map[string]any{
		"type": typ, "article": article, "ts": time.Now().UTC().Format(time.RFC3339), "data": data,
	})
}

// enqueueAny mirrors a non-highlight mutation into the sync queue.
func (s *Store) enqueueAny(op, id string, v any) {
	item := struct {
		Op   string `json:"op"`
		Data any    `json:"data"`
	}{op, v}
	data, _ := json.MarshalIndent(item, "", "  ")
	name := fmt.Sprintf("%d-%s-%s.json", time.Now().UnixMilli(), op, id)
	if err := os.WriteFile(filepath.Join(s.dir, "queue", name), data, 0644); err != nil {
		log.Printf("store: queue write: %v", err)
	}
}
