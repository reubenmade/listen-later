package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// The article library: what the last sync left on the card.
//
//	<data>/library/index.json     the queue, server order (newest first)
//	<data>/library/<id>.json      one article as blocks, verbatim from the server
//
// It replaces the mock `articles` / `indexPages` globals in place, so every
// screen keeps working unchanged. With nothing synced yet the mocks stay.

type libProgress struct {
	Block    int     `json:"block"`
	Word     int     `json:"word"`
	Pct      float64 `json:"pct"`
	Finished bool    `json:"finished"`
	TS       string  `json:"ts"`
	// FinishedAt: when a finished document was finished (server, additive).
	FinishedAt string `json:"finished_at,omitempty"`
}

// finishedAt: the server's finish time per document, from the last sync.
var finishedAt = map[string]string{}

// finishTime is when a finished document was finished: the server's
// finished_at, else (finished here since the last sync) its last position's.
func finishTime(store *Store, id string) time.Time {
	ts := finishedAt[id]
	if ts == "" && store != nil && store.Progress[id] != nil {
		ts = store.Progress[id].TS
	}
	t, _ := time.Parse(time.RFC3339, ts)
	return t
}

type libMeta struct {
	ID        string       `json:"id"`
	Title     string       `json:"title"`
	Kind      string       `json:"kind"`
	Author    string       `json:"author"`
	Source    string       `json:"source"`
	SourceURL string       `json:"source_url"`
	Hash      string       `json:"hash"`
	Dek       string       `json:"dek"`
	Mins      int          `json:"mins"`
	Words     int          `json:"words"`
	Images    int          `json:"images"`
	CreatedAt string       `json:"created_at"`
	Progress  *libProgress `json:"progress,omitempty"`
	// From the server's catalogue (absent until a document is catalogued).
	Threads []string `json:"threads,omitempty"` // the curator's threads this belongs to
	Topics  []string `json:"topics,omitempty"`
	DocType string   `json:"doc_type,omitempty"`
	Summary string   `json:"summary,omitempty"`
	// Question is the catalogue's one question about this piece, asked on
	// the page after its last page.
	Question string `json:"question,omitempty"`
	// Set when an agent sent the document (absent = the owner saved it).
	AddedBy   string `json:"added_by,omitempty"`
	AddedNote string `json:"added_note,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"` // leaves the list then, unless kept
	// Instants (instants.go): sent with the server's "instants" listing only.
	Instant bool `json:"instant,omitempty"`
	Saved   bool `json:"saved,omitempty"` // the owner kept it forever: no expiry
	// Reactive: the instant has a spec to draw (reactive.go); servers before it never send this.
	Reactive *rxMeta `json:"reactive,omitempty"`
	// Paper: how this book opens and reads on paper (READ-16), as the newest
	// client to change it left it. Absent for books never read on paper.
	Paper *paperSync `json:"paper,omitempty"`
}

type libBlock struct {
	T     string `json:"t"` // p | h | li | quote | img
	Text  string `json:"text"`
	Level int    `json:"level,omitempty"`
	Src   string `json:"src,omitempty"` // img: index into the document's images
	// Refs: note numbers in this block's text, paired by the server with the
	// notes at the back: [word in block, first character, length, target block].
	Refs [][4]int `json:"refs,omitempty"`
	// Links: hyperlinks in the text, as characters of Text and an address.
	Links []libLink `json:"links,omitempty"`
	// Link: the passage this block quotes, in its own document (FEED-10).
	Link *docLink `json:"link,omitempty"`
}

// libLink: characters [S, S+N) of a block's text link to U.
type libLink struct {
	S int    `json:"s"`
	N int    `json:"n"`
	U string `json:"u"`
	// F: the format of a book file the link goes straight to ("epub",
	// "pdf", "mobi", "azw3", "fb2"), as the server reads the address. Sent
	// only for a looked-at web page (LINK-02).
	F string `json:"f,omitempty"`
}

// docLink is a place in another document: its block, and the words of the
// passage when the server knows them (global word numbers, inclusive).
type docLink struct {
	Article    string `json:"article"`
	Block      int    `json:"block"`
	Word       *int   `json:"word,omitempty"`
	End        *int   `json:"end,omitempty"`
	Annotation string `json:"annotation,omitempty"`
	// Open: a document the brief names, to read: it opens as from the
	// queue, at its reading position, and it is reading (FEED-10).
	Open bool `json:"open,omitempty"`
}

type libArticle struct {
	libMeta
	Blocks []libBlock `json:"blocks"`
	TOC    []tocEntry `json:"toc"`
	// Pages: a book's print edition, where each printed page starts (nil =
	// fetched before the server sent them; [] = the book has none).
	Pages *[]printPage `json:"pages"`
}

