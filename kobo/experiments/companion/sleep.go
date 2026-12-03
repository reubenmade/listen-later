package main

import (
	"fmt"
	"image"

	"github.com/reubenmade/kobo-pkm/kit"
)

func splash(c *image.RGBA, title, sub string) {
	kit.FillRect(c, c.Bounds(), 255)
	kit.DrawCentered(c, T.Title, title, 0, ScreenW, ScreenH/2-40, 0)
	kit.DrawCentered(c, T.UI, sub, 0, ScreenW, ScreenH/2+40, 80)
}

// SleepScreen: the device sleeps beside the book, so the sleep screen is the
// bookmark — where you are, in the book's own words.
func (a *App) SleepScreen(c *image.RGBA) {
	if s, ok := a.top().(interface{ SleepScreen(*image.RGBA) bool }); ok && s.SleepScreen(c) {
		return
	}
	b := a.Book
	p := a.St.Guess(b)
	kit.FillRect(c, c.Bounds(), 255)
	ch := b.ChapterOf(p.B)
	kit.DrawCentered(c, T.Tag, "YOU ARE HERE", 0, ScreenW, 420, 0)
	kit.DrawCentered(c, T.Huge, "p."+a.St.PaperPage(b.PageAt(p)), 0, ScreenW, 640, 0)
	kit.DrawCentered(c, T.UIBold, fmt.Sprintf("%d · %s", ch.N, ch.Title), 0, ScreenW, 740, 0)
	y := Wrap(c, T.BodyIt, "“"+b.Words(p, 40)+"…”", 160, 820, ScreenW-320, 60)
	if end := b.ChapterEnd(ch.N); end < len(b.Blocks) {
		left := PageNumber(b.PageAt(Pos{end, 0})) - PageNumber(b.PageAt(p))
		if left > 0 {
			kit.DrawCentered(c, T.UI, plural(left, "page", "pages")+" to the end of the chapter", 0, ScreenW, y+70, 0)
		}
	}
	if n := LastSentence(a); n != nil {
		kit.DrawCentered(c, T.Tag, "FOR NEXT TIME", 0, ScreenW, 1220, 0)
		DrawInkIn(c, n.Strokes, image.Rect(160, 1260, ScreenW-160, 1600))
	}
}
