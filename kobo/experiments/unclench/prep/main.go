// prep converts howtounclench.com into the reader's block document
// (assets/doc.json) plus pre-scaled images (assets/img/*.dat — JPEG bytes
// under an extension Nickel won't import as a book; see FIELD-NOTES.md). Run from the
// experiment dir: go run ./prep [-src cache/index.html]
//
// It is a one-off scraper for one essay, but the shape it produces — see
// doc/doc.go — is the thing that generalises: everything the reader draws is
// a Block, and every web interaction was either mapped to a Block the reader
// understands or dropped on purpose (audio, forms, playback).
package main

import (
	"bytes"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/net/html"

	"unclench/doc"
)

const (
	site = "https://howtounclench.com"

	// Display geometry shared with the reader (layout.go): the text column
	// and the wide-figure width. Images are scaled to these once, here, so
	// the ARM binary never resamples.
	textW     = 900
	wideW     = 1136
	boxInset  = 40
	maxH      = 1100
	portraitW = 200
)

var (
	cacheDir  = "prep/cache"
	assetsDir = "assets"
)

type conv struct {
	d        *doc.Doc
	detourN  int
	levelN   int
	imgSeen  map[string]string // src → asset path
	practice map[string]*html.Node
}

func main() {
	src := flag.String("src", "", "local HTML file instead of fetching")
	flag.Parse()
	os.MkdirAll(cacheDir, 0o755)
	os.MkdirAll(filepath.Join(assetsDir, "img"), 0o755)

	var page []byte
	var err error
	if *src != "" {
		page, err = os.ReadFile(*src)
	} else {
		page, err = fetch(site + "/")
	}
	if err != nil {
		log.Fatal(err)
	}
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		log.Fatal(err)
	}

	c := &conv{
		d:        &doc.Doc{Flows: map[string][]doc.Block{}, Notes: map[string][]doc.Run{}},
		imgSeen:  map[string]string{},
		practice: map[string]*html.Node{},
	}
	// Practice panels live outside <main>; index them by id first.
	for _, n := range findAll(root, func(n *html.Node) bool { return attr(n, "data-protocol-practice") != "" }) {
		c.practice[attr(n, "data-protocol-practice")] = n
	}
	article := find(root, func(n *html.Node) bool { return n.Data == "article" && attr(n, "id") == "essay" })
	if article == nil {
		log.Fatal("no <article id=essay>")
	}
	var main []doc.Block
	c.walk(article, &sink{out: &main, flow: "main"})
	c.d.Flows["main"] = main

	if err := c.d.Save(filepath.Join(assetsDir, "doc.json")); err != nil {
		log.Fatal(err)
	}
	words := 0
	for _, bs := range c.d.Flows {
		for _, b := range bs {
			for _, r := range b.Runs {
				words += len(strings.Fields(r.T))
			}
		}
	}
	fmt.Printf("wrote %s: %d flows, %d blocks in main, %d notes, %d images, ~%d words\n",
		filepath.Join(assetsDir, "doc.json"), len(c.d.Flows), len(main), len(c.d.Notes), len(c.imgSeen), words)
}

// ------------------------------------------------------------------ walk

// sink is where blocks go, plus the inherited context (callout box, list
// indent, quote mode).
type sink struct {
	out    *[]doc.Block
	flow   string
	box    bool
	quote  bool
	indent int
}

func (s *sink) add(b doc.Block) {
	if s.box {
		b.Box = true
	}
	if s.indent > 0 && b.Indent == 0 {
		b.Indent = s.indent
	}
	*s.out = append(*s.out, b)
}

func (s *sink) child() *sink { cp := *s; return &cp }

func (c *conv) walk(n *html.Node, s *sink) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.node(ch, s)
	}
}

