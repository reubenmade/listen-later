package main

import (
	"log"
	"time"
)

// The both-buttons chord (instants.go has the page it ends on).
//
// Both page buttons together fetch what is waiting. App.DispatchKey spots the
// chord (chordKey), the pager forgets the half-made single presses
// (CancelKeys), and fetchInstants syncs now — past the 30-minute guard the
// wake-time sync keeps (autoSyncEvery in wifipolicy.go) — with a "fetching"
// toast. When the sync lands, one new instant opens at once; several open the
// instants page; none says so.
//
// Awake, the app owns both buttons exclusively (FIELD-NOTES §2) and sees
// every edge: that path is hardware-proven (2026-12-19) and is not touched.
//
// THE WAKE WINDOW. Hardware verdict: a chord from sleep fails because one
// button wakes the device and the wake swallows its press. Read from the
// resume path (the device was unreachable when this was written, so this is
// the code's account, not an observation; the "keys: wake+" log lines are
// there to confirm it):
//   - the page button that wakes the device is a gpio-keys wake source; its
//     press is queued on resume and the kit's drainInput() (app_linux.go,
//     after the repaint) discards every queued key. The app never sees that
//     button as held, so the second button's press reads as a single press.
//   - the first button's release usually arrives after the drain (the repaint
//     is fast, a finger is slow): a release with no press before it, an orphan.
//
// So for wakeWindow after a person's wake, and only then, two rules stand in
// for the lost press:
//  1. Woke(held): the kit asks the kernel (EVIOCGKEY) which page buttons are
//     down as the wake completes; they count as held since the wake. The
//     other button pressed while one is still down is the chord — the awake
//     chord, except that the longPress limit does not apply (no hold was ever
//     timed for a press nobody saw; the window bounds it instead). This
//     catches "hold one, tap the other" on the tap's press, whatever order
//     they are let go in.
//  2. If the kernel said nothing was down, the orphan release does the job:
//     a page button released that was never seen pressed, while the other is
//     down, completes the chord then (orphanChord).
//
// A plain wake by a page button, power or the cover is unaffected: an orphan
// release alone does nothing and a later single press is a page turn.
// Outside the window every path is the awake code.
//
// wakeWindow is 4 s: the repaint takes ~0.5 s and a person lands the second
// finger within a second or two of the first; any longer and a held button
// plus a deliberate press is no accident, but 4 s is short enough that
// reading on after a wake never meets it.
const wakeWindow = 4 * time.Second

// Woke is called by the device runner when a person's wake has completed.
// held: the page buttons the kernel reports down right now.
func (a *App) Woke(held []int) {
	a.wakeAt = wallNow()
	a.held, a.chording = map[int]time.Time{}, false
	a.wakeSeeded = map[int]bool{}
	for _, c := range held {
		if pageKeyDir(c) != 0 {
			a.held[c] = a.wakeAt
			a.wakeSeeded[c] = true
		}
	}
	log.Printf("keys: woke, page buttons down per kernel: %v", held)
}

// inWake: a person's wake finished less than wakeWindow ago.
func (a *App) inWake() bool {
	return !a.wakeAt.IsZero() && wallNow().Sub(a.wakeAt) < wakeWindow
}

// pageKeyDir: -1 for a "previous" page button, +1 for "next", 0 for any other key.
func pageKeyDir(code int) int {
	switch code {
	case 193, 104:
		return -1
	case 194, 109:
		return 1
	}
	return 0
}

// chordKey tracks the page buttons. It returns true when it consumed the
// event: the press that completed a chord, and every edge until both buttons
// are up again.
func (a *App) chordKey(e KeyEvent) bool {
	dir := pageKeyDir(e.Code)
	if dir == 0 {
		return false
	}
	if a.held == nil {
		a.held = map[int]time.Time{}
	}
	if a.inWake() {
		log.Printf("keys: wake+%dms code=%d press=%v", wallNow().Sub(a.wakeAt).Milliseconds(), e.Code, e.Press)
	}
	if !e.Press {
		if a.orphanChord(e) {
			return true
		}
		delete(a.held, e.Code)
		delete(a.wakeSeeded, e.Code)
		if a.chording {
			if len(a.held) == 0 {
				a.chording = false
			}
			return true // the release of a chord is not a page turn
		}
		return false
	}
	now := wallNow()
	if a.chording {
		a.held[e.Code] = now
		return true
	}
	// the other button still down, and not for so long that its hold has already acted (longPress)
	for code, at := range a.held {
		if pageKeyDir(code) == -dir && (now.Sub(at) < longPress || (a.wakeSeeded[code] && a.inWake())) {
			a.held[e.Code] = now
			a.startChord()
			return true
		}
	}
	delete(a.wakeSeeded, e.Code) // pressed again: no longer the wake's press
	a.held[e.Code] = now
	return false
}

// startChord: both page buttons are down together.
func (a *App) startChord() {
	a.chording = true
	log.Printf("keys: both page buttons — chord")
	if k, ok := a.top().(interface{ CancelKeys() }); ok {
		k.CancelKeys() // the first press must not turn a page, or hold up a level, when it is let go
	}
	if a.modal == nil {
		a.fetchInstants()
	}
}

// orphanChord: in the wake window, a page button released that was never seen
// pressed (its press woke the device and was drained) while the other is
// down. Reports whether it completed a chord, consuming the release.
func (a *App) orphanChord(e KeyEvent) bool {
	if a.chording || !a.inWake() {
		return false
	}
	if _, seen := a.held[e.Code]; seen {
		return false
	}
	dir := pageKeyDir(e.Code)
	for code := range a.held {
		if pageKeyDir(code) == -dir {
			a.startChord()
			return true
		}
	}
	return false
}

// fetchInstants syncs now and shows what arrives.
func (a *App) fetchInstants() {
	if !Sync.Enabled() {
		Toast(a, "Sync isn't set up yet (no server token on this device)")
		return
	}
	a.onSynced = a.instantsFetched
	Toast(a, "Fetching instants…")
	a.StartSync(false)
}

// instantsFetched runs on the UI thread when the chord's sync has finished.
func (a *App) instantsFetched(res SyncResult, err error) {
	if err != nil {
		Toast(a, "Couldn't fetch — "+fitText(Body, err.Error(), a.W-360))
		return
	}
	var fresh []string // arrived now, and readable: newest first
	for _, id := range res.NewInstants {
		if instantByID(id) != nil {
			fresh = append(fresh, id)
		}
	}
	switch {
	case a.modal != nil:
		Toast(a, plural(len(fresh), "new instant")+" waiting")
	case len(fresh) == 1 && a.OnInstant != nil:
		a.OnInstant(fresh[0])
	case len(fresh) > 1 && a.OnInstants != nil:
		a.OnInstants()
	default:
		Toast(a, "Nothing new")
	}
}
