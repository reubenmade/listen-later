package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
)

// Hyperlinks (LINK-01). A document's links reach the device as block.links
// (characters of the block's text and an address). A link is underlined with
// a thin rule; a tap on it looks at the page it goes to: the server fetches
// it and sends its text (the Kobo has no browser), shown as a peek: nothing
// there is reading. The page's menu offers "Save to queue", and its own links
// can be followed in turn. Every document's menu also names where it came from.

// Books from the web (LINK-02). Any site can be looked at the same way: the
// "Web" door on the reading desk takes an address, a page's search box is in
// its menu, and a link straight to a book file (EPUB, PDF, Kindle…) offers
// "Add to library": the server fetches and converts it, and it arrives as a
// book at the sync. Nothing here knows any one site.

// webPage is what the server sends for a linked page (/api/kobo/peek).
type webPage struct {
	Kind      string     `json:"kind"` // "page" | "other" (a file: it can only be saved)
	Title     string     `json:"title"`
	Source    string     `json:"source"`
	SourceURL string     `json:"source_url"`
	Blocks    []libBlock `json:"blocks"`
	Error     string     `json:"error"`
	// a file ("other"): its format, its size in bytes (0 = not known), and
	// whether the library can read it (Why says why not)
	Format   string `json:"format"`
	Size     int64  `json:"size"`
	Readable *bool  `json:"readable"`
	Why      string `json:"why"`
	// a page: the book files it links to, and its search boxes
	Files    []webFile   `json:"files"`
	Searches []webSearch `json:"searches"`
}

// webFile is a book file a page links to.
type webFile struct {
	U    string `json:"u"`
	F    string `json:"f"`
	Text string `json:"text"`
}

// webSearch is a page's search box: its results are at
// Action?Field=<words>&<Hidden>.
type webSearch struct {
	Action string            `json:"action"`
	Field  string            `json:"field"`
	Hidden map[string]string `json:"hidden"`
	Label  string            `json:"label"`
}

// searchURL is the address of a search box's results for the words q.
func (f webSearch) searchURL(q string) string {
	u, err := url.Parse(f.Action)
	if err != nil {
		return ""
	}
	v := u.Query()
	for k, x := range f.Hidden {
		v.Set(k, x)
	}
	v.Set(f.Field, q)
	u.RawQuery = v.Encode()
	u.Fragment = ""
	return u.String()
}

// ebookPath mirrors the server's ingest.ebook_format: an address that names
// a book file, Project Gutenberg's "1342.epub3.images" included.
var ebookPath = regexp.MustCompile(`(?i)\.(epub3?|kepub|pdf|mobi|azw3?|kf8|kindle|prc|fb2)(?:\.(?:images|noimages|zip|epub))?$`)

// bookFormat: the format of the book file an address goes straight to, ""
// when it does not look like one (it is then looked at, and the server says).
func bookFormat(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return ""
	}
	m := ebookPath.FindStringSubmatch(pu.Path)
	if m == nil {
		return ""
	}
	f := strings.ToLower(m[1])
	switch f {
	case "epub3", "kepub":
		return "epub"
	case "kf8":
		return "azw3"
	case "azw", "kindle", "prc":
		return "mobi"
	}
	return f
}

// formatName: how a person names a format.
func formatName(f string) string {
	switch f {
	case "mobi", "azw3":
		return "Kindle (" + strings.ToUpper(f) + ")"
	case "":
		return "File"
	}
	return strings.ToUpper(f)
}

func sizeText(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n < 1<<20:
		return fmt.Sprintf("%d KB", n>>10+1)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
}

func hostOf(u string) string {
	if pu, err := url.Parse(u); err == nil {
		return strings.TrimPrefix(pu.Host, "www.")
	}
	return ""
}

func runeSlice(s string, lo, hi int) string {
	r := []rune(s)
	lo, hi = clamp(lo, 0, len(r)), clamp(hi, 0, len(r))
	if hi <= lo {
		return ""
	}
	return strings.TrimSpace(string(r[lo:hi]))
}

// typedAddress makes what was typed into an address: "gutenberg.org" is
// https://gutenberg.org. "" when it is not one (words, no dot).
func typedAddress(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t") {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(s), "http://") && !strings.HasPrefix(strings.ToLower(s), "https://") {
		s = "https://" + s
	}
	pu, err := url.Parse(s)
	if err != nil || !strings.Contains(pu.Host, ".") {
		return ""
	}
	return s
}

// webPeek and webSave are the server calls; tests replace them.
var webPeek = func(u string) (webPage, error) {
	var pg webPage
	err := Sync.do("GET", "/api/kobo/peek?url="+url.QueryEscape(u), nil, &pg)
	return pg, err
}

