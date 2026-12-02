// Package doc is the block-level document model the reader renders — the
// proto-DSL. prep/ produces it from the essay's HTML; the app only ever sees
// this. Everything interactive on the web page is either a Block type the
// reader knows how to draw (widget, detour, carousel, deck, timeline) or was
// deliberately dropped (audio, forms, video playback).
package doc

import (
	"encoding/json"
	"os"
)

// Run is a span of inline text with one style. T == "\n" forces a line break.
type Run struct {
	T    string `json:"t"`
	B    bool   `json:"b,omitempty"`
	I    bool   `json:"i,omitempty"`
	Link string `json:"link,omitempty"`
	Note string `json:"note,omitempty"` // sidenote id: rendered as a superscript ref
}

// Block types.
const (
	H1       = "h1"
	H2       = "h2" // a Part — starts a new page
	H3       = "h3"
	H4       = "h4"
	P        = "p"
	Quote    = "quote"
	Pullout  = "pullout"
	Li       = "li"
	Img      = "img"
	Rule     = "rule"
	Table    = "table"
	Detour   = "detour"   // collapsible section → tap to descend into Flows[ID]
	Carousel = "carousel" // tabbed levels → tap to descend into Flows[Tabs[i].Flow]
	Timeline = "tnode"    // one history-timeline node
	Deck     = "deck"     // practice cards → tap a card to descend into Flows[Cards[i].Flow]
	Widget   = "widget"   // native interactive figure, by ID
	Video    = "video"    // poster + caption, not playable
	Meta     = "meta"     // small grey line (category, tags, "audio not available")
)

type Block struct {
	Type string `json:"type"`
	Runs []Run  `json:"runs,omitempty"`
	// Box marks blocks inside a callout; the renderer draws a side rule.
	Box bool `json:"box,omitempty"`
	// Indent (px) and Marker for list items / quotes.
	Indent int    `json:"indent,omitempty"`
	Marker string `json:"marker,omitempty"`

	// Img / Video: pre-scaled asset relative to the assets dir.
	Src     string `json:"src,omitempty"`
	W       int    `json:"w,omitempty"`
	H       int    `json:"h,omitempty"`
	Caption []Run  `json:"caption,omitempty"`
	Alt     string `json:"alt,omitempty"`

	// Detour / Widget / Carousel / Deck.
	ID    string `json:"id,omitempty"`
	Title string `json:"title,omitempty"`
	Desc  string `json:"desc,omitempty"`
	Info  string `json:"info,omitempty"`

	Rows  [][][]Run `json:"rows,omitempty"`
	Tabs  []Tab     `json:"tabs,omitempty"`
	Cards []Card    `json:"cards,omitempty"`
	Node  *Node     `json:"node,omitempty"`
}

type Tab struct {
	Label string `json:"label"` // "01 Default"
	Title string `json:"title"`
	Flow  string `json:"flow"`
}

type Card struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Sub   string `json:"sub,omitempty"`
	Flow  string `json:"flow"`
}

type Node struct {
	Time string `json:"time"`
	Name string `json:"name"`
	Src  string `json:"src"`
	W    int    `json:"w,omitempty"`
	H    int    `json:"h,omitempty"`
	Text string `json:"text"`
}

// Doc is the whole essay. "main" is the top-level flow; every other flow is
// reached by tapping something in its parent.
type Doc struct {
	Title     string             `json:"title"`
	Byline    string             `json:"byline"`
	Flows     map[string][]Block `json:"flows"`
	Notes     map[string][]Run   `json:"notes"`
	NoteOrder []string           `json:"note_order"`
}

func Load(path string) (*Doc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d Doc
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func (d *Doc) Save(path string) error {
	data, err := json.MarshalIndent(d, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// NoteNumber returns the 1-based number of a sidenote id (0 if unknown).
func (d *Doc) NoteNumber(id string) int {
	for i, n := range d.NoteOrder {
		if n == id {
			return i + 1
		}
	}
	return 0
}