func (c *conv) node(n *html.Node, s *sink) {
	if n.Type != html.ElementNode {
		if n.Type == html.TextNode && strings.TrimSpace(n.Data) != "" {
			// stray inline text at block level (rare) — wrap in a paragraph
			c.para(n.Parent, s, doc.P, n)
		}
		return
	}
	cls := attr(n, "class")
	has := func(k string) bool { return strings.Contains(" "+cls+" ", " "+k+" ") }
	switch n.Data {
	case "script", "style", "svg", "nav", "form", "button", "audio", "input", "label", "select", "noscript", "footer":
		return
	case "header":
		if has("essay-header") {
			c.header(n, s)
			return
		}
		c.walk(n, s)
	case "h1", "h2", "h3", "h4":
		runs := c.inline(n)
		if isEmpty(runs) {
			return
		}
		s.add(doc.Block{Type: n.Data, Runs: runs})
	case "p":
		if has("visually-hidden") || has("essay-audio__status") || has("form-note") || has("form-status") ||
			has("character-carousel__noscript") || has("essay-audio-preview__track") || has("protocol-stack-hint") {
			return
		}
		t := doc.P
		if has("thesis-pullout") {
			t = doc.Pullout
		} else if s.quote {
			t = doc.Quote
		}
		c.para(n, s, t, nil)
	case "blockquote":
		q := s.child()
		q.quote = true
		c.walk(n, q)
	case "hr":
		s.add(doc.Block{Type: doc.Rule})
	case "ol", "ul":
		c.list(n, s, n.Data == "ol")
	case "table":
		c.table(n, s)
	case "figure":
		c.figure(n, s)
	case "img":
		c.image(n, s, has("essay-figure--wide"), nil)
	case "aside":
		if has("essay-marginalia") {
			c.note(n)
			return
		}
		if has("callout") {
			b := s.child()
			b.box = true
			c.walk(n, b)
			return
		}
		c.walk(n, s)
	case "details":
		if has("theory-detour") {
			c.detour(n, s)
			return
		}
		c.walk(n, s)
	case "section":
		if has("workshop") || has("essay-endnotes") || has("essay-audio") {
			return
		}
		c.walk(n, s)
	case "div":
		if has("character-carousel") {
			c.carousel(n, s)
			return
		}
		if has("protocol-deck") {
			c.deck([]*html.Node{n}, s)
			return
		}
		if has("publish-rule") || has("essay-audio-preview") || has("cohort-cta") || has("cohort-summary") ||
			has("essay-spotify-player") {
			return
		}
		c.walk(n, s)
	case "iframe":
		if attr(n, "data-essay-module") != "" || has("essay-module") {
			c.widget(n, s)
		}
	default:
		c.walk(n, s)
	}
}

func (c *conv) header(n *html.Node, s *sink) {
	if h := find(n, tag("h1")); h != nil {
		c.d.Title = text(h)
	}
	if by := find(n, func(n *html.Node) bool { return n.Data == "div" && attr(n, "class") == "byline" }); by != nil {
		c.d.Byline = text(by)
	}
	// The prelude + vignette are inside the header on this page.
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && ch.Data == "div" && strings.Contains(attr(ch, "class"), "intro-prelude") {
			c.walk(ch, s)
		}
	}
}

func (c *conv) para(n *html.Node, s *sink, typ string, only *html.Node) {
	var runs []doc.Run
	if only != nil {
		runs = []doc.Run{{T: only.Data}}
	} else {
		runs = c.inline(n)
	}
	runs = tidy(runs)
	if isEmpty(runs) {
		return
	}
	s.add(doc.Block{Type: typ, Runs: runs})
}

// ---------------------------------------------------------------- inline

// inline flattens an element's inline content into styled runs.
func (c *conv) inline(n *html.Node) []doc.Run {
	var out []doc.Run
	var rec func(n *html.Node, b, i bool, link string)
	rec = func(n *html.Node, b, i bool, link string) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			switch ch.Type {
			case html.TextNode:
				out = append(out, doc.Run{T: ch.Data, B: b, I: i, Link: link})
			case html.ElementNode:
				cls := attr(ch, "class")
				switch ch.Data {
				case "strong", "b":
					rec(ch, true, i, link)
				case "em", "i":
					rec(ch, b, true, link)
				case "a":
					rec(ch, b, i, attr(ch, "href"))
				case "br":
					out = append(out, doc.Run{T: "\n"})
				case "sup":
					if strings.Contains(cls, "margin-reference") {
						if a := find(ch, func(n *html.Node) bool { return strings.Contains(attr(n, "class"), "margin-reference__inline") }); a != nil {
							id := strings.TrimPrefix(attr(a, "href"), "#margin-note-")
							out = append(out, doc.Run{Note: id})
						}
						continue
					}
					if strings.Contains(cls, "essay-marginalia__number") {
						continue
					}
					rec(ch, b, i, link)
				case "svg", "script", "style", "button", "img", "video", "audio", "iframe":
					continue
				default:
					rec(ch, b, i, link)
				}
			}
		}
	}
	rec(n, false, false, "")
	return tidy(out)
}