// printPage: printed page Label starts at word Word of block Block.
type printPage struct {
	Label string `json:"label"`
	Block int    `json:"block"`
	Word  int    `json:"word"`
}

// imgPath is where sync leaves figure n of a document. ".dat", not ".jpg":
// Nickel imports any image it finds on the card as a book.
func imgPath(dataDir, id, src string) string {
	return filepath.Join(libDir(dataDir), id+"-img"+src+".dat")
}

func libDir(dataDir string) string { return filepath.Join(dataDir, "library") }

func readLibIndex(dataDir string) []libMeta {
	var idx []libMeta
	if data, err := os.ReadFile(filepath.Join(libDir(dataDir), "index.json")); err == nil {
		if err := json.Unmarshal(data, &idx); err != nil {
			log.Printf("library: corrupt index: %v", err)
		}
	}
	return idx
}

// defFromLib reads one fetched document body from the card into the shape the
// screens draw. false: listed but not fetched (or unreadable).
func defFromLib(dataDir string, m libMeta) (ArticleDef, bool) {
	data, err := os.ReadFile(filepath.Join(libDir(dataDir), m.ID+".json"))
	if err != nil {
		return ArticleDef{}, false
	}
	var art libArticle
	if err := json.Unmarshal(data, &art); err != nil || len(art.Blocks) == 0 {
		return ArticleDef{}, false
	}
	def := ArticleDef{ID: m.ID, Title: m.Title, Byline: m.Source, Mins: m.Mins, Dek: m.Dek,
		Kind: m.Kind, Words: m.Words, TOC: art.TOC, Imgs: map[int]string{},
		Source: m.Source, SourceURL: m.SourceURL, Topics: m.Topics, DocType: m.DocType, Summary: m.Summary, Threads: m.Threads, Question: m.Question,
		AddedBy: m.AddedBy, AddedNote: m.AddedNote, ExpiresAt: m.ExpiresAt, Instant: m.Instant, Saved: m.Saved}
	if m.Reactive != nil && m.Instant {
		if old := rxByID(m.ID); old != nil && old.Hash == m.Reactive.Hash && len(old.Spec.Blocks) == len(art.Blocks) {
			def.Reactive = old // the one the reader may have open, with inputs not yet sent
			rxFindImages(dataDir, old)
		} else {
			def.Reactive = loadRx(dataDir, m.ID, len(art.Blocks))
		}
	}
	if art.Pages != nil {
		def.Pages = *art.Pages
	}
	if def.Kind == "" {
		def.Kind = "article"
	}
	if m.Author != "" {
		def.Byline = m.Author
	}
	if def.Byline == "" {
		def.Byline = "saved " + def.Kind
	}
	for i, b := range art.Blocks {
		text := b.Text
		if b.T == "img" {
			text = ""
			p := imgPath(dataDir, m.ID, b.Src)
			if st, err := os.Stat(p); err == nil && st.Size() > 0 {
				def.Imgs[i] = p
			}
		}
		if b.Link != nil && b.Link.Article != "" {
			if def.Links == nil {
				def.Links = map[int]docLink{}
			}
			def.Links[i] = *b.Link
		}
		if len(b.Links) > 0 {
			if def.Hrefs == nil {
				def.Hrefs = map[int][]libLink{}
			}
			def.Hrefs[i] = b.Links
		}
		if len(b.Refs) > 0 {
			if def.Refs == nil {
				def.Refs = map[int][][4]int{}
			}
			def.Refs[i] = b.Refs
		}
		def.Paras = append(def.Paras, text)
		def.Kinds = append(def.Kinds, b.T)
		def.Levels = append(def.Levels, b.Level)
	}
	return def, true
}

// LoadLibrary swaps the synced library in for the built-in articles, merges
// the server's reading positions into the store, and rebuilds the index for
// the current filter. Returns the number of documents (0 = nothing synced;
// the current set is kept).
//
// Paragraph N on the device IS block N on the server — annotations and
// positions address paragraphs by index, so nothing is dropped or merged here.
// Image blocks stay in place as zero-word paragraphs carrying a figure.
func LoadLibrary(dataDir string, store *Store) int {
	var out []ArticleDef
	fin := map[string]string{}
	defer func() { finishedAt = fin }()
	LoadInstants(dataDir, store) // their own list: never in `articles`, whatever the queue holds
	for _, m := range readLibIndex(dataDir) {
		if p := m.Progress; p != nil && store != nil {
			store.MergeServerProgress(m.ID, p.Block, p.Word, p.Pct, p.Finished, p.TS)
			if p.FinishedAt != "" {
				fin[m.ID] = p.FinishedAt
			}
		}
		if store != nil && store.Progress[m.ID] != nil && store.Progress[m.ID].Archived {
			continue
		}
		def, ok := defFromLib(dataDir, m)
		if !ok {
			continue // listed but not fetched yet
		}
		out = append(out, def)
	}
	if len(out) == 0 {
		return 0
	}
	articles = out
	loadFeed(dataDir)
	loadHabit(dataDir)
	loadAgentNotes(dataDir)
	topicN = nil
	suggested = nil
	if data, err := os.ReadFile(filepath.Join(libDir(dataDir), "suggestions.json")); err == nil {
		json.Unmarshal(data, &suggested)
	}
	curation = curatorData{}
	curationPath = filepath.Join(libDir(dataDir), "curator.json")
	if data, err := os.ReadFile(curationPath); err == nil {
		json.Unmarshal(data, &curation)
	}
	rebuildIndex(store)
	log.Printf("library: %d documents, %d shown on %d index pages", len(out), shownCount(), len(indexPages))
	return len(out)
}

