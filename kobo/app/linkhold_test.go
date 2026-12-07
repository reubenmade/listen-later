//go:build sim

package main

import (
	"path/filepath"
	"testing"
	"time"
)

// A finger on a link: a tap opens it, however long the finger rests there;
// sliding off onto the next words highlights, from the link's word on.
func TestLinkTapOpensAndDragHighlights(t *testing.T) {
	InitFonts()
	dir := t.TempDir()
	saved := articles
	defer func() { articles = saved }()
	text := "Read the whole essay here before you go on with the rest of this."
	def := ArticleDef{ID: "a1", Title: "Links", Kind: "article",
		Paras: []string{text},
		Hrefs: map[int][]libLink{0: {{S: 9, N: 11, U: "https://example.org/essay"}}}}
	articles = []ArticleDef{def}

	open := func() (*App, *Article, *[]string) {
		a := NewApp(NewSimDisplay(filepath.Join(dir, "out"), 1264, 1680), OpenStore(filepath.Join(t.TempDir(), "data")))
		p := NewPager()
		a.stack = append(a.stack, p)
		a.Render(RefreshFull)
		p.open(a, articles[0])
		var opened []string
		a.OnLink = func(l libLink, _ string) { opened = append(opened, l.U) }
		return a, p.top().Art, &opened
	}
	find := func(s *Article, href bool) *pageWord {
		for i := range s.pages[s.cur].words {
			if w := &s.pages[s.cur].words[i]; (w.Href > 0) == href && w.Para == 0 {
				return w
			}
		}
		t.Fatalf("no word (href %v) laid out", href)
		return nil
	}
	mid := func(w *pageWord) (int, int) { return (w.R.Min.X + w.R.Max.X) / 2, (w.R.Min.Y + w.R.Max.Y) / 2 }

	for _, hold := range []bool{false, true} {
		a, s, opened := open()
		x, y := mid(find(s, true))
		a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
		if hold {
			s.holdAt = time.Now().Add(-time.Second) // the finger rested past fingerHold
			s.Tick(a)
			a.Dispatch(Touch{Kind: TouchMove, X: x + 2, Y: y})
		}
		a.Dispatch(Touch{Kind: TouchUp, X: x, Y: y})
		if len(*opened) != 1 || len(a.Store.ForArticle("a1")) != 0 {
			t.Fatalf("hold %v: opened %v, highlights %v", hold, *opened, a.Store.ForArticle("a1"))
		}
	}

	// held, then slid onto a later word: a highlight, and no link opened
	a, s, opened := open()
	lw := find(s, true)
	x, y := mid(lw)
	var far *pageWord
	for i := range s.pages[s.cur].words {
		if w := &s.pages[s.cur].words[i]; w.Href == 0 && w.Idx > lw.Idx+3 {
			far = w
			break
		}
	}
	fx, fy := mid(far)
	a.Dispatch(Touch{Kind: TouchDown, X: x, Y: y})
	s.holdAt = time.Now().Add(-time.Second)
	s.Tick(a)
	a.Dispatch(Touch{Kind: TouchMove, X: fx, Y: fy})
	a.Dispatch(Touch{Kind: TouchUp, X: fx, Y: fy})
	hls := a.Store.ForArticle("a1")
	if len(*opened) != 0 || len(hls) != 1 || hls[0].Start != lw.Idx || hls[0].End != far.Idx {
		t.Fatalf("opened %v, highlights %+v (want %d..%d)", *opened, hls, lw.Idx, far.Idx)
	}
}