var ws = regexp.MustCompile(`[ \t\r\n\x{00a0}]+`)

// The Go fonts stop at Latin Extended-A; fold the Pāli under-dots to
// plain letters rather than render tofu.
var fold = strings.NewReplacer("ṇ", "n", "ṭ", "t", "ḍ", "d", "ṃ", "m", "ṅ", "n", "ñ", "ñ", "ḥ", "h", "ṣ", "s", "ś", "s")

// tidy collapses whitespace, drops empties, trims the paragraph ends and
// merges neighbouring runs with identical style.
func tidy(runs []doc.Run) []doc.Run {
	var out []doc.Run
	for _, r := range runs {
		if r.Note != "" {
			// a note ref binds to the preceding word: drop any space before it
			if len(out) > 0 && out[len(out)-1].Note == "" {
				out[len(out)-1].T = strings.TrimRight(out[len(out)-1].T, " ")
			}
			out = append(out, r)
			continue
		}
		if r.T == "\n" {
			out = append(out, r)
			continue
		}
		t := fold.Replace(ws.ReplaceAllString(r.T, " "))
		if t == "" {
			continue
		}
		if len(out) > 0 {
			p := &out[len(out)-1]
			if p.Note == "" && p.T != "\n" && p.B == r.B && p.I == r.I && p.Link == r.Link {
				p.T += t
				continue
			}
			if p.Note != "" || p.T == "\n" {
				t = strings.TrimLeft(t, " ")
				if t == "" {
					continue
				}
			}
		} else {
			t = strings.TrimLeft(t, " ")
			if t == "" {
				continue
			}
		}
		out = append(out, doc.Run{T: t, B: r.B, I: r.I, Link: r.Link})
	}
	// trim the tail
	for len(out) > 0 {
		p := &out[len(out)-1]
		if p.Note != "" {
			break
		}
		if p.T == "\n" {
			out = out[:len(out)-1]
			continue
		}
		p.T = strings.TrimRight(p.T, " ")
		if p.T == "" {
			out = out[:len(out)-1]
			continue
		}
		break
	}
	return out
}

