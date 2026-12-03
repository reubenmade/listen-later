package main

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The home screen is a feed of cards written by the owner's agents (and the
// server's own curator). The server composes it — which cards, in what order,
// how many — and this file draws what it is given and sends back what the
// owner does with it. Contract: listen-later docs/AGENT-NATIVE.md, "Device
// contract". Eight kinds are known here; anything else is shown as title + text.

type Card struct {
	ID        string          `json:"id"`
	Agent     string          `json:"agent"`
	AgentName string          `json:"agent_name"`
	Key       string          `json:"key"`
	Kind      string          `json:"kind"`
	Title     string          `json:"title"`
	Text      string          `json:"text"`
	Body      json.RawMessage `json:"body"`
	Actions   []string        `json:"actions"`
	Response  *cardResponse   `json:"response"`
	ExpiresAt string          `json:"expires_at,omitempty"`
	// Gone: dismissed here; hidden until the next sync drops it for good.
	Gone bool `json:"gone,omitempty"`
}

type cardResponse struct {
	Checks map[string]bool `json:"checks,omitempty"`
	Answer *cardAnswer     `json:"answer,omitempty"`
}

type cardAnswer struct {
	Choice string `json:"choice,omitempty"`
	Text   string `json:"text,omitempty"`
	TS     string `json:"ts,omitempty"`
}

type cardBody struct {
	Text      string `json:"text"`
	Checkable bool   `json:"checkable"`
	Items     []struct {
		ID      string `json:"id"`
		Text    string `json:"text"`
		Checked bool   `json:"checked"`
	} `json:"items"`
	Date string `json:"date"`
	Rows []struct {
		Time   string `json:"time"`
		Label  string `json:"label"`
		Detail string `json:"detail"`
	} `json:"rows"`
	Article string `json:"article_id"`
	Reason  string `json:"reason"`
	Note    string `json:"note"`
	Block   *int   `json:"block"` // open the document here instead of at the reading position
	// a note an agent left where the owner would not page past it (AGENT-04)
	Reply     string   `json:"reply"`   // the agent's words, whole
	Yours     string   `json:"yours"`   // the owner's note it answers
	NoteID    string   `json:"note_id"` // the agent's note, opened over the passage
	Peek      bool     `json:"peek"`    // look at the place: nothing counts as reading
	Word      *int     `json:"word"`
	Question  string   `json:"question"`
	Choices   []string `json:"choices"`
	AllowText bool     `json:"allow_text"`
	// weather
	Place   string   `json:"place"`
	Now     *wxNow   `json:"now"`
	Today   *wxToday `json:"today"`
	Hours   []wxHour `json:"hours"`
	Days    []wxDay  `json:"days"`
	Updated string   `json:"updated"`
	// progress: what the agent wrote, and what the server worked out from the
	// owner's reading sessions when it served the feed
	Goal     string    `json:"goal"`
	Log      []progDay `json:"log"`
	DoneDays int       `json:"done_days"`
	Streak   int       `json:"streak"`
	Pct      *int      `json:"pct"`
}

type progDay struct {
	Date  string `json:"date"`
	Day   string `json:"day"` // "Mon"
	Done  bool   `json:"done"`
	Today bool   `json:"today"`
}

var (
	feed     []Card
	feedFile string
)

func (c *Card) can(action string) bool {
	for _, a := range c.Actions {
		if a == action {
			return true
		}
	}
	return false
}

// loadFeed reads the feed the last sync left.
func loadFeed(dataDir string) {
	feedFile = filepath.Join(libDir(dataDir), "feed.json")
	feed = nil
	if data, err := os.ReadFile(feedFile); err == nil {
		json.Unmarshal(data, &feed)
	}
}

// saveFeed keeps what the owner did (ticks, answers, dismissals) across a
// restart, until the next sync brings the server's view of it.
func saveFeed() {
	if feedFile == "" {
		return
	}
	if data, err := json.Marshal(feed); err == nil {
		writeFileAtomic(feedFile, data)
	}
}

