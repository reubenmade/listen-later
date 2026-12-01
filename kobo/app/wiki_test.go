package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWikiFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); ua != wikiUA {
			t.Errorf("User-Agent %q", ua)
		}
		switch {
		case r.URL.Path == "/w/rest.php/v1/search/page":
			switch r.URL.Query().Get("q") {
			case "black hole":
				w.Write([]byte(`{"pages":[{"key":"Black_hole","title":"Black hole"}]}`))
			case "acdc":
				w.Write([]byte(`{"pages":[{"key":"AC/DC","title":"AC/DC"}]}`))
			default:
				w.Write([]byte(`{"pages":[]}`))
			}
		case r.URL.EscapedPath() == "/api/rest_v1/page/summary/Black_hole":
			w.Write([]byte(`{"title":"Black hole","description":"Region of spacetime","extract":"  A black hole is a region.\n"}`))
		case r.URL.EscapedPath() == "/api/rest_v1/page/summary/AC%2FDC":
			w.Write([]byte(`{"title":"AC/DC","description":"Band","extract":"A band."}`))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := wikiBase
	wikiBase = srv.URL
	defer func() { wikiBase = old }()

	s, err := fetchWikipedia("black hole")
	if err != nil || s.Title != "Black hole" || s.Description != "Region of spacetime" || s.Extract != "A black hole is a region." {
		t.Errorf("black hole: %+v %v", s, err)
	}
	if s, err := fetchWikipedia("acdc"); err != nil || s.Title != "AC/DC" {
		t.Errorf("a title with a slash: %+v %v", s, err)
	}
	if _, err := fetchWikipedia("qqqzzz"); !errors.Is(err, errWikiNone) {
		t.Errorf("no result: %v", err)
	}
}

func TestLookupable(t *testing.T) {
	for in, want := range map[string]bool{
		"word": true, "“a phrase,”": true, "one two three four five": true,
		"one two three four five six": false, "": false, "— …": false,
	} {
		if lookupable(in) != want {
			t.Errorf("lookupable(%q) != %v", in, want)
		}
	}
}
