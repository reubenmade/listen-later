//go:build sim

package main

import "testing"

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