// CardAction queues what the owner did to a card for the server (and so for
// the agent that wrote it).
func (s *Store) CardAction(card, action string, extra map[string]any) {
	data := map[string]any{"card": card, "action": action, "ts": time.Now().UTC().Format(time.RFC3339)}
	for k, v := range extra {
		data[k] = v
	}
	s.enqueueAny("card-action", fmt.Sprintf("ca%d", time.Now().UnixNano()), data)
}

// ------------------------------------------------------------------ drawing

type cardHit struct {
	R    image.Rectangle
	Act  func()
	Card string // the card it belongs to
}

type Dashboard struct {
	pager *Pager
	hits  []cardHit
	// The day's cards flow over as many pages as they need; the page
	// buttons walk through them before going on to Reading.
	page    int
	pages   int
	scratch *image.RGBA // cards are measured by drawing them here
	asleep  bool        // drawing the sleep screen: no "more on the next page"
	laid    [][]feedRow // the pages as last laid out
}

func NewDashboard() *Dashboard { return &Dashboard{} }

const (
	feedM     = 60  // side margin
	feedGap   = 60  // between rows of cards, with a hairline across the middle
	feedCol   = 56  // between the two columns of a row, with a hairline down the middle
	halfMax   = 420 // taller than this at half width, a card always takes the whole width
	feedReach = 2   // a card may be brought up this many places to fill a gap
	feedSlack = 30  // a stacked column may run this far past the one beside it
)

// A row of the Today page: one card across the page, or two columns of cards
// side by side (each column one card, or a few short ones stacked).
type feedRow struct {
	Full        int // the card across the page, or -1 for two columns
	Left, Right []int
	H           int
}

func (r feedRow) cards() []int {
	if r.Full >= 0 {
		return []int{r.Full}
	}
	return append(append([]int{}, r.Left...), r.Right...)
}

// cardSize: a card's height across the page and at half width (0 when it
// must not go to half width).
type cardSize struct{ full, half int }

// layout plans the Today pages. The aim is a page that reads easily and
// wastes little room, while keeping to the server's order:
//
//   - Two cards share a row only when, side by side, they take less room
//     than one above the other (so a long card is not squeezed into a thin
//     column next to a short one).
//   - When the two columns of a row end far apart, the next short cards are
//     stacked under the shorter one, as long as it ends no lower than the
//     other.
//   - When the next card does not fit in what is left of a page, one of the
//     next few cards (feedReach) that does fit is brought up to fill the gap.
//   - A card never breaks across pages; one taller than a whole page starts
//     a page of its own and is cut at the bottom.
func (d *Dashboard) layout(a *App, first, top, bottom int) [][]feedRow {
	if d.scratch == nil || d.scratch.Bounds().Dx() != a.W || d.scratch.Bounds().Dy() != a.H {
		d.scratch = image.NewRGBA(image.Rect(0, 0, a.W, a.H))
	}
	saved := d.hits
	defer func() { d.hits = saved }()
	l, m, r := d.columns(a)
	sz := map[int]cardSize{}
	var rest []int
	for i := range feed {
		if feed[i].Gone {
			continue
		}
		rest = append(rest, i)
		f := d.drawCard(a, d.scratch, &feed[i], l, r, 0)
		h := d.drawCard(a, d.scratch, &feed[i], l, m-feedCol/2, 0)
		if h > halfMax {
			h = 0
		}
		sz[i] = cardSize{f, h}
	}
	var pages [][]feedRow
	var cur []feedRow
	y := first // the first page starts below the reading band
	for len(rest) > 0 {
		var row feedRow
		var used []int
		if len(cur) == 0 {
			// The top of a page. When everything left fits on this page at
			// full width, nothing needs packing: one card to a row, in order.
			need := -feedGap
			for _, i := range rest {
				need += sz[i].full + feedGap
			}
			if y+need <= bottom {
				for _, i := range rest {
					cur = append(cur, feedRow{Full: i, H: sz[i].full})
				}
				break
			}
			row, used = rowAt(rest, 0, sz) // otherwise always the next card in order
		} else {
			ok := false
			for k := 0; k <= feedReach && k < len(rest) && !ok; k++ {
				row, used = rowAt(rest, k, sz)
				ok = y+row.H <= bottom
			}
			if !ok {
				pages = append(pages, cur)
				cur, y = nil, top
				continue
			}
		}
		cur = append(cur, row)
		y += row.H + feedGap
		rest = without(rest, used)
	}
	if len(cur) > 0 {
		pages = append(pages, cur)
	}
	return pages
}