func isEmpty(runs []doc.Run) bool {
	for _, r := range runs {
		if strings.TrimSpace(r.T) != "" && r.T != "\n" {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- blocks

func (c *conv) list(n *html.Node, s *sink, ordered bool) {
	i := 0
	for li := n.FirstChild; li != nil; li = li.NextSibling {
		if li.Type != html.ElementNode || li.Data != "li" {
			continue
		}
		i++
		marker := "–"
		if ordered {
			marker = fmt.Sprintf("%d.", i)
		}
		// An li is either inline content or a sequence of <p>/<ul>; flatten
		// to Li blocks — the marker goes on the first.
		first := true
		emit := func(runs []doc.Run) {
			runs = tidy(runs)
			if isEmpty(runs) {
				return
			}
			b := doc.Block{Type: doc.Li, Runs: runs, Indent: s.indent + 1}
			if first {
				b.Marker = marker
				first = false
			}
			*s.out = append(*s.out, withBox(b, s.box))
		}
		var pending []doc.Run
		for ch := li.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode && (ch.Data == "p") {
				emit(pending)
				pending = nil
				emit(c.inline(ch))
			} else if ch.Type == html.ElementNode && (ch.Data == "ul" || ch.Data == "ol") {
				emit(pending)
				pending = nil
				sub := s.child()
				sub.indent = s.indent + 1
				c.list(ch, sub, ch.Data == "ol")
			} else {
				pending = append(pending, c.inlineOf(ch)...)
			}
		}
		emit(pending)
	}
}

// inlineOf returns runs for a single node (text or element).
func (c *conv) inlineOf(n *html.Node) []doc.Run {
	if n.Type == html.TextNode {
		return []doc.Run{{T: n.Data}}
	}
	// inline() walks the children of its argument, so wrap a detached copy
	wrap := &html.Node{Type: html.ElementNode, Data: "span"}
	wrap.AppendChild(cloneShallow(n))
	return c.inline(wrap)
}

func cloneShallow(n *html.Node) *html.Node {
	cp := &html.Node{Type: n.Type, Data: n.Data, Attr: n.Attr}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		cp.AppendChild(cloneShallow(ch))
	}
	return cp
}

func withBox(b doc.Block, box bool) doc.Block {
	if box {
		b.Box = true
	}
	return b
}

func (c *conv) table(n *html.Node, s *sink) {
	var rows [][][]doc.Run
	for _, tr := range findAll(n, tag("tr")) {
		var row [][]doc.Run
		for cell := tr.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type == html.ElementNode && (cell.Data == "td" || cell.Data == "th") {
				runs := c.inline(cell)
				if cell.Data == "th" {
					for i := range runs {
						runs[i].B = true
					}
				}
				row = append(row, runs)
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	if len(rows) > 0 {
		s.add(doc.Block{Type: doc.Table, Rows: rows})
	}
}

func (c *conv) note(n *html.Node) {
	id := attr(n, "data-margin-id")
	if id == "" {
		return
	}
	runs := c.inline(n)
	if _, ok := c.d.Notes[id]; !ok {
		c.d.NoteOrder = append(c.d.NoteOrder, id)
	}
	c.d.Notes[id] = runs
}

func (c *conv) figure(n *html.Node, s *sink) {
	cls := attr(n, "class")
	has := func(k string) bool { return strings.Contains(cls, k) }
	cap := find(n, tag("figcaption"))
	var caption []doc.Run
	if cap != nil {
		caption = c.inline(cap)
	}
	switch {
	case find(n, func(n *html.Node) bool { return n.Data == "iframe" && attr(n, "data-essay-module") != "" }) != nil:
		c.widget(find(n, tag("iframe")), s)
	case has("history-timeline"):
		for _, li := range findAll(n, tag("li")) {
			img := find(li, tag("img"))
			node := &doc.Node{Name: text(find(li, tag("h4"))), Time: text(find(li, tag("time"))), Text: text(find(li, tag("p")))}
			if img != nil {
				node.Src, node.W, node.H = c.asset(attr(img, "src"), portraitW, portraitW)
			}
			s.add(doc.Block{Type: doc.Timeline, Node: node})
		}
	case has("essay-figure--protocols"):
		// the figure stacks two decks of five (the second behind a "view all"
		// disclosure) — one Deck block of ten on the device
		c.deck(findAll(n, class("protocol-deck")), s)
	case has("essay-figure--youtube"):
		img := find(n, tag("img"))
		title := ""
		if b := find(n, func(n *html.Node) bool { return attr(n, "data-youtube-title") != "" }); b != nil {
			title = attr(b, "data-youtube-title")
		}
		b := doc.Block{Type: doc.Video, Title: title, Caption: caption}
		if img != nil {
			b.Src, b.W, b.H = c.asset(attr(img, "src"), textW, maxH)
			b.Alt = attr(img, "alt")
		}
		s.add(b)
	case find(n, tag("video")) != nil:
		v := find(n, tag("video"))
		b := doc.Block{Type: doc.Video, Caption: caption, Alt: attr(v, "aria-label")}
		if p := attr(v, "poster"); p != "" {
			b.Src, b.W, b.H = c.asset(p, textW, maxH)
		}
		s.add(b)
	case has("essay-figure--spotify"):
		title := attr(find(n, tag("iframe")), "title")
		s.add(doc.Block{Type: doc.Meta, Runs: []doc.Run{{T: "Podcast episode (Spotify, not on the device): " + strings.TrimSuffix(title, " on Spotify")}}})
	case find(n, tag("img")) != nil:
		// theme-capture pairs: take the light one only
		var img *html.Node
		for _, im := range findAll(n, tag("img")) {
			if strings.Contains(attr(im, "class"), "theme-capture--dark") {
				continue
			}
			img = im
			break
		}
		if img != nil {
			c.image(img, s, has("essay-figure--wide"), caption)
		}
	default:
		c.walk(n, s)
	}
}

func (c *conv) image(img *html.Node, s *sink, wide bool, caption []doc.Run) {
	w := textW
	if wide {
		w = wideW
	}
	if s.box { // inside a callout: fit the inset column
		w = textW - boxInset
	}
	src, iw, ih := c.asset(attr(img, "src"), w, maxH)
	if src == "" {
		return
	}
	s.add(doc.Block{Type: doc.Img, Src: src, W: iw, H: ih, Alt: attr(img, "alt"), Caption: caption})
}

func (c *conv) widget(n *html.Node, s *sink) {
	src := attr(n, "src")
	id := ""
	switch {
	case strings.Contains(src, "perceived-optionality"):
		id = "optionality"
	case strings.Contains(src, "clench-upstream-map"):
		id = "upstream"
	default:
		log.Printf("unknown embed %s — dropped", src)
		return
	}
	s.add(doc.Block{Type: doc.Widget, ID: id, Title: attr(n, "title")})
}

func (c *conv) detour(n *html.Node, s *sink) {
	c.detourN++
	id := fmt.Sprintf("detour-%d", c.detourN)
	title := text(find(n, class("theory-detour__title")))
	desc := text(find(n, class("theory-detour__description")))
	meta := text(find(n, class("theory-detour__meta")))
	var body []doc.Block
	body = append(body, doc.Block{Type: doc.H3, Runs: []doc.Run{{T: title}}})
	body = append(body, doc.Block{Type: doc.Meta, Runs: []doc.Run{{T: meta}}})
	if b := find(n, class("theory-detour__body")); b != nil {
		c.walk(b, &sink{out: &body, flow: id})
	}
	c.d.Flows[id] = body
	s.add(doc.Block{Type: doc.Detour, ID: id, Title: title, Desc: desc, Info: meta})
}

func (c *conv) carousel(n *html.Node, s *sink) {
	c.levelN++
	var tabs []doc.Tab
	imgs := map[string]*html.Node{}
	for _, im := range findAll(n, func(n *html.Node) bool { return n.Data == "img" && attr(n, "data-character-image") != "" }) {
		imgs[attr(im, "data-character-image")] = im
	}
	stories := map[string]*html.Node{}
	for _, st := range findAll(n, func(n *html.Node) bool { return attr(n, "data-character-story") != "" }) {
		stories[attr(st, "data-character-story")] = st
	}
	cover := doc.Block{Type: doc.Carousel, ID: fmt.Sprintf("carousel-%d", c.levelN)}
	for _, b := range findAll(n, func(n *html.Node) bool { return n.Data == "button" && attr(n, "data-character-tab") != "" }) {
		idx := attr(b, "data-character-tab")
		num := text(find(b, class("character-carousel__tab-number")))
		name := text(find(b, class("character-carousel__tab-name")))
		flow := fmt.Sprintf("level-%d-%s", c.levelN, idx)
		var body []doc.Block
		title := name
		if st := stories[idx]; st != nil {
			if h := find(st, tag("h4")); h != nil {
				title = text(h)
			}
		}
		body = append(body, doc.Block{Type: doc.H3, Runs: []doc.Run{{T: title}}})
		if im := imgs[idx]; im != nil {
			src, w, h := c.asset(attr(im, "src"), textW, maxH)
			body = append(body, doc.Block{Type: doc.Img, Src: src, W: w, H: h, Alt: attr(im, "alt")})
			if idx == "0" {
				cover.Src, cover.W, cover.H = src, w, h
			}
		}
		if st := stories[idx]; st != nil {
			if copy := find(st, class("character-carousel__story-copy")); copy != nil {
				c.walk(copy, &sink{out: &body, flow: flow})
			}
		}
		c.d.Flows[flow] = body
		tabs = append(tabs, doc.Tab{Label: num + " " + name, Title: title, Flow: flow})
	}
	cover.Tabs = tabs
	cover.Title = "Five levels of unclenching"
	s.add(cover)
}

func (c *conv) deck(decks []*html.Node, s *sink) {
	var cards []doc.Card
	var buttons []*html.Node
	for _, d := range decks {
		buttons = append(buttons, findAll(d, func(n *html.Node) bool { return n.Data == "button" && attr(n, "data-protocol-id") != "" })...)
	}
	for _, b := range buttons {
		id := attr(b, "data-protocol-id")
		title := ""
		sub := ""
		if t := find(b, class("protocol-card-title")); t != nil {
			title = text(t)
			if st := find(t, class("protocol-card-subtitle")); st != nil {
				sub = text(st)
				title = strings.TrimSpace(strings.TrimSuffix(title, sub))
			}
		}
		flow := "card-" + id
		if _, ok := c.d.Flows[flow]; !ok {
			c.d.Flows[flow] = c.practicePage(id)
		}
		cards = append(cards, doc.Card{ID: id, Title: strings.TrimSpace(title), Sub: sub, Flow: flow})
	}
	s.add(doc.Block{Type: doc.Deck, Cards: cards, Title: "Guided unclenching practices"})
}

// practicePage builds the flow for one practice panel (the overlay the web
// page opens when a deck card is tapped).
func (c *conv) practicePage(id string) []doc.Block {
	p := c.practice[id]
	var out []doc.Block
	if p == nil {
		out = append(out, doc.Block{Type: doc.H2, Runs: []doc.Run{{T: id}}})
		return out
	}
	if h := find(p, tag("h2")); h != nil {
		out = append(out, doc.Block{Type: doc.H2, Runs: []doc.Run{{T: text(h)}}})
	}
	meta := []string{}
	if cat := find(p, class("protocol-practice-category")); cat != nil {
		meta = append(meta, text(cat))
	}
	if tags := find(p, class("protocol-practice-tags")); tags != nil {
		for _, sp := range findAll(tags, tag("span")) {
			meta = append(meta, text(sp))
		}
	}
	if len(meta) > 0 {
		out = append(out, doc.Block{Type: doc.Meta, Runs: []doc.Run{{T: strings.Join(meta, "  ·  ")}}})
	}
	if ol := find(p, class("protocol-practice-oneliner")); ol != nil {
		out = append(out, doc.Block{Type: doc.Pullout, Runs: c.inline(ol)})
	}
	if find(p, tag("audio")) != nil {
		out = append(out, doc.Block{Type: doc.Meta, Runs: []doc.Run{{T: "Guided audio practice — listen on howtounclench.com (no audio on the device)"}}})
	}
	if secs := find(p, class("protocol-practice-sections")); secs != nil {
		c.walk(secs, &sink{out: &out, flow: "card-" + id})
	}
	if res := find(p, class("protocol-practice-research")); res != nil {
		out = append(out, doc.Block{Type: doc.H3, Runs: []doc.Run{{T: "Research & literature"}}})
		for _, st := range findAll(res, class("protocol-study")) {
			var runs []doc.Run
			if pp := find(st, tag("p")); pp != nil {
				for ch := pp.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type == html.ElementNode && ch.Data == "strong" {
						runs = append(runs, doc.Run{T: text(ch), B: true})
					} else if ch.Type == html.ElementNode && ch.Data == "span" {
						runs = append(runs, doc.Run{T: " — " + text(ch), I: true})
					}
				}
			}
			runs = tidy(runs)
			if !isEmpty(runs) {
				out = append(out, doc.Block{Type: doc.Li, Marker: "–", Indent: 1, Runs: runs})
			}
		}
	}
	return out
}

// ---------------------------------------------------------------- assets

// asset fetches an image, scales it to fit maxW×maxH and stores a JPEG in
// assets/img. Returns the asset-relative path and the scaled size.
func (c *conv) asset(src string, maxW, maxH int) (string, int, int) {
	if src == "" {
		return "", 0, 0
	}
	key := fmt.Sprintf("%s@%dx%d", src, maxW, maxH)
	if p, ok := c.imgSeen[key]; ok {
		if dims, ok := dimSeen[p]; ok {
			return p, dims[0], dims[1]
		}
	}
	url := src
	if strings.HasPrefix(src, "/") {
		url = site + src
	}
	raw, err := fetch(url)
	if err != nil {
		log.Printf("image %s: %v", src, err)
		return "", 0, 0
	}
	base := filepath.Base(strings.SplitN(src, "?", 2)[0])
	name := strings.TrimSuffix(base, filepath.Ext(base))
	var img image.Image
	if strings.HasSuffix(strings.ToLower(base), ".svg") {
		img, err = rasterSVG(raw, name)
	} else {
		img, _, err = image.Decode(bytes.NewReader(raw))
	}
	if err != nil {
		log.Printf("decode %s: %v", src, err)
		return "", 0, 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := 1.0
	if w > maxW {
		scale = float64(maxW) / float64(w)
	}
	if float64(h)*scale > float64(maxH) {
		scale = float64(maxH) / float64(h)
	}
	nw, nh := int(float64(w)*scale+0.5), int(float64(h)*scale+0.5)
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	// flatten transparency onto white (the page is white; JPEG has no alpha)
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	// JPEG bytes, but NOT named .jpg: Nickel imports every image it can see,
	// including inside .adds/, and each one shows up in the library as a book.
	out := fmt.Sprintf("img/%s-%d.dat", name, maxW)
	f, err := os.Create(filepath.Join(assetsDir, out))
	if err != nil {
		log.Fatal(err)
	}
	jpeg.Encode(f, dst, &jpeg.Options{Quality: 86})
	f.Close()
	c.imgSeen[key] = out
	dimSeen[out] = [2]int{nw, nh}
	return out, nw, nh
}

var dimSeen = map[string][2]int{}

// rasterSVG uses macOS QuickLook to render an SVG (no Go SVG rasterizer).
func rasterSVG(raw []byte, name string) (image.Image, error) {
	dir := filepath.Join(cacheDir, "svg")
	os.MkdirAll(dir, 0o755)
	svgPath := filepath.Join(dir, name+".svg")
	if err := os.WriteFile(svgPath, raw, 0o644); err != nil {
		return nil, err
	}
	cmd := exec.Command("qlmanage", "-t", "-s", "1600", "-o", dir, svgPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("qlmanage: %v: %s", err, out)
	}
	f, err := os.Open(svgPath + ".png")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return trimWhite(img), nil
}

// trimWhite crops away the (transparent/white) padding QuickLook adds to
// make its thumbnail square.
func trimWhite(img image.Image) image.Image {
	b := img.Bounds()
	blank := func(x, y int) bool {
		r, g, bb, a := img.At(x, y).RGBA()
		return a < 0x1000 || (r > 0xf000 && g > 0xf000 && bb > 0xf000)
	}
	x0, y0, x1, y1 := b.Max.X, b.Max.Y, b.Min.X, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if !blank(x, y) {
				if x < x0 {
					x0 = x
				}
				if x > x1 {
					x1 = x
				}
				if y < y0 {
					y0 = y
				}
				if y > y1 {
					y1 = y
				}
			}
		}
	}
	if x1 <= x0 || y1 <= y0 {
		return img
	}
	pad := 24
	r := image.Rect(x0-pad, y0-pad, x1+pad+1, y1+pad+1).Intersect(b)
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Over)
	return dst
}

