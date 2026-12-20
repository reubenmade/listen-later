//go:build sim

package main

import (
	"math"
	"strings"
	"testing"
)

// The showcase document (docs/examples/reactive-popcorn.json, made into
// testdata/ by tools/reactive_testdata.py from the server's own code) must
// parse, lay out, paginate with its three pictures, and compute what the
// server's expression engine computes.
func TestRxPopcornShowcaseParsesRendersAndPaginates(t *testing.T) {
	r := newRxRigFor(t, "popcorn", rxPopcornID)
	doc := r.art.def.Reactive
	if got := len(doc.Spec.Blocks); got != 24 {
		t.Fatalf("%d blocks, want 24", got)
	}
	if len(r.art.pages) < 5 {
		t.Fatalf("only %d pages: the document did not paginate", len(r.art.pages))
	}
	// the pressure expression that used to be refused as "nested too deeply"
	if p := doc.Env["pressure"]; math.Abs(p-10.1279) > 0.001 {
		t.Errorf("pressure at 180C = %v, want 10.128", p)
	}
	seen, pics := map[int]bool{}, 0
	for i := range r.art.pages {
		r.goTo(i)
		for _, w := range r.art.pages[i].words {
			seen[w.Para] = true
		}
		if i == 0 && len(r.art.rxv.hits) == 0 {
			t.Error("page 1 has nothing to touch")
		}
	}
	for i, b := range doc.Spec.Blocks {
		if b.T == "image" {
			pics++
		}
		if (b.T == "heading" || b.T == "prose") && !seen[i] {
			t.Errorf("block %d (%s) is on no page", i, b.T)
		}
	}
	if pics != 3 {
		t.Errorf("%d image blocks, want 3", pics)
	}
	// scrubbing temperature moves pressure
	before := doc.Env["pressure"]
	doc.setNum("temp", 150)
	if after := doc.Env["pressure"]; !(after < before) || math.IsNaN(after) {
		t.Errorf("pressure %v at 150C should be below %v at 180C", after, before)
	}
	if !strings.Contains(r.art.def.Title, "popcorn") {
		t.Errorf("title %q", r.art.def.Title)
	}
}