// rowAt makes the row that starts with rest[k]: side by side with the
// nearest card after it that suits (see layout), or else across the page.
func rowAt(rest []int, k int, sz map[int]cardSize) (feedRow, []int) {
	c := rest[k]
	if sz[c].half > 0 {
		end := min(len(rest), k+2+feedReach)
		for j := k + 1; j < end; j++ {
			p := rest[j]
			if sz[p].half == 0 || max(sz[c].half, sz[p].half) > sz[c].full+feedGap+sz[p].full {
				continue
			}
			row := feedRow{Full: -1, Left: []int{c}, Right: []int{p}}
			used := []int{c, p}
			lh, rh := sz[c].half, sz[p].half
			for q := j + 1; q < min(len(rest), j+2+feedReach); q++ {
				n := rest[q]
				if sz[n].half == 0 {
					continue
				}
				if lh <= rh && lh+feedGap+sz[n].half <= rh+feedSlack {
					row.Left = append(row.Left, n)
					lh += feedGap + sz[n].half
					used = append(used, n)
				} else if rh < lh && rh+feedGap+sz[n].half <= lh+feedSlack {
					row.Right = append(row.Right, n)
					rh += feedGap + sz[n].half
					used = append(used, n)
				}
			}
			row.H = max(lh, rh)
			return row, used
		}
	}
	return feedRow{Full: c, H: sz[c].full}, []int{c}
}

func without(list, drop []int) []int {
	var out []int
outer:
	for _, v := range list {
		for _, d := range drop {
			if v == d {
				continue outer
			}
		}
		out = append(out, v)
	}
	return out
}

// columns: the left edge, the middle and the right edge of the cards.
func (d *Dashboard) columns(a *App) (int, int, int) {
	return feedM, a.W / 2, a.W - feedM
}

// stack draws a column of cards between x0 and x1 from y, with a short
// hairline between them; returns the y below the last.
func (d *Dashboard) stack(a *App, c *image.RGBA, cards []int, x0, x1, y int) int {
	for k, i := range cards {
		if k > 0 {
			y += feedGap
			HLine(c, x0, x1, y-feedGap/2, 1, 190)
		}
		y = d.drawCard(a, c, &feed[i], x0, x1, y)
	}
	return y
}

func (d *Dashboard) Render(a *App) {
	c := a.D.Canvas()
	DrawStatusBar(a)
	y := StatusBarH + 24
	DrawStringTop(c, H1, time.Now().Format("Monday 2 January"), feedM, y, 0)
	y += H1.Line + 6
	HLine(c, feedM, a.W-feedM, y, 4, 0)
	y += 30

	d.hits = nil
	end := contentRect(a).Max.Y - 10
	bottom := end - Small.Line - 20 // room for the line naming the next page
	first := y + bandH + feedGap    // the reading band heads the first page (STAT-01)
	pages := d.layout(a, first, y, bottom)
	d.laid = pages
	d.pages = max(len(pages), 1)
	d.page = clamp(d.page, 0, d.pages-1)
	if d.page == 0 {
		band := drawHabitBand(c, feedM, a.W-feedM, y, time.Now())
		if d.pager != nil && !d.asleep {
			d.hits = append(d.hits, cardHit{R: band, Act: func() { d.pager.push(a, Level{Kind: LvlStats}) }})
		}
		y = first
		HLine(c, feedM, a.W-feedM, y-feedGap/2, 1, 190)
	}
	if len(pages) == 0 {
		DrawStringTop(c, Body, "Nothing from your agents right now.", feedM, y+10, 60)
		DrawStringTop(c, Small, "Cards they send appear here after a sync.", feedM, y+10+Body.Line+4, 60)
		return
	}
	l, m, r := d.columns(a)
	for k, row := range pages[d.page] {
		if k > 0 {
			HLine(c, l, r, y-feedGap/2, 1, 190)
		}
		nHits := len(d.hits)
		top := y
		if row.Full >= 0 {
			y = d.drawCard(a, c, &feed[row.Full], l, r, top)
		} else {
			y = max(d.stack(a, c, row.Left, l, m-feedCol/2, top),
				d.stack(a, c, row.Right, m+feedCol/2, r, top))
			FillRect(c, image.Rect(m, top, m+1, y), 190)
		}
		if y > bottom { // a card taller than a page: cut it, and what it offered below the cut
			FillRect(c, image.Rect(0, bottom, a.W, end), 255)
			kept := d.hits[:nHits]
			for _, h := range d.hits[nHits:] {
				if h.R.Min.Y < bottom {
					kept = append(kept, h)
				}
			}
			d.hits = kept
		}
		y += feedGap
	}
	if d.page < d.pages-1 && !d.asleep {
		// what the next page holds, so the day can be taken in without turning
		var names []string
		for _, row := range pages[d.page+1] {
			for _, i := range row.cards() {
				names = append(names, cardName(&feed[i]))
			}
		}
		msg := fitText(Small, "Next: "+strings.Join(names, "  ·  "), a.W-2*feedM-40) + "  ›"
		DrawStringTop(c, Small, msg, a.W-feedM-Measure(Small, msg), end-Small.Line, 60)
	}
}

