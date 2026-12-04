//go:build sim

package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A link's words are the words its character range touches.
func TestHrefOfFindsTheLinkedWords(t *testing.T) {
	text := "Hello big world, and more here."
	links := []libLink{{S: 6, N: 9, U: "https://a.example/x"}, {S: 21, N: 4, U: "https://b.example/y"}}
	spans := wordSpans(text)
	var got []int
	for i := range spans {
		got = append(got, hrefOf(links, spans, i))
	}
	want := []int{0, 1, 1, 0, 2, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("word %d: got %v, want %v", i, got, want)
		}
	}
}

// A looked-at page becomes a document that is not in the library, keeps its
// links, and has no figures.
func TestWebDefKeepsLinksAndDropsFigures(t *testing.T) {
	pg := webPage{Kind: "page", Title: "T", Source: "b.example", SourceURL: "https://b.example/p", Blocks: []libBlock{
		{T: "p", Text: "one two", Links: []libLink{{S: 0, N: 3, U: "https://c.example"}}},
		{T: "img"},
		{T: "p", Text: "three"},
	}}
	d := webDef(pg, "https://x")
	if d.Web != "https://b.example/p" || len(d.Paras) != 2 || d.Hrefs[0][0].U != "https://c.example" {
		t.Fatalf("bad def: %+v", d)
	}
	if webID(d.Web) == webID("https://other") {
		t.Fatalf("ids should differ")
	}
}

// LINK-02: book files are known by their address, generically.
func TestBookFormatFromTheAddress(t *testing.T) {
	cases := map[string]string{
		"https://www.gutenberg.org/ebooks/1342.epub3.images":                  "epub",
		"https://www.gutenberg.org/ebooks/1342.kf8.images":                    "azw3",
		"https://www.gutenberg.org/ebooks/1342.kindle.images":                 "mobi",
		"https://standardebooks.org/a/downloads/b.kepub.epub?source=download": "epub",
		"https://archive.org/download/x/x.pdf":                                "pdf",
		"https://example.org/books.html":                                      "",
		"https://example.org/epub":                                            "",
	}
	for u, want := range cases {
		if got := bookFormat(u); got != want {
			t.Errorf("%s: got %q, want %q", u, got, want)
		}
	}
}

func TestSearchBoxAndTypedAddresses(t *testing.T) {
	s := webSearch{Action: "https://www.gutenberg.org/ebooks/search/", Field: "query", Hidden: map[string]string{"lang": "en"}}
	if got := s.searchURL("jane austen"); got != "https://www.gutenberg.org/ebooks/search/?lang=en&query=jane+austen" {
		t.Fatalf("search url: %s", got)
	}
	for in, want := range map[string]string{
		"gutenberg.org":              "https://gutenberg.org",
		" http://a.org/x ":           "http://a.org/x",
		"jane austen":                "",
		"localhost":                  "",
		"https://standardebooks.org": "https://standardebooks.org",
	} {
		if got := typedAddress(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	Dev.WebRecent = nil
	for _, u := range []string{"https://a.org", "https://b.org", "https://a.org"} {
		rememberAddress(u)
	}
	if len(Dev.WebRecent) != 2 || Dev.WebRecent[0] != "https://a.org" {
		t.Fatalf("recent: %v", Dev.WebRecent)
	}
}

func TestSavedText(t *testing.T) {
	if got := savedText(webSaved{Title: "Pride and Prejudice", Kind: "book", Status: "ready"}, nil, true); got != "Added “Pride and Prejudice” to your library" {
		t.Fatal(got)
	}
	if got := savedText(webSaved{Status: "working"}, nil, true); !strings.Contains(got, "later sync") {
		t.Fatal(got)
	}
	err := fmt.Errorf(`POST /api/kobo/save-url: HTTP 400: {"error": "DjVu files are scanned pictures"}`)
	if got := savedText(webSaved{}, err, true); got != "Couldn't add it: DjVu files are scanned pictures" {
		t.Fatal(got)
	}
}

// From the desk: a page looked at carries its book files and search box into
// its menu; a tap on a book link offers it; adding it goes to the server.
func TestBrowsingToABookAndAddingIt(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	d := NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680)
	store := OpenStore(filepath.Join(dir, "data"))
	a := NewApp(d, store)
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)

	pg := webPage{Kind: "page", Title: "Pride and Prejudice", Source: "gutenberg.org", SourceURL: "https://www.gutenberg.org/ebooks/1342",
		Blocks:   []libBlock{{T: "p", Text: "Download EPUB3 here", Links: []libLink{{S: 9, N: 5, U: "https://www.gutenberg.org/ebooks/1342.epub3.images", F: "epub"}}}},
		Files:    []webFile{{U: "https://www.gutenberg.org/ebooks/1342.epub3.images", F: "epub", Text: "EPUB3"}},
		Searches: []webSearch{{Action: "https://www.gutenberg.org/ebooks/search/", Field: "query"}}}
	depth := len(p.levels)
	p.showWeb(a, pg, pg.SourceURL, "")
	top := p.top()
	if len(p.levels) != depth+1 || top.Kind != LvlArticle || !top.Peek || len(top.Art.def.WebFiles) != 1 {
		t.Fatalf("the page should be looked at from the desk: %+v", top)
	}
	if got := p.peekFrom(); got != "where you were" {
		t.Fatalf("back label: %q", got)
	}
	menu := p.webMenu(a, top.Art.def)
	if menu[0].Label != "Book files on this page" || menu[1].Label != "Search gutenberg.org" || menu[2].Label != "Open in the browser" || menu[3].Label != "Go to an address" {
		t.Fatalf("menu: %+v", menu)
	}

	// tap the link: offered at once, nothing fetched
	peeked := false
	oldPeek, oldSave := webPeek, webSave
	defer func() { webPeek, webSave = oldPeek, oldSave }()
	webPeek = func(u string) (webPage, error) { peeked = true; return webPage{}, nil }
	var saved []string
	webSave = func(u string) (webSaved, error) {
		saved = append(saved, u)
		return webSaved{Title: "Pride and Prejudice", Kind: "book", Status: "working"}, nil
	}
	a.OnLink(pg.Blocks[0].Links[0], "EPUB3")
	sh, ok := a.modal.(*ListSheet)
	if peeked || !ok || sh.items[0].Label != "Add to library" || !strings.HasPrefix(sh.items[0].Sub, "EPUB") {
		t.Fatalf("expected the offer, got %+v (peeked %v)", a.modal, peeked)
	}
	sh.items[0].OnTap()
	for i := 0; i < 100 && len(saved) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	a.DrainAsync()
	if len(saved) != 1 || saved[0] != pg.Files[0].U || a.modal != nil {
		t.Fatalf("saved %v, modal %v", saved, a.modal)
	}
}

