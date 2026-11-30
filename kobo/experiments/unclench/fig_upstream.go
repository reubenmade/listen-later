package main

import (
	"image"
	"image/color"
	"strings"

	"github.com/reubenmade/kobo-pkm/kit"

	"unclench/doc"
)

// Upstream is the "clenches upstream of life challenges" map: five clench
// patterns on the left fan into six life challenges on the right. Tap a
// clench to isolate its downstream arrows and reveal the emotion it guards
// against plus its "brilliant logic"; tap a challenge to see which clenches
// sit upstream of it. Tapping the selected node again clears the
// selection. Ported from /embeds/clench-upstream-map.html, text verbatim.

const upstreamH = 1110

type clench struct {
	id, label, note string
	emotion, paren  string
	logic           string
}

type challenge struct {
	id, label, note string
}

var clenches = []clench{
	{"pp", "People-pleasing", "guards against anger",
		"Clenching against anger", "(and grief/abandonment underneath it)",
		"“My own needs weren’t safe to share, so I tend to others instead. Plus I’ve seen the suffering out of control anger can cause, so I will push mine down so that it doesn’t cause any more harm.”"},
	{"perf", "Perfectionism", "guards “not enough”",
		"Fear of being not enough", "(comes from the critical parent who taught you that you had to be productive to be loved)",
		"“If I can be perfect all the time, no-one has to ever reject me… so I will be worthy of love and belonging.”"},
	{"proc", "Procrastination", "guards fear of failure",
		"Fear of failure", "(or success)",
		"“If I never truly start, then I can’t be judged on the outcome.”"},
	{"sup", "Subtle superiority", "guards being ordinary",
		"The heartbreak of being ordinary", "",
		"“From high up I can’t be judged by others. I get to feel a hit of being ‘better than’ (even if it comes at the cost of connection with others).”"},
	{"ab", "Appreciation blindness", "guards received joy",
		"Love or joy (received)", "",
		"“I’ve been overwhelmed by my emotions before, so it’s safer just not to let in anything. The good feelings never last anyway.”"},
}

var challenges = []challenge{
	{"burn", "Chronic burnout", "work and energy"},
	{"resent", "Resentment at home", "closest relationships"},
	{"stall", "Stalled creative work", "unshipped projects"},
	{"friend", "Shallow friendships", "connection"},
	{"joy", "Joyless success", "wins that don’t land"},
	{"critic", "The inner critic", "self-attack loop"},
}

var edges = [][2]string{
	{"pp", "burn"}, {"pp", "resent"}, {"pp", "friend"},
	{"perf", "burn"}, {"perf", "stall"}, {"perf", "critic"},
	{"proc", "stall"}, {"proc", "critic"},
	{"sup", "resent"}, {"sup", "friend"},
	{"ab", "resent"}, {"ab", "joy"},
}

type Upstream struct {
	Side string // "c" (clench) | "t" (challenge) | "" (none)
	ID   string
	hits []Hit // node rects from the last Draw
}

func NewUpstream() *Upstream { return &Upstream{Side: "c", ID: "perf"} }

func (u *Upstream) State() any { return map[string]any{"side": u.Side, "id": u.ID} }
func (u *Upstream) Restore(s any) {
	m, ok := s.(map[string]any)
	if !ok {
		return
	}
	side, _ := m["side"].(string)
	id, _ := m["id"].(string)
	u.Side, u.ID = side, id
}

// geometry within the figure rect
const (
	upBoxW   = 330
	upBoxH   = 84
	upHeadY  = 30
	upTop    = 74
	upPitchC = 106 // 5 clenches
	upPitchT = 88  // 6 challenges
)

