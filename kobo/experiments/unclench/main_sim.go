//go:build sim

package main

import (
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"

	"github.com/reubenmade/kobo-pkm/kit"

	"unclench/doc"
)

// Simulator: exercises every reader state against a PNG display so it can
// all be eyeballed without a Kobo. Build: go build -tags sim -o build/unclench-sim .
// Run:   ./build/unclench-sim simout   (writes NN-name.png snapshots)

func main() {
	out := "simout"
	if len(os.Args) > 1 {
		out = os.Args[1]
	}
	os.RemoveAll(out)
	base := filepath.Join(out, "state")
	os.MkdirAll(base, 0o755)

	d, err := doc.Load("assets/doc.json")
	if err != nil {
		log.Fatal(err)
	}
	disp := kit.NewSimDisplay(out, ScreenW, ScreenH)
	rd := NewReader(d, disp.Canvas(), base, "assets", disp.Refresh)
	snap := func(name string) { disp.Snap(name) }
	render := func() { rd.Render(kit.RefreshFull) }

	tap := func(x, y int) {
		rd.Touch(kit.Touch{Kind: kit.TouchDown, X: x, Y: y, Pressure: 500})
		rd.Touch(kit.Touch{Kind: kit.TouchUp, X: x, Y: y})
	}
	drag := func(x0, y0, x1, y1 int) {
		rd.Touch(kit.Touch{Kind: kit.TouchDown, X: x0, Y: y0, Pressure: 500})
		const n = 12
		for i := 1; i <= n; i++ {
			rd.Touch(kit.Touch{Kind: kit.TouchMove, X: x0 + (x1-x0)*i/n, Y: y0 + (y1-y0)*i/n, Pressure: 500})
		}
		rd.Touch(kit.Touch{Kind: kit.TouchUp, X: x1, Y: y1})
	}
	page := func(p int) {
		rd.top().Page = p
		rd.last[rd.top().Flow] = p
		rd.save()
		render()
	}
	// find the first main page satisfying pred
	find := func(pred func(pg *Page) bool) int {
		fl := rd.flow("main")
		for i := range fl.Pages {
			if pred(&fl.Pages[i]) {
				return i
			}
		}
		return -1
	}
	hasHit := func(kind, prefix string) func(*Page) bool {
		return func(pg *Page) bool {
			for _, h := range pg.Hits {
				if h.Kind == kind && len(h.ID) >= len(prefix) && h.ID[:len(prefix)] == prefix {
					return true
				}
			}
			return false
		}
	}
	firstHit := func(kind, prefix string) Hit {
		for _, h := range rd.page().Hits {
			if h.Kind == kind && len(h.ID) >= len(prefix) && h.ID[:len(prefix)] == prefix {
				return h
			}
		}
		log.Fatalf("no hit %s/%s on page", kind, prefix)
		return Hit{}
	}
	center := func(r image.Rectangle) (int, int) { return (r.Min.X + r.Max.X) / 2, (r.Min.Y + r.Max.Y) / 2 }

	main := rd.flow("main")
	log.Printf("main: %d pages", len(main.Pages))

	// -- the essay itself --------------------------------------------------
	render()
	snap("title")
	page(1)
	snap("page-2")
	page(2)
	snap("page-3")
	if p := find(func(pg *Page) bool { return len(pg.Imgs) > 0 }); p >= 0 {
		page(p)
		snap("first-image")
	}
	if p := find(func(pg *Page) bool {
		for _, d := range pg.Decos {
			if d.Kind == "fill" && d.R.Min.X == marginL+6 && d.R.Dy() > 100 {
				return true
			}
		}
		return false
	}); p >= 0 {
		page(p)
		snap("callout")
	}

	// -- perceived optionality slider ------------------------------------
	if p := find(hasHit("widget", "optionality")); p >= 0 {
		page(p)
		snap("optionality-clenched")
		o := rd.widgets["optionality"].(*Optionality)
		x0, x1 := o.track.Min.X+40, o.track.Max.X-40
		y := (o.track.Min.Y + o.track.Max.Y) / 2
		drag(x0, y, x0+(x1-x0)/2, y)
		snap("optionality-half")
		drag(x0+(x1-x0)/2, y, x1+10, y)
		snap("optionality-unclenched")
	}

	// -- upstream map ------------------------------------------------------
	if p := find(hasHit("widget", "upstream")); p >= 0 {
		page(p)
		snap("upstream-default")
		u := rd.widgets["upstream"].(*Upstream)
		for _, h := range u.hits {
			if h.Kind == "c" && h.ID == "pp" {
				tap(center(h.R))
			}
		}
		snap("upstream-people-pleasing")
		for _, h := range u.hits {
			if h.Kind == "t" && h.ID == "critic" {
				tap(center(h.R))
			}
		}
		snap("upstream-inner-critic")
		// restore the default for the persisted state
		for _, h := range u.hits {
			if h.Kind == "c" && h.ID == "perf" {
				tap(center(h.R))
			}
		}
	}

	// -- detour: tap to descend, hold to ascend -----------------------------
	if p := find(hasHit("flow", "detour-")); p >= 0 {
		page(p)
		snap("detour-card")
		tap(center(firstHit("flow", "detour-").R))
		snap("detour-open")
		rd.Key(keyPageForward)
		rd.Key(-keyPageForward)
		snap("detour-page-2")
		rd.ascend()
		snap("detour-back")
	}

	// -- carousel ------------------------------------------------------------
	if p := find(hasHit("flow", "level-")); p >= 0 {
		page(p)
		snap("carousel")
		tap(center(firstHit("flow", "level-1-2").R))
		snap("level-3")
		rd.ascend()
	}

	// -- practice deck --------------------------------------------------------
	if p := find(hasHit("flow", "card-")); p >= 0 {
		page(p)
		snap("deck")
		tap(center(firstHit("flow", "card-nsdr").R))
		snap("practice-nsdr")
		rd.ascend()
	}

	// -- timeline + table ----------------------------------------------------
	if p := find(func(pg *Page) bool {
		for _, im := range pg.Imgs {
			if im.R.Dx() == 200 {
				return true
			}
		}
		return false
	}); p >= 0 {
		page(p)
		snap("timeline")
	}
	if p := find(func(pg *Page) bool {
		for _, d := range pg.Decos {
			if d.Kind == "fill" && d.R.Dx() == textW && d.G == 200 {
				return true
			}
		}
		return false
	}); p >= 0 {
		page(p)
		snap("table")
	}

	// -- highlight + note ------------------------------------------------------
	page(2)
	pg := rd.page()
	var a, b *LWord
	for i := range pg.Words {
		if pg.Words[i].Idx >= 0 {
			if a == nil {
				a = &pg.Words[i]
			} else if pg.Words[i].R.Min.Y == a.R.Min.Y && pg.Words[i].Idx == a.Idx+6 {
				b = &pg.Words[i]
			}
		}
	}
	if a != nil && b != nil {
		ax, ay := center(a.R)
		bx, by := center(b.R)
		drag(ax, ay, bx, by)
		snap("highlight-popover")
		m := rd.modal.(*hlPopover)
		tap(center(m.swatches[1]))
		snap("highlight-saved")
		tap(ax, ay)
		snap("note-editor")
		pp := rd.modal.(*PenPad)
		drag(pp.area.Min.X+100, pp.area.Min.Y+100, pp.area.Min.X+400, pp.area.Min.Y+300)
		for _, bt := range pp.btns {
			if bt.Label == "Save" {
				tap(center(bt.R))
			}
		}
		snap("note-saved")
		tap(ax, ay)
		if pp, ok := rd.modal.(*PenPad); ok {
			for _, bt := range pp.btns {
				if bt.Label == "abc" {
					tap(center(bt.R))
				}
			}
			snap("keyboard")
			kb := rd.modal.(*Keyboard)
			for _, k := range kb.keys {
				if k.Code == "cancel" {
					rd.Touch(kit.Touch{Kind: kit.TouchDown, X: k.R.Min.X + 5, Y: k.R.Min.Y + 5})
				}
			}
		}
	}

	// -- sidenote popover -----------------------------------------------------
	if p := find(func(pg *Page) bool {
		for _, w := range pg.Words {
			for _, f := range w.Frags {
				if f.Sup {
					return true
				}
			}
		}
		return false
	}); p >= 0 {
		page(p)
		for _, w := range rd.page().Words {
			done := false
			x := w.R.Min.X + (w.R.Dx()-wordW(w))/2
			for _, f := range w.Frags {
				if f.Sup {
					tap(x+f.W/2, w.B-10)
					done = true
					break
				}
				x += f.W
			}
			if done {
				break
			}
		}
		snap("sidenote")
		tap(20, 20)
	}

	// -- margin ink ------------------------------------------------------------
	page(3)
	drag(gutterX+40, topY+200, gutterX+200, topY+420)
	drag(gutterX+200, topY+200, gutterX+40, topY+420)
	snap("margin-ink")

	// -- splashes -----------------------------------------------------------------
	rd.splash(disp.Canvas(), "How to Unclench sleeps", "press power or open the cover to wake")
	snap("sleep")

	// -- every page of every flow renders without panicking --------------------
	for _, id := range sortedFlows(d) {
		fl := rd.flow(id)
		rd.stack = []Level{{Flow: "main"}}
		if id != "main" {
			rd.stack = append(rd.stack, Level{Flow: id})
		}
		for i := range fl.Pages {
			rd.top().Page = i
			rd.drawPage()
		}
		log.Printf("flow %-40s %3d pages", id, len(fl.Pages))
	}
	rd.stack = []Level{{Flow: "main", Page: 3}}
	rd.save()

	// -- restart: state comes back --------------------------------------------
	rd2 := NewReader(d, disp.Canvas(), base, "assets", disp.Refresh)
	if rd2.top().Page != 3 {
		log.Fatalf("restore: expected page 3, got %d", rd2.top().Page)
	}
	if len(rd2.store.Highlights) == 0 || len(rd2.store.Margins) == 0 {
		log.Fatalf("restore: annotations missing")
	}
	rd2.Render(kit.RefreshFull)
	snap("restored")

	fmt.Printf("sim: done — %d snapshots in %s; main is %d pages\n", disp.Count(), out, len(main.Pages))
}

func sortedFlows(d *doc.Doc) []string {
	ids := []string{"main"}
	for id := range d.Flows {
		if id != "main" {
			ids = append(ids, id)
		}
	}
	return ids
}
