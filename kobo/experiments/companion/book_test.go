package main

import (
	"os"
	"strings"
	"testing"
)

func loadTestBook(t *testing.T) *Book {
	t.Helper()
	if _, err := os.Stat("assets/book.json"); err != nil {
		t.Skip("assets/book.json not built (go run ./prep <epub>)")
	}
	b, err := LoadBook("assets/book.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPageRoundTrip(t *testing.T) {
	b := loadTestBook(t)
	for _, l := range []string{"3", "43", "143", "200", "xv"} {
		p, ok := b.PageStart(l)
		if !ok {
			t.Fatalf("no page %s", l)
		}
		if got := b.PageAt(p); got != l {
			t.Errorf("PageAt(PageStart(%s)) = %s", l, got)
		}
	}
}

func TestWordRoundTrip(t *testing.T) {
	b := loadTestBook(t)
	for _, w := range []int{0, 1, 500, 40000, b.TotalWords() - 10} {
		p := b.PosAtWord(w)
		if got := b.WordAt(p); got != w {
			t.Errorf("WordAt(PosAtWord(%d)) = %d (pos %+v)", w, got, p)
		}
	}
}

func TestChapterOpens(t *testing.T) {
	b := loadTestBook(t)
	c := b.ChapterOf(b.Chapters[2].First + 3)
	if c.N != 2 || !strings.Contains(c.Title, "Pig-Iron") {
		t.Errorf("chapter = %+v", c)
	}
}
