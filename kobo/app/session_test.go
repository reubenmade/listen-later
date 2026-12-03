//go:build sim

package main

import (
	"testing"
	"time"
)

// sessionBook is a document of n pages of per words each, one paragraph to a
// page, without the app around it.
func sessionBook(n, per int) *Article {
	a := &Article{}
	for p := 0; p < n; p++ {
		var w []pageWord
		for i := 0; i < per; i++ {
			w = append(w, pageWord{Idx: p*per + i, Para: p})
		}
		a.pages = append(a.pages, page{words: w})
	}
	return a
}

// A minute on page 10, a jump through the contents to page 2000 and a minute
// there is two pages read, not the 1,990 pages between them. This is the
// 137,000-words-in-95-seconds bug.
func TestSessionContentsJumpCountsOnlyPagesRead(t *testing.T) {
	a := sessionBook(3000, 250)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := newSession(a, 10, t0)
	s.step(t0.Add(60*time.Second), 2000)  // the contents jump
	s.step(t0.Add(120*time.Second), 2000) // session end
	pages, words, lo, hi := s.tally()
	if pages != 2 || words != 500 {
		t.Fatalf("got %d pages, %d words; want 2 pages, 500 words", pages, words)
	}
	if lo != 10 || hi != 2000 {
		t.Errorf("blocks %d..%d, want 10..2000", lo, hi)
	}
}

// Flicking through pages a second at a time reads none of them; the page you
// settle on is read.
func TestSessionFlickedPagesAreNotRead(t *testing.T) {
	a := sessionBook(100, 300)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := newSession(a, 0, t0)
	now := t0
	for pg := 1; pg <= 20; pg++ {
		now = now.Add(time.Second)
		s.step(now, pg)
	}
	now = now.Add(90 * time.Second)
	s.step(now, 20)
	pages, words, lo, hi := s.tally()
	if pages != 1 || words != 300 || lo != 20 || hi != 20 {
		t.Fatalf("got %d pages, %d words, blocks %d..%d; want 1, 300, 20..20", pages, words, lo, hi)
	}
}

// Steady reading counts every page once; going back a page to reread it does
// not count it twice.
func TestSessionSteadyReadingAndRereading(t *testing.T) {
	a := sessionBook(50, 280)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := newSession(a, 5, t0)
	now := t0
	for _, pg := range []int{6, 7, 6, 7, 8, 9} {
		now = now.Add(70 * time.Second)
		s.step(now, pg)
	}
	now = now.Add(70 * time.Second)
	s.step(now, 9)
	pages, words, _, _ := s.tally()
	if pages != 5 || words != 5*280 {
		t.Fatalf("got %d pages, %d words; want 5 pages, %d words", pages, words, 5*280)
	}
}

// Time on a page adds up across visits: two short looks that together are
// long enough make it read.
func TestSessionDwellAddsAcrossVisits(t *testing.T) {
	a := sessionBook(10, 300) // 300 words needs 18 s at 1,000 wpm
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := newSession(a, 3, t0)
	s.step(t0.Add(10*time.Second), 4)
	s.step(t0.Add(11*time.Second), 3)
	s.step(t0.Add(21*time.Second), 4)
	if pages, _, _, _ := s.tally(); pages != 1 {
		t.Fatalf("got %d pages read, want 1 (page 3, 20 s over two visits)", pages)
	}
}

// Putting the device down on a page credits at most idleCap to it, and a
// repagination mid-session keeps what the earlier pages held.
func TestSessionIdleCapAndRelayout(t *testing.T) {
	a := sessionBook(10, 300)
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := newSession(a, 0, t0)
	s.step(t0.Add(time.Hour), 1)
	if s.active != idleCap {
		t.Fatalf("active %v, want %v", s.active, idleCap)
	}
	s.art = sessionBook(5, 600) // bigger margins, fewer pages
	s.step(t0.Add(time.Hour+time.Minute), 1)
	pages, words, _, _ := s.tally()
	if pages != 2 || words != 600 {
		t.Fatalf("got %d pages, %d words; want 2 pages, 600 words (page 0 and old page 1 as shown)", pages, words)
	}
}

func TestReadDwell(t *testing.T) {
	if d := readDwell(0); d != readMinDwell {
		t.Errorf("empty page: %v", d)
	}
	if d := readDwell(250); d != 15*time.Second {
		t.Errorf("250 words: %v, want 15s", d)
	}
}
