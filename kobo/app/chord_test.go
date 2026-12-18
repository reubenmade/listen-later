//go:build sim

package main

import "testing"

// Both page buttons together are a chord, not two presses: nothing turns,
// nothing is held up a level, and a single press afterwards still turns a page.
func TestBothButtonsIsAChordNotATurn(t *testing.T) {
	r := newInstantRig(t)
	r.p.open(r.a, articles[0])
	pg := r.p.top().Idx
	key := func(code int, press bool) { r.a.DispatchKey(KeyEvent{Code: code, Press: press}) }

	// together: nothing turns, nothing is held up a level, both releases are swallowed
	key(194, true)
	key(193, true)
	if !r.a.chording {
		t.Fatalf("both page buttons down should be a chord")
	}
	key(194, false)
	key(193, false)
	if r.a.chording {
		t.Fatalf("the chord ends when both are up")
	}
	if r.p.top().Kind != LvlArticle || r.p.top().Idx != pg {
		t.Fatalf("a chord must not turn a page (was %d, now %d)", pg, r.p.top().Idx)
	}
	if len(r.p.down) != 0 {
		t.Fatalf("the first press must be forgotten, still holding %v", r.p.down)
	}

	// and a single press still turns the page
	key(194, true)
	key(194, false)
	if r.p.top().Idx != pg+1 {
		t.Fatalf("a single press should still turn a page")
	}
}

// The chord's sync lands: one new instant opens at once, several open the
// instants page, none leaves the screen alone.
func TestChordFetchOpensOneNewInstantOrThePageForSeveral(t *testing.T) {
	r := newInstantRig(t)
	r.a.instantsFetched(SyncResult{NewInstants: []string{"new"}}, nil)
	if top := r.p.top(); top.Kind != LvlArticle || top.Art.def.ID != "new" {
		t.Fatalf("one new instant should open at once, top is %+v", top)
	}
	r.p.ascend(r.a)
	r.a.instantsFetched(SyncResult{NewInstants: []string{"new", "kept"}}, nil)
	if r.p.top().Kind != LvlInstants {
		t.Fatalf("several new instants should open the instants page, top is %v", r.p.top().Kind)
	}
	r.p.ascend(r.a)
	r.a.instantsFetched(SyncResult{}, nil)
	if r.p.top().Kind != LvlCategories {
		t.Fatalf("nothing new should leave the screen alone")
	}
}

func TestChordWithoutAServerDoesNotWait(t *testing.T) {
	r := newInstantRig(t)
	saved := Sync
	defer func() { Sync = saved }()
	Sync = SyncConfig{} // not set up: it says so and does not wait
	r.a.fetchInstants()
	if r.a.onSynced != nil {
		t.Fatalf("without a server there is nothing to wait for")
	}
}