// cardName is how a card is named in the line about the next page.
func cardName(c *Card) string {
	if c.Title != "" {
		return c.Title
	}
	if c.AgentName != "" {
		return c.AgentName
	}
	return c.Agent
}

// drawCard paints one card between x0 and x1 with its top at y and returns
// the y below it.
func (d *Dashboard) drawCard(a *App, c *image.RGBA, card *Card, x0, x1, y int) int {
	first := len(d.hits)
	defer func() {
		for i := first; i < len(d.hits); i++ {
			d.hits[i].Card = card.ID
		}
	}()
	w := x1 - x0
	var b cardBody
	json.Unmarshal(card.Body, &b)

	// who it is from, and the way to put it away
	who := card.AgentName
	if who == "" {
		who = card.Agent
	}
	DrawTracked(c, Small, strings.ToUpper(who), x0, y, 60, 3)
	if card.Kind == "weather" && b.Updated != "" { // the weather's "as of", out of its body
		asOf := "as of " + b.Updated
		DrawStringTop(c, Small, asOf, x1-80-Measure(Small, asOf), y, 110)
	}
	if card.can("dismiss") || card.can("done") {
		box := image.Rect(x1-56, y-6, x1, y+Small.Line+2)
		cx, cy := box.Min.X+34, box.Min.Y+box.Dy()/2
		Line(c, cx-9, cy-9, cx+9, cy+9, 3, 0)
		Line(c, cx+9, cy-9, cx-9, cy+9, 3, 0)
		d.hits = append(d.hits, cardHit{R: box.Inset(-14), Act: func() {
			card.Gone = true
			saveFeed()
			a.Store.CardAction(card.ID, "dismiss", nil)
			a.Render(RefreshAuto)
		}})
	}
	y += Small.Line + 10
	// a weather card's title is almost always just "Weather": its body says so
	if card.Title != "" && !(card.Kind == "weather" && strings.EqualFold(card.Title, "weather")) {
		y = WrapDrawMax(c, CardBold, card.Title, x0, y, w-70, 0, 2) + 6
	}

	open := func(article string, block *int) func() {
		return func() {
			for _, def := range articles {
				if def.ID == article && d.pager != nil {
					a.Store.CardAction(card.ID, "open", nil)
					d.pager.levels = d.pager.levels[:1]
					d.pager.levels[0].Idx = 1
					d.pager.pushQuiet(Level{Kind: LvlIndex, Passing: true})
					at := -1
					if block != nil {
						at = *block
					}
					d.pager.openAt(a, def, at)
					return
				}
			}
			Toast(a, "That document isn't on this device yet — sync first")
		}
	}
	docTitle := func(id string) string {
		for _, def := range articles {
			if def.ID == id {
				return def.Title
			}
		}
		return ""
	}
	// buttons in a row that wraps; answer sends what the owner chose or wrote
	bx := x0
	choose := func(label string, act func()) {
		bw := Measure(Small, label) + 44
		if bx+bw > x1 && bx > x0 {
			bx = x0
			y += Small.Line + 34
		}
		box := image.Rect(bx, y, bx+bw, y+Small.Line+20)
		StrokeRect(c, box, 2, 0)
		DrawStringTop(c, Small, label, bx+22, y+10, 0)
		d.hits = append(d.hits, cardHit{R: box.Inset(-6), Act: act})
		bx = box.Max.X + 16
	}
	answer := func(choice, text string) {
		card.Response = &cardResponse{Answer: &cardAnswer{Choice: choice, Text: text}}
		saveFeed()
		extra := map[string]any{}
		if choice != "" {
			extra["choice"] = choice
		}
		if text != "" {
			extra["text"] = text
		}
		a.Store.CardAction(card.ID, "answer", extra)
		a.Render(RefreshAuto)
	}
	write := func(title string) func() {
		return func() {
			kb := NewKeyboard(a, fitText(H2, title, a.W-80), func(text string) {
				if text != "" {
					answer("", text)
				}
			})
			kb.Sentence = true
			a.ShowModal(kb)
		}
	}

	switch card.Kind {
	case "list":
		for i := range b.Items {
			it := b.Items[i]
			checked := it.Checked
			if card.Response != nil {
				if v, ok := card.Response.Checks[it.ID]; ok {
					checked = v
				}
			}
			top := y
			tx := x0
			if b.Checkable {
				by := y + (CardText.Line-34)/2
				box := image.Rect(x0+4, by, x0+4+34, by+34)
				StrokeRect(c, box, 3, 0)
				if checked {
					Line(c, box.Min.X+7, box.Min.Y+18, box.Min.X+15, box.Max.Y-8, 4, 0)
					Line(c, box.Min.X+15, box.Max.Y-8, box.Max.X-6, box.Min.Y+7, 4, 0)
				}
				tx = x0 + 60
			} else {
				by := y + CardText.Line/2 - 4
				FillRect(c, image.Rect(x0+10, by, x0+18, by+8), 0)
				tx = x0 + 36
			}
			g := uint8(0)
			if checked {
				g = 110
			}
			y = WrapDrawMax(c, CardText, it.Text, tx, y, x1-tx, g, 3) + 4
			if b.Checkable && card.can("check") {
				row := image.Rect(x0, top, x1, y)
				d.hits = append(d.hits, cardHit{R: row, Act: func() {
					if card.Response == nil {
						card.Response = &cardResponse{}
					}
					if card.Response.Checks == nil {
						card.Response.Checks = map[string]bool{}
					}
					now := !checked
					card.Response.Checks[it.ID] = now
					saveFeed()
					act := "check"
					if !now {
						act = "uncheck"
					}
					a.Store.CardAction(card.ID, act, map[string]any{"item": it.ID, "checked": now})
					a.Render(RefreshAuto)
				}})
			}
		}
	case "agenda":
		tw := 0
		for _, r := range b.Rows {
			tw = max(tw, Measure(CardBold, r.Time))
		}
		for _, r := range b.Rows {
			DrawString(c, CardBold, r.Time, x0, y+CardText.Asc, 0) // on the label's baseline
			lx := x0 + tw + 32
			yy := WrapDrawMax(c, CardText, r.Label, lx, y, x1-lx, 0, 2)
			if r.Detail != "" {
				yy = WrapDrawMax(c, CardSmall, r.Detail, lx, yy-6, x1-lx, 60, 2)
			}
			y = yy + 6
		}
	case "document", "quote":
		top := y
		if card.Kind == "quote" && b.Reply != "" {
			y = drawNoteCard(c, &b, x0, x1, y)
		} else if card.Kind == "quote" {
			y = WrapDrawMax(c, CardIt, "“"+b.Text+"”", x0, y, w, 0, 8)
			if b.Note != "" {
				y = WrapDrawMax(c, CardSmall, b.Note, x0, y+2, w, 60, 3)
			}
		} else if b.Reason != "" {
			y = wrapParas(c, CardText, b.Reason, x0, y, w, 0, 6)
		}
		if title := docTitle(b.Article); title != "" {
			y += 8
			DrawStringTop(c, Small, "›  "+fitText(Small, title, w-40), x0, y, 0)
			y += Small.Line + 2
		}
		if b.Article != "" && b.Peek {
			d.hits = append(d.hits, cardHit{R: image.Rect(x0, top, x1, y), Act: func() {
				d.peekNote(a, card, &b)
			}})
		} else if b.Article != "" {
			d.hits = append(d.hits, cardHit{R: image.Rect(x0, top, x1, y), Act: open(b.Article, b.Block)})
		}
		if card.Kind == "quote" && b.Question != "" {
			// below the way into the document: answering is not opening
			y = WrapDrawMax(c, CardBold, b.Question, x0, y+14, w, 0, 3)
			if ans := answerOf(card); ans != "" {
				y = WrapDrawMax(c, CardSmall, "You answered: "+ans, x0, y+8, w, 0, 3)
			} else if card.can("answer") {
				y += 16
				bx = x0
				choose("Write…", write(b.Question))
				y += Small.Line + 24
			}
		}
	case "question":
		if q := b.Question; q != "" && q != card.Title {
			y = WrapDrawMax(c, CardText, q, x0, y, w, 0, 6)
		}
		if ans := answerOf(card); ans != "" {
			y = WrapDrawMax(c, CardSmall, "You answered: "+ans, x0, y+4, w, 0, 3)
			break
		}
		y += 10
		bx = x0
		for _, ch := range b.Choices {
			ch := ch
			choose(ch, func() { answer(ch, "") })
		}
		if b.AllowText || len(b.Choices) == 0 {
			choose("Write…", write(card.Title))
		}
		y += Small.Line + 24
	case "weather":
		y = drawWeather(c, &b, x0, x1, y+4)
	case "progress":
		top := y
		y = drawProgress(c, &b, docTitle(b.Article), x0, x1, y)
		if b.Article != "" && card.can("open") {
			d.hits = append(d.hits, cardHit{R: image.Rect(x0, top, x1, y), Act: open(b.Article, b.Block)})
		}
	default: // "brief", and any kind this build does not know
		text := b.Text
		if text == "" {
			text = card.Text
		}
		y = wrapParas(c, CardText, text, x0, y, w, 0, 14)
	}
	return y
}

