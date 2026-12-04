package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"strings"
)

// Hyperlinks (LINK-01). A document's links reach the device as block.links
// (characters of the block's text and an address). A link is underlined with
// a thin rule; a tap on it looks at the page it goes to: the server fetches
// it and sends its text (the Kobo has no browser), shown as a peek: nothing
// there is reading. The page's menu offers "Save to queue", and its own links
// can be followed in turn. Every document's menu also names where it came from.

// webPage is what the server sends for a linked page (/api/kobo/peek).
type webPage struct {
	Kind      string     `json:"kind"` // "page" | "other" (a file: it can only be saved)
	Title     string     `json:"title"`
	Source    string     `json:"source"`
	SourceURL string     `json:"source_url"`
	Blocks    []libBlock `json:"blocks"`
	Error     string     `json:"error"`
}

// webPeek and webSave are the server calls; tests replace them.
var webPeek = func(u string) (webPage, error) {
	var pg webPage
	err := Sync.do("GET", "/api/kobo/peek?url="+url.QueryEscape(u), nil, &pg)
	return pg, err
}

var webSave = func(u string) (duplicate bool, err error) {
	var out struct {
		Duplicate string `json:"duplicate_of"`
	}
	err = Sync.do("POST", "/api/kobo/save-url", map[string]string{"url": u}, &out)
	return out.Duplicate != "", err
}

// wordSpans: the rune range of each whitespace-separated word of text.
func wordSpans(text string) [][2]int {
	var out [][2]int
	start := -1
	i := 0
	for _, r := range text {
		if r == ' ' || r == '\n' || r == '\t' || r == '\r' || r == ' ' {
			if start >= 0 {
				out = append(out, [2]int{start, i})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
		i++
	}
	if start >= 0 {
		out = append(out, [2]int{start, i})
	}
	return out
}

// hrefOf: 1 + the index of the link that covers word n, 0 if none.
func hrefOf(links []libLink, spans [][2]int, n int) int {
	if n < 0 || n >= len(spans) {
		return 0
	}
	for i, l := range links {
		if l.S < spans[n][1] && l.S+l.N > spans[n][0] {
			return i + 1
		}
	}
	return 0
}

func webID(u string) string {
	h := sha1.Sum([]byte(u))
	return "web:" + hex.EncodeToString(h[:6])
}

// shortURL: an address as a person reads it, without the scheme.
func shortURL(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	return strings.TrimPrefix(u, "www.")
}

// webDef makes a looked-at page into a document the reader can lay out.
func webDef(pg webPage, u string) ArticleDef {
	if pg.SourceURL != "" {
		u = pg.SourceURL
	}
	def := ArticleDef{ID: webID(u), Title: pg.Title, Byline: pg.Source, Source: pg.Source, Kind: "article",
		Imgs: map[int]string{}, Web: u, SourceURL: u}
	words := 0
	for _, b := range pg.Blocks {
		if b.T == "img" {
			continue
		}
		if len(b.Links) > 0 {
			if def.Hrefs == nil {
				def.Hrefs = map[int][]libLink{}
			}
			def.Hrefs[len(def.Paras)] = b.Links
		}
		def.Paras = append(def.Paras, b.Text)
		def.Kinds = append(def.Kinds, b.T)
		def.Levels = append(def.Levels, b.Level)
		words += len(strings.Fields(b.Text))
	}
	def.Words = words
	def.Mins = max(1, words/230)
	return def
}

// peekWeb looks at the page a hyperlink goes to, on a level above the text.
func (p *Pager) peekWeb(a *App, u, from string) {
	if !Sync.Enabled() {
		Toast(a, "No server set up to fetch it")
		return
	}
	Toast(a, "Fetching the page…")
	wifiTouch()
	go func() {
		if !WifiUp() {
			wifiRaise()
			a.Async <- wifiTouch
		}
		pg, err := webPeek(u)
		if err == nil && pg.Error != "" {
			err = fmt.Errorf("%s", pg.Error)
		}
		if err != nil {
			log.Printf("web: peek %s: %v", u, err)
		}
		a.Async <- func() {
			wifiTouch()
			if err != nil {
				Toast(a, "Couldn't fetch that page")
				return
			}
			p.showWeb(a, pg, u)
		}
	}()
}

func (p *Pager) showWeb(a *App, pg webPage, u string) {
	if t := p.top(); t.Kind != LvlArticle {
		return // the reader moved on while it was fetching
	}
	if pg.Kind == "other" || len(pg.Blocks) == 0 {
		src := pg.SourceURL
		if src == "" {
			src = u
		}
		a.ShowModal(NewListSheet(a, "Nothing to read here", []sheetItem{
			{Label: "Save to queue", Sub: shortURL(src), OnTap: func() { p.saveWeb(a, src) }},
			{Label: "Close", OnTap: func() { a.modal = nil; a.Render(RefreshAuto) }},
		}))
		return
	}
	def := webDef(pg, u)
	v := NewArticle(a, def)
	p.endSession(a)
	p.chrome = false
	p.pushQuiet(Level{Kind: LvlArticle, Art: v, Peek: true})
	log.Printf("web: peek %q (%d blocks)", def.Title, len(def.Paras))
	a.Render(RefreshFull)
}

// saveWeb puts a page in the reading queue (the server fetches and keeps it).
func (p *Pager) saveWeb(a *App, u string) {
	a.modal = nil
	Toast(a, "Saving to your queue…")
	wifiTouch()
	go func() {
		if !WifiUp() {
			wifiRaise()
			a.Async <- wifiTouch
		}
		dup, err := webSave(u)
		if err != nil {
			log.Printf("web: save %s: %v", u, err)
		}
		a.Async <- func() {
			wifiTouch()
			switch {
			case err != nil:
				Toast(a, "Couldn't save it")
			case dup:
				Toast(a, "Already in your queue")
			default:
				Toast(a, "Saved to your queue")
				a.StartSync(false)
			}
		}
	}()
}

// sourceItem: the menu row that names where a document came from, and on a
// tap shows the whole address.
func (p *Pager) sourceItem(a *App, def ArticleDef) (sheetItem, bool) {
	if def.SourceURL == "" {
		return sheetItem{}, false
	}
	host := def.Source
	if host == "" {
		if pu, err := url.Parse(def.SourceURL); err == nil {
			host = strings.TrimPrefix(pu.Host, "www.")
		}
	}
	full := shortURL(def.SourceURL)
	sub := []rune(full)
	if len(sub) > 70 {
		sub = append(sub[:69], '…')
	}
	return sheetItem{Label: "Source: " + host, Sub: string(sub), OnTap: func() {
		var rows []sheetItem
		r := []rune(full)
		for len(r) > 0 {
			n := min(len(r), 44)
			rows = append(rows, sheetItem{Label: string(r[:n]), OnTap: func() { a.modal = nil; a.Render(RefreshAuto) }})
			r = r[n:]
		}
		a.ShowModal(NewListSheet(a, host, rows))
	}}, true
}
