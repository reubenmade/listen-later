package main

import "testing"

func TestRowAtPairsStacksAndKeepsLongCardsWhole(t *testing.T) {
	// card 0 is tall at half width; 1 and 2 are short: 1 sits beside 0 and 2
	// is stacked under 1, because the pair still ends no lower than card 0
	sz := map[int]cardSize{0: {250, 400}, 1: {100, 150}, 2: {100, 150}, 3: {300, 0}}
	row, used := rowAt([]int{0, 1, 2, 3}, 0, sz)
	if row.Full != -1 || len(row.Left) != 1 || len(row.Right) != 2 || row.H != 400 || len(used) != 3 {
		t.Fatalf("want 0 | 1 over 2, got %+v used %v", row, used)
	}
	// a card that must be full width is never paired
	if row, _ := rowAt([]int{3, 1}, 0, sz); row.Full != 3 {
		t.Fatalf("a full-width card was paired: %+v", row)
	}
	// side by side only when that takes less room than one above the other
	sz = map[int]cardSize{0: {100, 400}, 1: {100, 150}}
	if row, _ := rowAt([]int{0, 1}, 0, sz); row.Full != 0 {
		t.Fatalf("a pair taller than the two stacked was made: %+v", row)
	}
	// the partner may come from a little further down the order
	sz = map[int]cardSize{0: {250, 300}, 1: {300, 0}, 2: {200, 300}}
	if row, used := rowAt([]int{0, 1, 2}, 0, sz); row.Full != -1 || row.Right[0] != 2 || len(used) != 2 {
		t.Fatalf("want 0 | 2 with 1 left for later, got %+v", row)
	}
	if got := without([]int{5, 6, 7, 8}, []int{6, 8}); len(got) != 2 || got[0] != 5 || got[1] != 7 {
		t.Fatalf("without: %v", got)
	}
}