// wrapParas sets text that may hold line breaks: each line of the source is
// its own paragraph, with a little air between them. At most maxLines lines
// in all; the rest is dropped.
func wrapParas(c *image.RGBA, f Face, text string, x, y, maxW int, g uint8, maxLines int) int {
	gap := f.Line / 4
	first := true
	for _, para := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		if strings.TrimSpace(para) == "" || maxLines <= 0 {
			continue
		}
		if !first {
			y += gap
		}
		first = false
		_, end := LayoutWords(f, para, x, y, maxW)
		n := min((end-y)/f.Line, maxLines)
		y = WrapDrawMax(c, f, para, x, y, maxW, g, n)
		maxLines -= n
	}
	return y
}

func answerOf(card *Card) string {
	if card.Response == nil || card.Response.Answer == nil {
		return ""
	}
	if card.Response.Answer.Choice != "" {
		return card.Response.Answer.Choice
	}
	return card.Response.Answer.Text
}

func (d *Dashboard) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	// later hits are more specific (a card's own controls come after its body)
	for i := len(d.hits) - 1; i >= 0; i-- {
		if pt.In(d.hits[i].R) {
			d.hits[i].Act()
			return
		}
	}
}

// drawProgress: a reading habit. The goal, a row of the last days (a filled
// dot for a day done, a ring for one not, today's ring heavier), how many of
// them and the run, then, for a card about one document, a bar for how far
// through it is. The server works the days out; this only draws them.
func drawProgress(c *image.RGBA, b *cardBody, title string, x0, x1, y int) int {
	w := x1 - x0
	if b.Goal != "" {
		y = WrapDrawMax(c, CardText, b.Goal, x0, y, w, 0, 2) + 8
	}
	if n := len(b.Log); n > 0 {
		slot := w / n
		r := min(20, slot/2-8)
		lab := func(d progDay) string {
			if Measure(Small, d.Day) <= slot-6 {
				return d.Day
			}
			return d.Day[:min(1, len(d.Day))]
		}
		cy := y + r + 4
		for i, d := range b.Log {
			cx := x0 + slot*i + slot/2
			switch {
			case d.Done:
				wxDisc(c, float64(cx), float64(cy), float64(r), 0)
			case d.Today:
				Circle(c, cx, cy, r-2, 5, 0)
			default:
				Circle(c, cx, cy, r-2, 2, 110)
			}
			s := lab(d)
			g := uint8(90)
			if d.Today {
				g = 0
			}
			DrawStringTop(c, Small, s, cx-Measure(Small, s)/2, cy+r+8, g)
		}
		y = cy + r + 8 + Small.Line + 6
		line := fmt.Sprintf("%d of the last %d days", b.DoneDays, n)
		if b.Streak > 1 {
			line += fmt.Sprintf("  ·  %d in a row", b.Streak)
		}
		DrawStringTop(c, Small, line, x0, y, 60)
		y += Small.Line + 4
	}
	if b.Pct != nil {
		pct := clamp(*b.Pct, 0, 100)
		label := fmt.Sprintf("%d%%", pct)
		bw := w - Measure(Small, label) - 20
		by := y + Small.Line/2 - 6
		StrokeRect(c, image.Rect(x0, by, x0+bw, by+12), 2, 0)
		FillRect(c, image.Rect(x0, by, x0+bw*pct/100, by+12), 0)
		DrawStringTop(c, Small, label, x1-Measure(Small, label), y, 0)
		y += Small.Line + 4
	}
	if title != "" {
		y += 4
		DrawStringTop(c, Small, "›  "+fitText(Small, title, w-40), x0, y, 0)
		y += Small.Line + 2
	}
	return y
}

