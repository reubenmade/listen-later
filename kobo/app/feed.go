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
// contract". Six kinds are known here; anything else is shown as title + text.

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
	Article   string   `json:"article_id"`
	Reason    string   `json:"reason"`
	Note      string   `json:"note"`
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
	R   image.Rectangle
	Act func()
}

type Dashboard struct {
	pager *Pager
	hits  []cardHit
}

func NewDashboard() *Dashboard { return &Dashboard{} }

const (
	feedM   = 60 // side margin
	feedGap = 26 // between cards
)

func (d *Dashboard) Render(a *App) {
	c := a.D.Canvas()
	DrawStatusBar(a)
	y := StatusBarH + 24
	DrawStringTop(c, H1, time.Now().Format("Monday 2 January"), feedM, y, 0)
	y += H1.Line + 6
	HLine(c, feedM, a.W-feedM, y, 4, 0)
	y += 22

	d.hits = nil
	bottom := contentRect(a).Max.Y - 10
	shown, left := 0, 0
	for i := range feed {
		card := &feed[i]
		if card.Gone {
			continue
		}
		if left > 0 {
			left++
			continue
		}
		// Draw into the real canvas; a card that would not fit is wiped
		// again and counted instead.
		y0, nHits := y, len(d.hits)
		y = d.drawCard(a, card, y)
		if y > bottom && shown > 0 {
			FillRect(c, image.Rect(0, y0, a.W, a.H), 255)
			d.hits = d.hits[:nHits]
			y = y0
			left = 1
			continue
		}
		shown++
		HLine(c, feedM, a.W-feedM, y+feedGap/2, 1, 190)
		y += feedGap
	}
	if left > 0 {
		DrawStringTop(c, Small, fmt.Sprintf("+ %d more — dismiss a card to see the next", left), feedM, min(y, bottom-Small.Line), 60)
	}
	if shown == 0 {
		DrawStringTop(c, Body, "Nothing from your agents right now.", feedM, y+10, 60)
		DrawStringTop(c, Small, "Cards they send appear here after a sync.", feedM, y+10+Body.Line+4, 60)
	}
}

// drawCard paints one card with its top at y and returns the y below it.
func (d *Dashboard) drawCard(a *App, card *Card, y int) int {
	c := a.D.Canvas()
	x0, x1 := feedM, a.W-feedM
	w := x1 - x0
	var b cardBody
	json.Unmarshal(card.Body, &b)

	// who it is from, and the way to put it away
	who := card.AgentName
	if who == "" {
		who = card.Agent
	}
	DrawTracked(c, Small, strings.ToUpper(who), x0, y, 60, 3)
	if card.can("dismiss") || card.can("done") {
		box := image.Rect(x1-56, y-6, x1, y+Small.Line+2)
		cx, cy := box.Min.X+34, box.Min.Y+box.Dy()/2
		Line(c, cx-9, cy-9, cx+9, cy+9, 3, 0)
		Line(c, cx+9, cy-9, cx-9, cy+9, 3, 0)
		d.hits = append(d.hits, cardHit{box.Inset(-14), func() {
			card.Gone = true
			saveFeed()
			a.Store.CardAction(card.ID, "dismiss", nil)
			a.Render(RefreshAuto)
		}})
	}
	y += Small.Line + 6
	if card.Title != "" {
		y = WrapDrawMax(c, Bold, card.Title, x0, y, w-70, 0, 2) + 4
	}

	open := func(article string) func() {
		return func() {
			for _, def := range articles {
				if def.ID == article && d.pager != nil {
					a.Store.CardAction(card.ID, "open", nil)
					d.pager.levels = d.pager.levels[:1]
					d.pager.levels[0].Idx = 1
					d.pager.pushQuiet(Level{Kind: LvlIndex})
					d.pager.open(a, def)
					return
				}
			}
			Toast(a, "That document isn't on this device yet — sync first")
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
				box := image.Rect(x0+4, y+6, x0+4+34, y+6+34)
				StrokeRect(c, box, 3, 0)
				if checked {
					Line(c, box.Min.X+7, box.Min.Y+18, box.Min.X+15, box.Max.Y-8, 4, 0)
					Line(c, box.Min.X+15, box.Max.Y-8, box.Max.X-6, box.Min.Y+7, 4, 0)
				}
				tx = x0 + 60
			} else {
				FillRect(c, image.Rect(x0+10, y+20, x0+18, y+28), 0)
				tx = x0 + 36
			}
			g := uint8(0)
			if checked {
				g = 110
			}
			y = WrapDrawMax(c, Body, it.Text, tx, y, x1-tx, g, 2)
			if b.Checkable && card.can("check") {
				row := image.Rect(x0, top, x1, y)
				d.hits = append(d.hits, cardHit{row, func() {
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
			tw = max(tw, Measure(Bold, r.Time))
		}
		for _, r := range b.Rows {
			DrawStringTop(c, Bold, r.Time, x0, y, 0)
			lx := x0 + tw + 28
			yy := WrapDrawMax(c, Body, r.Label, lx, y, x1-lx, 0, 2)
			if r.Detail != "" {
				yy = WrapDrawMax(c, Small, r.Detail, lx, yy, x1-lx, 60, 1) + 4
			}
			y = yy
		}
	case "document", "quote":
		top := y
		if card.Kind == "quote" {
			y = WrapDrawMax(c, BodyIt, "“"+b.Text+"”", x0, y, w, 0, 6)
			if b.Note != "" {
				y = WrapDrawMax(c, Small, b.Note, x0, y+2, w, 60, 2)
			}
		} else if b.Reason != "" {
			y = WrapDrawMax(c, Body, b.Reason, x0, y, w, 0, 4)
		}
		title := ""
		for _, def := range articles {
			if def.ID == b.Article {
				title = def.Title
			}
		}
		if title != "" {
			y += 8
			DrawStringTop(c, Small, "›  "+fitText(Small, title, w-40), x0, y, 0)
			y += Small.Line + 2
		}
		if b.Article != "" {
			d.hits = append(d.hits, cardHit{image.Rect(x0, top, x1, y), open(b.Article)})
		}
	case "question":
		if q := b.Question; q != "" && q != card.Title {
			y = WrapDrawMax(c, Body, q, x0, y, w, 0, 4)
		}
		if ans := answerOf(card); ans != "" {
			y = WrapDrawMax(c, Small, "You answered: "+ans, x0, y+4, w, 0, 2)
			break
		}
		y += 10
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
			d.hits = append(d.hits, cardHit{box.Inset(-6), act})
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
		for _, ch := range b.Choices {
			ch := ch
			choose(ch, func() { answer(ch, "") })
		}
		if b.AllowText || len(b.Choices) == 0 {
			choose("Write…", func() {
				kb := NewKeyboard(a, fitText(H2, card.Title, a.W-80), func(text string) {
					if text != "" {
						answer("", text)
					}
				})
				kb.Sentence = true
				a.ShowModal(kb)
			})
		}
		y += Small.Line + 24
	case "weather":
		y = drawWeather(c, &b, x0, x1, y+4)
	default: // "brief", and any kind this build does not know
		text := b.Text
		if text == "" {
			text = card.Text
		}
		y = WrapDrawMax(c, Body, text, x0, y, w, 0, 9)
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