// webSaved is the server's answer to a save.
type webSaved struct {
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Status    string `json:"status"` // "ready", "pending" (a PDF converting), "working" (still fetching)
	Duplicate string `json:"duplicate_of"`
}

var webSave = func(u string) (webSaved, error) {
	var out webSaved
	err := Sync.do("POST", "/api/kobo/save-url", map[string]string{"url": u}, &out)
	return out, err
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
	def.WebFiles, def.WebSearches = pg.Files, pg.Searches
	def.Words = words
	def.Mins = max(1, words/230)
	return def
}

// openLink follows a link in the text: a book file is offered at once
// (nothing to fetch to know it), anything else is looked at.
func (p *Pager) openLink(a *App, l libLink, text string) {
	f := l.F
	if f == "" {
		f = bookFormat(l.U)
	}
	if f != "" {
		p.offerBook(a, l.U, f, 0, text, nil)
		return
	}
	p.peekWeb(a, l.U, text)
}

// peekWeb looks at the page an address goes to, on a level above whatever
// is open: a document, a page looked at before, or the desk.
func (p *Pager) peekWeb(a *App, u, text string) {
	if !Sync.Enabled() {
		Toast(a, "No server set up to fetch it")
		return
	}
	Toast(a, "Fetching "+fitText(Small, shortURL(u), 600)+"…")
	wifiTouch()
	depth := len(p.levels)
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
			if len(p.levels) != depth || a.modal != nil {
				return // the reader moved on while it was fetching
			}
			if err != nil {
				Toast(a, "Couldn't fetch that page")
				return
			}
			p.showWeb(a, pg, u, text)
		}
	}()
}

func (p *Pager) showWeb(a *App, pg webPage, u, text string) {
	if pg.Kind == "other" || len(pg.Blocks) == 0 {
		src := pg.SourceURL
		if src == "" {
			src = u
		}
		if pg.Format != "" && pg.Readable != nil {
			p.offerBook(a, src, pg.Format, pg.Size, text, &pg)
			return
		}
		a.ShowModal(NewListSheet(a, "Nothing to read here", []sheetItem{
			{Label: "Save to queue", Sub: shortURL(src), OnTap: func() { p.saveWeb(a, src) }},
			{Label: "Close", OnTap: func() { a.modal = nil; a.Render(RefreshAuto) }},
		}))
		return
	}
	def := webDef(pg, u)
	v := NewArticle(a, def)
	if t := p.top(); t.Kind == LvlArticle {
		p.endSession(a)
	}
	p.chrome = false
	p.pushQuiet(Level{Kind: LvlArticle, Art: v, Peek: true})
	log.Printf("web: peek %q (%d blocks, %d files, %d searches)", def.Title, len(def.Paras), len(def.WebFiles), len(def.WebSearches))
	a.Render(RefreshFull)
	if n := len(def.WebFiles); n > 0 {
		Toast(a, plural(n, "book file")+" on this page · in the menu")
	}
}

// offerBook: a link straight to a book file. "Add to library" fetches it on
// the server, converts it, and it arrives as a book. pg is the server's look
// at the file when there was one (it may say the file cannot be read).
func (p *Pager) offerBook(a *App, u, f string, size int64, text string, pg *webPage) {
	title := strings.TrimSpace(text)
	if title == "" || len([]rune(title)) < 3 {
		title = "A book file"
	}
	if pg != nil && (text == "" || title == "A book file") && pg.Title != "" {
		title = pg.Title
	}
	sub := []string{formatName(f)}
	if s := sizeText(size); s != "" {
		sub = append(sub, s)
	}
	if h := hostOf(u); h != "" {
		sub = append(sub, h)
	}
	var items []sheetItem
	if pg != nil && pg.Readable != nil && !*pg.Readable {
		why := pg.Why
		if why == "" {
			why = "the library doesn't read " + formatName(f) + " files"
		}
		items = append(items, sheetItem{Label: "Can't be read here", Sub: why})
	} else {
		items = append(items, sheetItem{Label: "Add to library", Sub: strings.Join(sub, "  ·  "), OnTap: func() { p.saveWeb(a, u) }})
	}
	items = append(items, sheetItem{Label: "Close", OnTap: func() { a.modal = nil; a.Render(RefreshAuto) }})
	a.ShowModal(NewListSheet(a, fitText(Body, title, a.W-200), items))
}

// saveWeb puts an address in the library: a page in the reading queue, a
// book file as a book (the server fetches and keeps it).
func (p *Pager) saveWeb(a *App, u string) {
	a.modal = nil
	book := bookFormat(u) != ""
	if book {
		Toast(a, "Adding it to your library…")
	} else {
		Toast(a, "Saving to your queue…")
	}
	wifiTouch()
	go func() {
		if !WifiUp() {
			wifiRaise()
			a.Async <- wifiTouch
		}
		out, err := webSave(u)
		if err != nil {
			log.Printf("web: save %s: %v", u, err)
		}
		a.Async <- func() {
			wifiTouch()
			a.Render(RefreshAuto)
			Toast(a, savedText(out, err, book))
			if err == nil && out.Duplicate == "" && out.Status != "working" {
				a.StartSync(false)
			}
		}
	}()
}

