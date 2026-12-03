package main

import (
	"strings"
	"testing"
)

func TestBionicSplit(t *testing.T) {
	show := func(w string) string {
		var b strings.Builder
		for _, s := range bionicSplit(w) {
			if s.Bold {
				b.WriteString("[" + s.S + "]")
			} else {
				b.WriteString(s.S)
			}
		}
		return b.String()
	}
	for in, want := range map[string]string{
		"a":           "[a]",
		"the":         "[t]he",
		"read":        "[re]ad",
		"reading":     "[rea]ding",
		"fixation":    "[fixa]tion",
		"“Bionic,”":   "“[Bio]nic,”",
		"century-old": "[cen]tury-[o]ld",
		"don't":       "[do]n't",
		"1984.":       "[19]84.",
		"—":           "—",
		"Māori":       "[Mā]ori",
	} {
		if got := show(in); got != want {
			t.Errorf("%q: got %s, want %s", in, got, want)
		}
		// the text itself is never changed
		var joined strings.Builder
		for _, s := range bionicSplit(in) {
			joined.WriteString(s.S)
		}
		if joined.String() != in {
			t.Errorf("%q: segments join to %q", in, joined.String())
		}
	}
}
