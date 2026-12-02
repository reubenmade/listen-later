//go:build sim

package main

import (
	"log"
	"os"

	"github.com/reubenmade/kobo-pkm/kit"
)

// Simulator: drives the real Player against a PNG display, using the actual
// extracted odyssey.rgb asset — so the decode/blit/letterbox path is verified
// against real frames before touching hardware.
// Build: go build -tags sim -o build/odyssey-sim .
// Run:   ./build/odyssey-sim simout

const (
	frameW     = 1680
	frameH     = 840
	frameCount = 30
)

func main() {
	out := "simout"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	os.RemoveAll(out)
	kit.InitFonts()

	disp := kit.NewSimDisplay(out, 1680, 1264) // Libra Colour panel, rotated landscape
	p, err := OpenPlayer("assets/odyssey.rgb", frameW, frameH, frameCount, 900, disp.Bounds())
	if err != nil {
		log.Fatalf("odyssey: %v", err)
	}
	defer p.Close()

	kit.FillRect(disp.Canvas(), disp.Bounds(), kit.BLACK)
	if r, ok := p.Seek(disp.Canvas(), 0); ok {
		_ = r
	}
	disp.Snap("frame-000-first")

	mid := frameCount / 2
	if r, ok := p.Seek(disp.Canvas(), mid); ok {
		_ = r
	}
	disp.Snap("frame-mid")

	if r, ok := p.Seek(disp.Canvas(), frameCount-1-mid-1); ok {
		_ = r
	}
	disp.Snap("frame-last")

	// exercise the play/pause + sleep/exit splashes too
	DrawSplash(disp.Canvas(), disp.Bounds(), "Odyssey sleeps", "press power or open the cover to wake")
	disp.Snap("sleep-splash")
	DrawSplash(disp.Canvas(), disp.Bounds(), "Odyssey closed", "the Kobo home returns in a moment")
	disp.Snap("exit-splash")

	log.Printf("sim: done — %d snapshots in %s", disp.Count(), out)
}