// ------------------------------------------------------------- filtering

// LibFilter is the index's view of the library. Defaults to what you'd want
// on picking the device up: everything you haven't finished.
type LibFilter struct {
	Status string // "open" (unread + reading) | "reading" | "done" | "all"
	Kind   string // "all" | "article" | "book"
	Length string // "any" | "short" (<10 min) | "long" (>30 min)
	// Group / Key: only documents in this group of a grouping ("topic", "ai").
	Group, Key string
}

var libFilter = LibFilter{Status: "open", Kind: "all", Length: "any"}

func statusOf(store *Store, id string) (string, float64) {
	if store == nil || store.Progress[id] == nil {
		return "unread", 0
	}
	p := store.Progress[id]
	switch {
	case p.Finished:
		return "done", 1
	case p.Block > 0 || p.Pct > 0:
		return "reading", p.Pct
	}
	return "unread", 0
}

func (f LibFilter) match(store *Store, d *ArticleDef) bool {
	st, _ := statusOf(store, d.ID)
	switch f.Status {
	case "open":
		if st == "done" {
			return false
		}
	case "reading", "done":
		if st != f.Status {
			return false
		}
	}
	kind := d.Kind
	if kind == "" {
		kind = "article"
	}
	if f.Kind != "all" && kind != f.Kind {
		return false
	}
	switch f.Length {
	case "short":
		return d.Mins < 10
	case "long":
		return d.Mins > 30
	}
	if f.Group != "" {
		for _, k := range groupsOf(f.Group, d) {
			if k == f.Key {
				return true
			}
		}
		return false
	}
	return true
}

func shownCount() int {
	n := 0
	for _, p := range indexPages {
		n += len(p.Articles)
	}
	return n
}

// rebuildIndex lays the filtered library out as contents pages: newest
// first (server order), so a fresh save is at the top. What you're in the
// middle of has its own filter word ("Reading").
// indexPerPage: entries on one contents page — four upright, three when the
// screen is on its side and shorter.
var indexPerPage = 11

func rebuildIndex(store *Store) {
	var order []int
	for i := range articles {
		if libFilter.match(store, &articles[i]) {
			order = append(order, i)
		}
	}
	// inside a thread, the curator's reading order
	if libFilter.Group == "topic" {
		if th := curation.thread(libFilter.Key); th != nil {
			pos := map[string]int{}
			for i, id := range th.IDs {
				pos[id] = i + 1
			}
			sort.SliceStable(order, func(i, j int) bool {
				pi, pj := pos[articles[order[i]].ID], pos[articles[order[j]].ID]
				return pi != 0 && (pj == 0 || pi < pj)
			})
		}
	}
	// the Finished list, under the default order: most recently finished first
	if libFilter.Status == "done" && Dev.ListSort == "" && libFilter.Group != "topic" {
		sort.SliceStable(order, func(i, j int) bool {
			return finishTime(store, articles[order[i]].ID).After(finishTime(store, articles[order[j]].ID))
		})
	}
	// an order the reader asked for (the list's sort line) overrides both
	switch Dev.ListSort {
	case "old":
		sort.Ints(order)
		for i, j := 0, len(order)-1; i < j; i, j = i+1, j-1 {
			order[i], order[j] = order[j], order[i]
		}
	case "short", "long":
		sort.Ints(order) // newest first among equals
		sort.SliceStable(order, func(i, j int) bool {
			mi, mj := articles[order[i]].Mins, articles[order[j]].Mins
			if Dev.ListSort == "long" {
				return mi > mj
			}
			return mi < mj
		})
	}
	indexPages = nil
	for i := 0; i < len(order); i += indexPerPage {
		pg := IndexCategory{Label: "Saved"}
		pg.Articles = append(pg.Articles, order[i:min(i+indexPerPage, len(order))]...)
		indexPages = append(indexPages, pg)
	}
	if len(indexPages) == 0 {
		indexPages = []IndexCategory{{Label: "Saved"}} // an empty page, not a crash
	}
}
