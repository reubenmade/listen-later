package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Note attached to a highlight. Pen notes keep raw strokes so the server
// can run handwriting-to-text on them later.
type Note struct {
	Type    string     `json:"type"` // "text" | "pen"
	Text    string     `json:"text,omitempty"`
	Strokes [][][2]int `json:"strokes,omitempty"` // normalized to the pen pad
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
	ID        string   `json:"id"`
	Article   string   `json:"article"`
	Page      int      `json:"page"`
	Para      int      `json:"para"` // paragraph index within the article
	Stroke    [][2]int `json:"stroke"`
	CreatedAt string   `json:"created_at"`
}

// PonderInk is one pen stroke on a pondering notebook page.
type PonderInk struct {
	ID        string   `json:"id"`
	Pondering int      `json:"pondering"`
	Page      int      `json:"page"` // 0 = the summary card itself
	Stroke    [][2]int `json:"stroke"`
	CreatedAt string   `json:"created_at"`
}

// Store persists annotations to disk and mirrors every mutation into a
// queue directory. A future sync worker drains queue/ to the listen-later
// server; the app never blocks on the network. (In this build nothing
// drains it — the data is fake and stays local.)
type Store struct {
	dir        string
	Highlights []Highlight
	Margins    []MarginInk
	Ponders    []PonderInk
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
		m.ID, m.Article, m.Page, m.Para, len(m.Stroke))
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