// serverWhy picks the server's reason out of a failed call's error.
var serverWhy = regexp.MustCompile(`"error":\s*"([^"]+)`)

// savedText: what to tell the reader once a save has been answered.
func savedText(out webSaved, err error, book bool) string {
	where := "your queue"
	if book || out.Kind == "book" {
		where = "your library"
	}
	name := "it"
	if t := []rune(strings.TrimSpace(out.Title)); len(t) > 0 {
		if len(t) > 40 {
			t = append(t[:39], '…')
		}
		name = "“" + string(t) + "”"
	}
	switch {
	case err != nil && book:
		why := err.Error()
		if m := serverWhy.FindStringSubmatch(why); m != nil {
			why = m[1]
		}
		return "Couldn't add it: " + fitText(Body, why, 900)
	case err != nil:
		return "Couldn't save it"
	case out.Duplicate != "":
		return "Already in " + where + ": " + name
	case out.Status == "working":
		return "Still fetching it; it arrives at a later sync"
	case out.Status == "pending":
		return "Added " + name + "; converting, it arrives at a later sync"
	}
	return "Added " + name + " to " + where
}

// webMenu: the rows a looked-at page adds to its menu (LINK-02): its book
// files, its search boxes, and another address.
func (p *Pager) webMenu(a *App, def ArticleDef) []sheetItem {
	var items []sheetItem
	if n := len(def.WebFiles); n > 0 {
		var kinds []string
		seen := map[string]bool{}
		for _, f := range def.WebFiles {
			if k := formatName(f.F); !seen[k] {
				seen[k] = true
				kinds = append(kinds, k)
			}
		}
		items = append(items, sheetItem{Label: "Book files on this page", Sub: plural(n, "file") + "  ·  " + strings.Join(kinds, ", "), OnTap: func() {
			var rows []sheetItem
			for _, f := range def.WebFiles {
				f := f
				name := f.Text
				if name == "" {
					name = shortURL(f.U)
				}
				rows = append(rows, sheetItem{Label: name, Sub: formatName(f.F) + "  ·  tap to add to your library", OnTap: func() { p.saveWeb(a, f.U) }})
			}
			a.ShowModal(NewListSheet(a, "Add to library", rows))
		}})
	}
	host := hostOf(def.Web)
	for _, s := range def.WebSearches {
		s := s
		sub := s.Label
		if sub == "" {
			sub = "type what to look for"
		}
		items = append(items, sheetItem{Label: "Search " + host, Sub: sub, OnTap: func() {
			a.ShowModal(NewKeyboard(a, "Search "+host, func(q string) {
				if q == "" {
					a.Render(RefreshAuto)
					return
				}
				if u := s.searchURL(q); u != "" {
					p.peekWeb(a, u, "")
				}
			}))
		}})
		break // one box is enough; a second is nearly always the same search
	}
	items = append(items, sheetItem{Label: "Open in the browser", Sub: "the page as it looks: its search, forms and downloads work", OnTap: func() {
		a.modal = nil
		openBrowser(a, def.Web)
	}})
	items = append(items, sheetItem{Label: "Go to an address", Sub: "another site, in the browser", OnTap: func() { p.webStart(a) }})
	return items
}

// webStart: the "Web" door. Type an address, or go back to one typed before.
func (p *Pager) webStart(a *App) {
	items := []sheetItem{{Label: "Type an address", Sub: "opens in the browser: gutenberg.org, standardebooks.org…", OnTap: func() {
		a.ShowModal(NewKeyboard(a, "Web address", func(s string) {
			if s == "" {
				a.Render(RefreshAuto)
				return
			}
			u := typedAddress(s)
			if u == "" {
				Toast(a, "That isn't an address: type one like gutenberg.org")
				return
			}
			rememberAddress(u)
			openBrowser(a, u)
		}))
	}}}
	for _, u := range Dev.WebRecent {
		u := u
		items = append(items, sheetItem{Label: shortURL(u), Sub: "typed before", OnTap: func() {
			a.modal = nil
			rememberAddress(u)
			openBrowser(a, u)
		}})
	}
	a.ShowModal(NewListSheet(a, "Web", items))
}

// rememberAddress keeps the last 8 addresses typed, newest first.
func rememberAddress(u string) {
	out := []string{u}
	for _, x := range Dev.WebRecent {
		if x != u && len(out) < 8 {
			out = append(out, x)
		}
	}
	Dev.WebRecent = out
	saveDeviceSettings()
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