// A page looked at offers nothing that would only make sense in the library.
func TestWebPageMenuHasNoFinishOrArchive(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	a := NewApp(NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680), OpenStore(filepath.Join(dir, "data")))
	p := NewPager()
	a.stack = append(a.stack, p)
	a.Render(RefreshFull)
	p.showWeb(a, webPage{Kind: "page", Title: "T", SourceURL: "https://a.org/p", Blocks: []libBlock{{T: "p", Text: "words"}}}, "https://a.org/p", "")
	p.docMenu(a)
	for _, it := range a.modal.(*ListSheet).items {
		if it.Label == "Archive" || it.Label == "Mark as finished" {
			t.Fatalf("menu has %q", it.Label)
		}
	}
}

// LINK-03: the browser shows the server's picture, sends taps in page
// coordinates, opens the keyboard on a field and offers a download.
func TestBrowserTapTypeAndOffer(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	a := NewApp(NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680), OpenStore(filepath.Join(dir, "data")))
	a.stack = append(a.stack, NewPager())
	oldS, oldC, oldA := Sync, browseCall, browseAdd
	defer func() { Sync, browseCall, browseAdd = oldS, oldC, oldA }()
	Sync.Server, Sync.Token = "https://x", "t"

	var img bytes.Buffer
	png.Encode(&img, image.NewGray(image.Rect(0, 0, 1264, 1528)))
	pic := base64.StdEncoding.EncodeToString(img.Bytes())
	var calls []string
	var bodies []map[string]any
	browseCall = func(action string, body map[string]any) (browserState, error) {
		calls = append(calls, action)
		bodies = append(bodies, body)
		st := browserState{URL: "https://books.example/", Title: "Books", PNG: pic}
		switch action {
		case "tap":
			if len(calls) == 2 {
				st.Focus = &struct {
					Value string `json:"value"`
					Type  string `json:"type"`
					Label string `json:"label"`
				}{Label: "Search"}
			} else {
				st.Offer = &struct {
					URL      string `json:"url"`
					Filename string `json:"filename"`
					Format   string `json:"format"`
					Readable bool   `json:"readable"`
					Why      string `json:"why"`
				}{URL: "https://books.example/emma.epub", Filename: "emma.epub", Format: "epub", Readable: true}
			}
		}
		return st, nil
	}
	added := 0
	browseAdd = func() (webSaved, error) {
		added++
		return webSaved{Title: "Emma", Kind: "book", Status: "working"}, nil
	}
	settle := func() {
		for i := 0; i < 50; i++ {
			time.Sleep(5 * time.Millisecond)
			a.DrainAsync()
		}
	}

	openBrowser(a, "https://books.example/")
	settle()
	b, ok := a.top().(*Browser)
	if !ok || b.img == nil || calls[0] != "open" {
		t.Fatalf("browser not open: %v %v", ok, calls)
	}
	v := b.view(a)
	if bodies[0]["w"] != v.Dx() || bodies[0]["h"] != v.Dy() {
		t.Fatalf("size sent: %v", bodies[0])
	}
	tap := func(x, y int) {
		b.Touch(a, Touch{Kind: TouchDown, X: x, Y: y})
		b.Touch(a, Touch{Kind: TouchUp, X: x, Y: y})
		settle()
	}
	tap(300, v.Min.Y+50)
	if calls[1] != "tap" || bodies[1]["x"] != 300 || bodies[1]["y"] != 50 {
		t.Fatalf("tap: %v %v", calls, bodies[1])
	}
	k, ok := a.modal.(*Keyboard)
	if !ok {
		t.Fatalf("expected the keyboard, got %T", a.modal)
	}
	k.Text = "emma"
	k.finish(a, true)
	settle()
	if calls[2] != "type" || bodies[2]["text"] != "emma" || bodies[2]["submit"] != true {
		t.Fatalf("type: %v %v", calls, bodies[2])
	}
	tap(300, v.Min.Y+50)
	sh, ok := a.modal.(*ListSheet)
	if !ok || sh.items[0].Label != "Add to library" {
		t.Fatalf("expected the offer, got %T", a.modal)
	}
	sh.items[0].OnTap()
	settle()
	if added != 1 {
		t.Fatalf("not added")
	}
}
