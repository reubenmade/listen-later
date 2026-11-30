package main

import "image"

import "github.com/reubenmade/kobo-pkm/kit"

// DrawSplash centers a big line and a small line (for sleep / exit screens).
func DrawSplash(c *image.RGBA, bounds image.Rectangle, big, small string) {
	kit.FillRect(c, bounds, kit.WHITE)
	kit.DrawCentered(c, kit.H1, big, 0, bounds.Dx(), bounds.Dy()/2-40, kit.BLACK)
	kit.DrawCentered(c, kit.Small, small, 0, bounds.Dx(), bounds.Dy()/2+40, kit.GRAY)
}
