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
// UNVERIFIED ON HARDWARE: that both buttons' presses reach the app when the
// device is asleep (a chord from sleep), and how close together the two
// presses arrive. Awake, the app owns both buttons exclusively
// (FIELD-NOTES §2) and sees every edge. If a wake swallows the first press,
// the second reads as a single press: nothing here breaks, the chord just
// does not fire.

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
	if !e.Press {
		delete(a.held, e.Code)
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
		if pageKeyDir(code) == -dir && now.Sub(at) < longPress {
			a.held[e.Code] = now
			a.chording = true
			log.Printf("keys: both page buttons — chord")
			if k, ok := a.top().(interface{ CancelKeys() }); ok {
				k.CancelKeys() // the first press must not turn a page, or hold up a level, when it is let go
			}
			if a.modal == nil {
				a.fetchInstants()
			}
			return true
		}
	}
	a.held[e.Code] = now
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
