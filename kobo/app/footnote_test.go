package main

import "testing"

func TestNoteText(t *testing.T) {
	def := &ArticleDef{Paras: []string{
		"Text.1 More.2",
		"1. A note with a lead.", "and its second paragraph",
		"2. Next note.",
		// as books converted from print leave footnotes: the number alone, the note after
		"1", "And I had come on late.",
		"4", "1 was aware (OCR's I), still the note.", "5", "The next one.",
	}}
	for to, want := range map[int]string{
		1: "A note with a lead.\nand its second paragraph",
		4: "And I had come on late.",
		6: "1 was aware (OCR's I), still the note.",
		8: "The next one.",
	} {
		if got := noteText(def, to); got != want {
			t.Errorf("noteText(%d) = %q, want %q", to, got, want)
		}
	}
}
