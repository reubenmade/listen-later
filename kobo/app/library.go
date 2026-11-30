package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// The article library: what the last sync left on the card.
//
//	<data>/library/index.json     the queue, server order (newest first)
//	<data>/library/<id>.json      one article as blocks, verbatim from the server
//
// It replaces the mock `articles` / `indexPages` globals in place, so every
// screen keeps working unchanged. With nothing synced yet the mocks stay.

type libMeta struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Source    string `json:"source"`
	Hash      string `json:"hash"`
	Dek       string `json:"dek"`
	Mins      int    `json:"mins"`
	Words     int    `json:"words"`
	CreatedAt string `json:"created_at"`
}

type libBlock struct {
	T     string `json:"t"` // p | h | li | quote | img
	Text  string `json:"text"`
	Level int    `json:"level,omitempty"`
}

type libArticle struct {
	libMeta
	Blocks []libBlock `json:"blocks"`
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

// blockPara renders one block as the paragraph text the reader lays out.
// Paragraph N on the device IS block N on the server — annotations address
// paragraphs by index, so nothing may be dropped or merged here (image blocks
// become a one-line placeholder rather than vanishing).
func blockPara(b libBlock) string {
	switch b.T {
	case "h":
		return strings.ToUpper(b.Text)
	case "li":
		return "•  " + b.Text
	case "quote":
		return "“" + strings.Trim(b.Text, "“”\"") + "”"
	case "img":
		if b.Text != "" {
			return "[ figure: " + b.Text + " ]"
		}
		return "[ figure ]"
	}
	return b.Text
}

// LoadLibrary swaps the synced queue in for the built-in articles. Returns the
// number of articles loaded (0 = nothing synced; the current set is kept).
func LoadLibrary(dataDir string) int {
	var out []ArticleDef
	for _, m := range readLibIndex(dataDir) {
		data, err := os.ReadFile(filepath.Join(libDir(dataDir), m.ID+".json"))
		if err != nil {
			continue // listed but not fetched yet
		}
		var art libArticle
		if err := json.Unmarshal(data, &art); err != nil || len(art.Blocks) == 0 {
			continue
		}
		def := ArticleDef{ID: m.ID, Title: m.Title, Byline: m.Source, Mins: m.Mins, Dek: m.Dek}
		if def.Byline == "" {
			def.Byline = "saved article"
		}
		for _, b := range art.Blocks {
			def.Paras = append(def.Paras, blockPara(b))
		}
		out = append(out, def)
	}
	if len(out) == 0 {
		return 0
	}
	articles = out
	// Contents pages of four, newest first.
	indexPages = nil
	for i := 0; i < len(out); i += 4 {
		pg := IndexCategory{Label: "Saved articles"}
		if i > 0 {
			pg.Label = fmt.Sprintf("Saved articles, continued")
		}
		for j := i; j < i+4 && j < len(out); j++ {
			pg.Articles = append(pg.Articles, j)
		}
		indexPages = append(indexPages, pg)
	}
	log.Printf("library: %d articles on %d index pages", len(out), len(indexPages))
	return len(out)
}
