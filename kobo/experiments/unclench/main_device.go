//go:build linux && !sim

package main

import (
	"image"
	"log"
	"os"
	"path/filepath"

	"github.com/reubenmade/kobo-pkm/kit"

	"unclench/doc"
)

// How to Unclench on the Kobo. Launched by run.sh with Nickel dead; the kit
// owns the takeover lifecycle, this file wires the Reader into it.

type handler struct {
	rt *kit.Runtime
	rd *Reader
}

func (h *handler) Start()            { h.rd.Render(kit.RefreshFull) }
func (h *handler) Touch(t kit.Touch) { h.rd.Touch(t) }
func (h *handler) Key(code int)      { h.rd.Key(code) }
func (h *handler) Step()             { h.rd.Step() }
func (h *handler) SleepScreen(c *image.RGBA) {
	h.rd.splash(c, "How to Unclench sleeps", "press power or open the cover to wake")
}
func (h *handler) ExitScreen(c *image.RGBA) {
	h.rd.splash(c, "How to Unclench closed", "the Kobo home returns in a moment")
}

func main() {
	base := "/mnt/onboard/.adds/unclench"
	if len(os.Args) > 1 {
		base = os.Args[1]
	}
	cfg := kit.LoadConfig(filepath.Join(base, "config.cfg"))
	kit.Run(cfg, base, func(rt *kit.Runtime) kit.Handler {
		d, err := doc.Load(filepath.Join(base, "assets", "doc.json"))
		if err != nil {
			log.Fatalf("doc: %v", err)
		}
		rd := NewReader(d, rt.Canvas(), base, filepath.Join(base, "assets"), rt.Refresh)
		rd.swapBtn = cfg.Bool("swapbtn", false)
		return &handler{rt: rt, rd: rd}
	})
}
