//go:build sim

package main

import (
	"testing"
	"time"
)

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

// ---- the wake window (chord.go: THE WAKE WINDOW) ----

func wakeRig(t *testing.T) (*instantRig, func(int, bool)) {
	r := newInstantRig(t)
	r.p.open(r.a, articles[0])
	saved := Sync
	t.Cleanup(func() { Sync = saved })
	Sync = SyncConfig{} // the chord only toasts "not set up": no network in a test
	return r, func(code int, press bool) { r.a.DispatchKey(KeyEvent{Code: code, Press: press}) }
}

func assertNoTurn(t *testing.T, r *instantRig, pg int) {
	t.Helper()
	if r.p.top().Kind != LvlArticle || r.p.top().Idx != pg {
		t.Fatalf("must not turn a page (was %d, now %d)", pg, r.p.top().Idx)
	}
	if len(r.p.down) != 0 {
		t.Fatalf("no press may be left held, got %v", r.p.down)
	}
}

// The kernel says the waking button is still down: the other, tapped, is the
// chord, whichever is let go first.
func TestWakeHoldOneTapOtherIsAChord(t *testing.T) {
	for _, tapFirst := range []bool{true, false} {
		r, key := wakeRig(t)
		pg := r.p.top().Idx
		r.a.Woke([]int{193})
		// 700 ms after the wake: longer than longPress would allow awake
		r.a.wakeAt = r.a.wakeAt.Add(-700 * time.Millisecond)
		r.a.held[193] = r.a.wakeAt
		key(194, true)
		if !r.a.chording {
			t.Fatalf("tapFirst=%v: hold + tap in the window should be a chord", tapFirst)
		}
		if tapFirst {
			key(194, false)
			key(193, false)
		} else {
			key(193, false)
			key(194, false)
		}
		if r.a.chording {
			t.Fatalf("tapFirst=%v: chord should end when both are up", tapFirst)
		}
		assertNoTurn(t, r, pg)
	}
}

// The kernel saw nothing down; the first button's press was drained and only
// its release arrives: the orphan release, with the other down, is the chord.
func TestWakeOrphanReleaseWhileOtherDownIsAChord(t *testing.T) {
	r, key := wakeRig(t)
	pg := r.p.top().Idx
	r.a.Woke(nil)
	key(194, true)
	if r.a.chording {
		t.Fatalf("one press alone is not yet a chord")
	}
	key(193, false) // orphan
	if !r.a.chording {
		t.Fatalf("an orphan release with the other button down is a chord")
	}
	key(194, false)
	if r.a.chording {
		t.Fatalf("chord ends when both are up")
	}
	assertNoTurn(t, r, pg)
}

// A plain wake by one button, then ordinary pressing, is not a chord.
func TestWakeByOneButtonIsNotAChord(t *testing.T) {
	r, key := wakeRig(t)
	pg := r.p.top().Idx
	r.a.Woke(nil)
	key(193, false) // orphan release alone: nothing
	if r.a.chording {
		t.Fatalf("an orphan release alone is not a chord")
	}
	key(194, true) // the other, after the first was let go
	key(194, false)
	if r.a.chording || r.p.top().Idx != pg+1 {
		t.Fatalf("a later single press should turn the page (chording=%v idx=%d)", r.a.chording, r.p.top().Idx)
	}
	// woken by power or the cover (nothing down): a single press is a single press
	r.a.Woke(nil)
	key(193, true)
	key(193, false)
	if r.a.chording || r.p.top().Idx != pg {
		t.Fatalf("single press after a wake should turn back (idx=%d)", r.p.top().Idx)
	}
}

// Outside the window the wake rules are off: the awake code, longPress and all.
func TestWakeWindowEnds(t *testing.T) {
	r, key := wakeRig(t)
	pg := r.p.top().Idx
	r.a.Woke([]int{193})
	r.a.wakeAt = r.a.wakeAt.Add(-wakeWindow - time.Second) // the window has closed
	r.a.held[193] = r.a.wakeAt
	key(194, true)
	if r.a.chording {
		t.Fatalf("a seeded hold must not chord after the window")
	}
	key(194, false)
	if r.p.top().Idx != pg+1 {
		t.Fatalf("a single press after the window turns the page")
	}
	r.a.Woke(nil)
	r.a.wakeAt = r.a.wakeAt.Add(-wakeWindow - time.Second)
	r.a.held[194] = wallNow()
	key(193, false) // orphan, late
	if r.a.chording {
		t.Fatalf("an orphan release must not chord after the window")
	}
}

// Never woken (the awake path): no wake state, and the awake rules are as they were.
func TestAwakeNeverUsesWakeRules(t *testing.T) {
	r, key := wakeRig(t)
	key(194, true)
	key(193, false) // an orphan awake is nothing
	if r.a.chording {
		t.Fatalf("awake, an orphan release is not a chord")
	}
	key(194, false)
	key(194, true)
	r.a.held[194] = r.a.held[194].Add(-longPress - 50*time.Millisecond)
	key(193, true) // the first held past longPress: awake, not half a chord
	if r.a.chording {
		t.Fatalf("awake, a hold past longPress is not half a chord")
	}
}
