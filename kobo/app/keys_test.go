package main

import "testing"

func TestSentenceEnd(t *testing.T) {
	for tail, want := range map[string]bool{"hello ": true, "hello. ": false, "": false, " ": false, "end) ": true, "a  ": false} {
		if sentenceEnd(tail) != want {
			t.Errorf("sentenceEnd(%q) != %v", tail, want)
		}
	}
}

func TestContractionsOffered(t *testing.T) {
	swipeInit()
	found := false
	for _, sw := range swipeByFirst['h'] {
		if sw.w == "hes" && sw.shown() == "he's" {
			found = true
		}
	}
	if !found {
		t.Error("he's is not swipeable")
	}
}