func fetch(url string) ([]byte, error) {
	name := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(strings.TrimPrefix(url, site), "_")
	if name == "" || name == "_" {
		name = "index.html"
	}
	path := filepath.Join(cacheDir, name)
	if data, err := os.ReadFile(path); err == nil {
		return data, nil
	}
	log.Printf("GET %s", url)
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	os.WriteFile(path, data, 0o644)
	return data, nil
}

// ------------------------------------------------------------- html utils

func attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func tag(name string) func(*html.Node) bool {
	return func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == name }
}

func class(k string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		return n.Type == html.ElementNode && strings.Contains(" "+attr(n, "class")+" ", " "+k+" ")
	}
}

func find(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if n == nil {
		return nil
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if pred(ch) {
			return ch
		}
		if r := find(ch, pred); r != nil {
			return r
		}
	}
	return nil
}

func findAll(n *html.Node, pred func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var rec func(n *html.Node)
	rec = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if pred(ch) {
				out = append(out, ch)
				continue // don't descend into a match
			}
			rec(ch)
		}
	}
	rec(n)
	return out
}

// text is the whitespace-collapsed text content of a node.
func text(n *html.Node) string {
	if n == nil {
		return ""
	}
	var sb strings.Builder
	var rec func(n *html.Node)
	rec = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.TextNode {
				sb.WriteString(ch.Data)
			} else if ch.Type == html.ElementNode && ch.Data == "br" {
				sb.WriteString(" ")
			} else if ch.Type == html.ElementNode && ch.Data != "svg" && ch.Data != "script" && ch.Data != "style" {
				rec(ch)
			}
		}
	}
	rec(n)
	return strings.TrimSpace(ws.ReplaceAllString(sb.String(), " "))
}
