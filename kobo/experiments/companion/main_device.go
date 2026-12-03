//go:build linux && !sim

package main

import (
	"image"
	"log"
	"os"
	"path/filepath"

	"github.com/reubenmade/kobo-pkm/kit"
)

// The reading companion on the Kobo. Launched by run.sh / dev run with Nickel
// dead; the kit owns the takeover lifecycle.

type handler struct {
	rt *kit.Runtime
	a  *App
}

func (h *handler) Start()                    { h.a.Redraw(kit.RefreshFull) }
func (h *handler) Touch(t kit.Touch)         { h.a.Touch(t) }
func (h *handler) Key(code int)              { h.a.Key(code) }
func (h *handler) Step()                     { h.a.Step() }
func (h *handler) SleepScreen(c *image.RGBA) { h.a.SleepScreen(c) }
func (h *handler) CanLightSleep() bool       { return h.a.CanDoze() }
func (h *handler) ExitScreen(c *image.RGBA) {
	if underReubenOS() {
		splash(c, "Back to reading", "the Reading desk returns in a moment")
		return
	}
	splash(c, "Companion closed", "the Kobo home returns in a moment")
}

func main() {
	base := "/mnt/onboard/.adds/companion"
	if len(os.Args) > 1 {
		base = os.Args[1]
	}
	cfg := kit.LoadConfig(filepath.Join(base, "config.cfg"))
	// "next ›" and "×" live in the top-right corner and get tapped in runs:
	// only the left corner exits, and it takes five.
	cfg.CornerLeftOnly = true
	cfg.CornerTaps = 5
	kit.Run(cfg, base, func(rt *kit.Runtime) kit.Handler {
		initType()
		book, err := LoadBook(filepath.Join(base, "assets", "book.json"))
		if err != nil {
			log.Fatalf("book: %v", err)
		}
		st := OpenStore(filepath.Join(base, "state"))
		a := NewApp(rt.Canvas(), rt.Refresh, book, st)
		a.Exit = func() { rt.RequestExit("closed") }
		a.Ev = OpenEvents(filepath.Join(base, "state"))
		stateDir := filepath.Join(base, "state")
		st.OnSave = func() { a.writeSummary(stateDir) }
		a.writeSummary(stateDir)
		if underReubenOS() {
			returnToReading() // any exit goes back to the desk
			a.OpenLastDoor()
		}
		return &handler{rt: rt, a: a}
	})
}
