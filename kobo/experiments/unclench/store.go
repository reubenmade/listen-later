package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Annotation store, ported from app/store.go: highlights (with optional pen
// or typed notes) and margin ink, persisted as JSON next to the binary and
// mirrored into queue/ for a future sync worker. Ranges address words by
// their index within a flow, which survives re-pagination.

type Note struct {
	Type    string     `json:"type"` // "text" | "pen"
	Text    string     `json:"text,omitempty"`
	Strokes [][][2]int `json:"strokes,omitempty"`
}

type Highlight struct {
	ID        string `json:"id"`
	Doc       string `json:"doc"`
	Flow      string `json:"flow"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Text      string `json:"text"`
	Color     string `json:"color,omitempty"`
	Note      *Note  `json:"note,omitempty"`
	CreatedAt string `json:"created_at"`
}

// MarginInk is one pen stroke in a page's gutter, anchored to the nearest
// word index (so it can be related back to the paragraph later).
type MarginInk struct {
	ID        string   `json:"id"`
	Doc       string   `json:"doc"`
	Flow      string   `json:"flow"`
	Page      int      `json:"page"`
	Anchor    int      `json:"anchor"`
	Stroke    [][2]int `json:"stroke"`
	CreatedAt string   `json:"created_at"`
}

type Store struct {
	dir        string
	docID      string
	Highlights []Highlight
	Margins    []MarginInk
}

func OpenStore(dir, docID string) *Store {
	s := &Store{dir: dir, docID: docID}
	os.MkdirAll(filepath.Join(dir, "queue"), 0o755)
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
	return s
}

func (s *Store) flushFile(name string, v any) {
	data, _ := json.MarshalIndent(v, "", "  ")
	writeSynced(filepath.Join(s.dir, name), data)
}

// writeSynced writes and fsyncs: FAT drops unsynced writes on a hard restart.
func writeSynced(path string, data []byte) {
	f, err := os.Create(path)
	if err != nil {
		log.Printf("store: write %s: %v", path, err)
		return
	}
	f.Write(data)
	f.Sync()
	f.Close()
}

func (s *Store) enqueue(op, id string, v any) {
	item := struct {
		Op   string `json:"op"`
		Data any    `json:"data"`
	}{op, v}
	data, _ := json.MarshalIndent(item, "", "  ")
	name := fmt.Sprintf("%d-%s-%s.json", time.Now().UnixMilli(), op, id)
	writeSynced(filepath.Join(s.dir, "queue", name), data)
}

func (s *Store) Add(h Highlight) {
	h.ID = fmt.Sprintf("hl-%d", time.Now().UnixNano())
	h.Doc = s.docID
	h.CreatedAt = time.Now().Format(time.RFC3339)
	s.Highlights = append(s.Highlights, h)
	s.flushFile("highlights.json", s.Highlights)
	s.enqueue("add", h.ID, h)
	log.Printf("store: added %s (%q, note=%v)", h.ID, h.Text, h.Note != nil)
}

func (s *Store) Update(h Highlight) {
	for i := range s.Highlights {
		if s.Highlights[i].ID == h.ID {
			s.Highlights[i] = h
			s.flushFile("highlights.json", s.Highlights)
			s.enqueue("update", h.ID, h)
			return
		}
	}
}

func (s *Store) Delete(id string) {
	for i, h := range s.Highlights {
		if h.ID == id {
			s.Highlights = append(s.Highlights[:i], s.Highlights[i+1:]...)
			s.flushFile("highlights.json", s.Highlights)
			s.enqueue("delete", h.ID, h)
			return
		}
	}
}

func (s *Store) ForFlow(flow string) []Highlight {
	var out []Highlight
	for _, h := range s.Highlights {
		if h.Flow == flow {
			out = append(out, h)
		}
	}
	return out
}

func (s *Store) AddMargin(m MarginInk) {
	m.ID = fmt.Sprintf("mg-%d", time.Now().UnixNano())
	m.Doc = s.docID
	m.CreatedAt = time.Now().Format(time.RFC3339)
	s.Margins = append(s.Margins, m)
	s.flushFile("margins.json", s.Margins)
	s.enqueue("add-margin", m.ID, m)
	log.Printf("store: margin ink %s (flow=%s page=%d, %d pts)", m.ID, m.Flow, m.Page, len(m.Stroke))
}

func (s *Store) MarginForPage(flow string, page int) []MarginInk {
	var out []MarginInk
	for _, m := range s.Margins {
		if m.Flow == flow && m.Page == page {
			out = append(out, m)
		}
	}
	return out
}