func (u *Upstream) Draw(c *image.RGBA, r image.Rectangle) {
	kit.FillRect(c, r, 255)
	u.hits = u.hits[:0]
	x := r.Min.X
	w := r.Dx()
	lx := x + upBoxW/2
	rx := x + w - upBoxW/2

	kit.DrawCentered(c, faceSmallIt, "upstream: the clench", x, upBoxW, r.Min.Y+upHeadY, 110)
	kit.DrawString(c, faceSmallIt, "downstream: life challenges", x+w-kit.Measure(faceSmallIt, "downstream: life challenges"), r.Min.Y+upHeadY, 110)

	cy := map[string]int{}
	for i, cl := range clenches {
		cy[cl.id] = r.Min.Y + upTop + i*upPitchC + upBoxH/2 + 10
	}
	ty := map[string]int{}
	for i, ch := range challenges {
		ty[ch.id] = r.Min.Y + upTop + i*upPitchT + upBoxH/2
	}

	active := map[string]bool{}
	sel := u.Side != ""
	for _, e := range edges {
		hit := (u.Side == "c" && e[0] == u.ID) || (u.Side == "t" && e[1] == u.ID)
		if hit {
			active[e[0]], active[e[1]] = true, true
		}
	}

	// edges: cubic from the clench's right edge to the challenge's left edge
	for i, e := range edges {
		y1, y2 := float64(cy[e[0]]), float64(ty[e[1]])
		x1, x2 := float64(x+upBoxW), float64(x+w-upBoxW)
		mid := (x1 + x2) / 2
		raw := cubic(pt{x1, y1}, pt{mid - 20, y1}, pt{mid + 20, y2}, pt{x2, y2}, 36)
		ps := wobble(raw, float64(i)*1.7, 1.5)
		hit := (u.Side == "c" && e[0] == u.ID) || (u.Side == "t" && e[1] == u.ID)
		switch {
		case hit:
			polyline(c, ps, 1, 4, 0)
			arrowhead(c, ps[len(ps)-1], angleAtEnd(ps), 14, 4, 0)
		case sel:
			polyline(c, ps, 1, 2, 215)
		default:
			polyline(c, ps, 1, 2, 120)
			arrowhead(c, ps[len(ps)-1], angleAtEnd(ps), 12, 2, 120)
		}
	}

	node := func(cx, cyy int, fill color.RGBA, id, side, label, note string) {
		isSel := u.Side == side && u.ID == id
		dim := sel && !active[id]
		frameW, frameG, textG := 2, uint8(0), uint8(0)
		f := fill
		switch {
		case isSel:
			frameW = 5
		case dim:
			f = color.RGBA{242, 242, 242, 255}
			frameG, textG = 170, 140
		}
		rr := box(c, cx, cyy, upBoxW, upBoxH, f, frameW, frameG, label, note, textG)
		u.hits = append(u.hits, Hit{R: rr, Kind: side, ID: id})
	}
	for _, cl := range clenches {
		node(lx, cy[cl.id], colCream, cl.id, "c", cl.label, cl.note)
	}
	for _, ch := range challenges {
		node(rx, ty[ch.id], colSalmon, ch.id, "t", ch.label, ch.note)
	}

	// reveal text under the map
	y := r.Min.Y + upTop + 6*upPitchT + 30
	kit.HLine(c, x, x+w, y, 2, 0)
	y += 26
	switch u.Side {
	case "c":
		var cl clench
		for _, k := range clenches {
			if k.id == u.ID {
				cl = k
			}
		}
		kit.DrawTracked(c, kit.Small, "THE EMOTION BEING AVOIDED", x, y, 120, 2)
		y += kit.Small.Line + 6
		kit.DrawStringTop(c, kit.Bold, cl.emotion, x, y, 0)
		y += kit.Body.Line
		if cl.paren != "" {
			y = wrapDraw(c, []doc.Run{{T: cl.paren, I: true}}, kit.Small, 90, x, w, y)
		}
		y += 14
		kit.DrawTracked(c, kit.Small, "THE BRILLIANT LOGIC OF THE CLENCH", x, y, 120, 2)
		y += kit.Small.Line + 6
		wrapDraw(c, []doc.Run{{T: cl.logic, I: true}}, kit.Body, 0, x, w, y)
	case "t":
		var ch challenge
		for _, k := range challenges {
			if k.id == u.ID {
				ch = k
			}
		}
		kit.DrawTracked(c, kit.Small, "CLENCHES UPSTREAM OF", x, y, 120, 2)
		y += kit.Small.Line + 6
		kit.DrawStringTop(c, kit.Bold, ch.label, x, y, 0)
		y += kit.Body.Line
		var names []string
		for _, e := range edges {
			if e[1] == u.ID {
				for _, cl := range clenches {
					if cl.id == e[0] {
						names = append(names, cl.label+" ("+cl.note+")")
					}
				}
			}
		}
		wrapDraw(c, []doc.Run{{T: strings.Join(names, "  ·  ")}}, kit.Body, 0, x, w, y)
	default:
		kit.DrawStringTop(c, faceSmallIt, "Tap a clench to see what sits downstream of it, or a challenge to see what sits upstream.", x, y, 90)
	}
}

// wrapDraw lays runs out and draws them from y; returns the y below.
func wrapDraw(c *image.RGBA, runs []doc.Run, base kit.Face, g uint8, x, w, y int) int {
	l := &lb{flow: &Flow{}}
	for _, p := range l.text(runs, base, g, x, w, false, false, false) {
		p.translate(y)
		drawWords(c, p.words, nil, nil)
		y += p.h
	}
	return y
}

func (u *Upstream) Touch(rd *Reader, t kit.Touch, r image.Rectangle) (image.Rectangle, kit.RefreshMode, bool) {
	if t.Kind != kit.TouchUp {
		return image.Rectangle{}, 0, false
	}
	pt := image.Pt(t.X, t.Y)
	for _, h := range u.hits {
		if pt.In(h.R) {
			if u.Side == h.Kind && u.ID == h.ID {
				u.Side, u.ID = "", ""
			} else {
				u.Side, u.ID = h.Kind, h.ID
			}
			u.Draw(rd.c, r)
			return r, kit.RefreshAuto, true
		}
	}
	return image.Rectangle{}, 0, false
}
