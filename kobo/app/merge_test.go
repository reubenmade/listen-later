package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergeHighlightsFollowsServer(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0755)
	s := &Store{dir: dir, Progress: map[string]*Progress{}}
	s.Highlights = []Highlight{
		{ID: "a", Article: "d", Start: 1, End: 2, Color: "yellow"},
		{ID: "b", Article: "d", Start: 5, End: 6},
		{ID: "c", Article: "d", Start: 9, End: 9},
		{ID: "e", Article: "d", Start: 20, End: 21},
	}
	// c has an edit waiting to be sent; e was removed on the web
	os.WriteFile(filepath.Join(dir, "queue", "1-update-c.json"), []byte("{}"), 0644)
	remote := []Highlight{
		{ID: "a", Article: "d", Start: 1, End: 2, Color: "blue", Note: &Note{Type: "text", Text: "from the web"}},
		{ID: "b", Article: "d", Start: 5, End: 6},
		{ID: "c", Article: "d", Start: 9, End: 9, Color: "pink"},
		{ID: "n", Article: "d", Start: 30, End: 31},
	}
	// an incomplete list never removes anything
	if n := s.MergeHighlights(remote, false); n != 2 || len(s.Highlights) != 5 {
		t.Fatalf("incomplete: changed %d, have %d", n, len(s.Highlights))
	}
	by := map[string]Highlight{}
	for _, h := range s.Highlights {
		by[h.ID] = h
	}
	if by["a"].Color != "blue" || by["a"].Note == nil {
		t.Errorf("a not adopted: %+v", by["a"])
	}
	if by["c"].Color != "" {
		t.Errorf("c has a pending edit and must be left alone")
	}
	if n := s.MergeHighlights(remote, true); n != 1 || len(s.Highlights) != 4 {
		t.Fatalf("complete: changed %d, have %d", n, len(s.Highlights))
	}
	for _, h := range s.Highlights {
		if h.ID == "e" {
			t.Errorf("e was removed on the server and should be gone")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "highlights-removed.json")); err != nil {
		t.Errorf("removed highlights should be kept aside: %v", err)
	}
	if n := s.MergeHighlights(remote, true); n != 0 {
		t.Errorf("a second merge should change nothing, changed %d", n)
	}
}

func TestRestoreArchived(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "queue"), 0755)
	s := &Store{dir: dir, Progress: map[string]*Progress{"x": {Archived: true}, "y": {Archived: true}}}
	os.WriteFile(filepath.Join(dir, "queue", "1-archive-y.json"), []byte("{}"), 0644)
	s.Restore([]string{"x", "y"})
	if s.Progress["x"].Archived || !s.Progress["y"].Archived {
		t.Errorf("x should be restored, y (archive not yet sent) should stay: %+v %+v", s.Progress["x"], s.Progress["y"])
	}
}