// drawNoteCard: an agent's note the owner would otherwise not see again
// (AGENT-04). The passage, small and grey with a rule at its left (as the
// note sheet quotes it); what the owner wrote there, when the agent is
// answering it; then the agent's words in the card's own hand. All of it
// readable here, since the document may be archived and off the device.
func drawNoteCard(c *image.RGBA, b *cardBody, x0, x1, y int) int {
	w := x1 - x0
	if q := strings.TrimSpace(b.Text); q != "" && q != strings.TrimSpace(b.Reply) {
		top := y
		y = WrapDrawMax(c, CardSmall, "“"+q+"”", x0+20, y, w-20, 60, 3)
		FillRect(c, image.Rect(x0, top+4, x0+4, y-2), 0)
		y += 8
	}
	if b.Yours != "" {
		y = WrapDrawMax(c, CardSmall, "You: "+b.Yours, x0, y, w, 60, 2) + 8
	}
	return wrapParas(c, CardText, b.Reply, x0, y, w, 0, 8)
}

// peekNote looks at the place a note card is about, with the note open over
// it, and puts the card away: seen. A peek records nothing, so the reading
// position stays where it was. An archived document is no longer on the
// device; the card has already shown everything.
func (d *Dashboard) peekNote(a *App, card *Card, b *cardBody) {
	var def *ArticleDef
	for i := range articles {
		if articles[i].ID == b.Article {
			def = &articles[i]
		}
	}
	if def == nil || d.pager == nil {
		Toast(a, "That document is not on this device (archived?). The card has it all.")
		return
	}
	card.Gone = true
	saveFeed()
	a.Store.CardAction(card.ID, "open", nil)
	a.Store.CardAction(card.ID, "done", nil)
	blk := 0
	if b.Block != nil {
		blk = *b.Block
	}
	d.pager.peek(a, docLink{Article: b.Article, Block: blk, Word: b.Word})
	for _, n := range agentNotes[b.Article] {
		if n.ID == b.NoteID {
			for _, r := range threadsFor(b.Article) { // open the thread at its top
				if r.ID == n.ID || inThread(b.Article, r.ID, n.ID) {
					n = r
					break
				}
			}
			showAgentNote(a, n)
			break
		}
	}
}
