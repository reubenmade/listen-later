//go:build sim

package main

import (
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Simulator: every variant's scenario against a PNG display, with a fake
// clock so a 40-minute reading session takes no time.
//
//	go build -tags sim -o build/companion-sim . && ./build/companion-sim simout [variant]

func main() {
	out := "simout"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	only := ""
	if len(os.Args) > 2 {
		only = os.Args[2]
	}
	os.RemoveAll(out)
	initType()
	book, err := LoadBook("assets/book.json")
	if err != nil {
		log.Fatal(err)
	}
	disp := kit.NewSimDisplay(out, ScreenW, ScreenH)
	h := &Harness{t: time.Date(2026, 12, 3, 20, 30, 0, 0, time.Local)}
	now = h.Clock

	fresh := func(name string) *App {
		dir := filepath.Join(out, "state-"+name)
		os.RemoveAll(dir)
		st := OpenStore(dir)
		// a reader a few chapters in, with some history to learn pace from
		p, _ := book.PageStart("40")
		st.S.Pos = p
		st.S.PosSure = true
		start := h.t.Add(-48 * time.Hour)
		from, _ := book.PageStart("29")
		st.S.Sessions = []Session{{Start: start, End: start.Add(42 * time.Minute), From: from, To: p, Sure: true, Variant: "seed"}}
		a := NewApp(disp.Canvas(), disp.Refresh, book, st)
		a.Ev = OpenEvents(dir)
		st.S.Calibrated = true
		h.A = a
		return a
	}
	h.Snap = disp.Snap

	a := fresh("launcher")
	a.Redraw(kit.RefreshFull)
	h.Snap("launcher")
	a.Push(Calibrate(a, func() {}))
	h.Snap("calibrate")
	for _, pg := range []string{"ix", "1"} { // chapter openers: the tightest fits
		m := NewMirror(a, pg)
		m.Banner = "Probably p." + pg
		a.Reset(m)
		h.Snap("mirror-" + pg)
	}

	for _, v := range variants {
		if only != "" && v.ID != only {
			continue
		}
		if v.Sim == nil {
			continue
		}
		a := fresh(v.ID)
		a.Variant = v.ID
		a.Push(v.Open(a))
		prefix := v.ID
		h.Snap = func(name string) { disp.Snap(prefix + "-" + name) }
		v.Sim(h)
		h.Snap = disp.Snap
	}
	log.Printf("%d snapshots in %s", disp.Count(), out)
}
