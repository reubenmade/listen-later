// Command prep turns an EPUB into assets/book.json: the paper book's text as
// paragraph blocks, with the print edition's page breaks kept as character
// offsets inside the blocks. Those page breaks are what let "I'm on p.143"
// land on an exact paragraph.
//
//	go run ./prep <book.epub> [out.json]
//
// The output holds the whole text of a book the owner bought: it is
// git-ignored and shipped to the device by deploy.files, never committed.
package main

import (
	"archive/zip"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

type Book struct {
	Title    string            `json:"title"`
	Author   string            `json:"author"`
	Chapters []Chapter         `json:"chapters"`
	Blocks   []Block           `json:"blocks"`
	Notes    map[string]string `json:"notes"` // endnote id -> text
	Pages    []string          `json:"pages"` // page labels in reading order
}

type Chapter struct {
	N     int    `json:"n"` // 0 = introduction
	Title string `json:"title"`
	Part  string `json:"part,omitempty"`
	First int    `json:"first"` // first block
	Page  string `json:"page"`  // label of the page it opens on
}

// Block kinds: h (chapter title), part, sub (subhead), p, quote, li, break,
// caption.
type Block struct {
	K     string    `json:"k"`
	Ch    int       `json:"ch"`
	T     string    `json:"t"`
	Pg    []PageAt  `json:"pg,omitempty"`    // page breaks inside this block
	Notes []NoteRef `json:"notes,omitempty"` // endnote markers
}

type PageAt struct {
	At   int    `json:"at"` // byte offset into T where the page starts
	Page string `json:"page"`
}

type NoteRef struct {
	At  int    `json:"at"`
	ID  string `json:"id"`
	Num string `json:"num"`
}

var (
	pageID       = regexp.MustCompile(`^page([0-9ivxlc]+)$`)
	selfClosingA = regexp.MustCompile(`<a(\s[^>]*?)\s*/>`)
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: prep <book.epub> [out.json]")
	}
	out := "assets/book.json"
	if len(os.Args) > 2 {
		out = os.Args[2]
	}
	zr, err := zip.OpenReader(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) []byte {
		f := files[name]
		if f == nil {
			log.Fatalf("missing %s", name)
		}
		r, _ := f.Open()
		defer r.Close()
		b, _ := io.ReadAll(r)
		return b
	}

	// container -> opf -> spine
	var cont struct {
		Rootfiles []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	xml.Unmarshal(read("META-INF/container.xml"), &cont)
	opfPath := cont.Rootfiles[0].Path
	var opf struct {
		Title   string `xml:"metadata>title"`
		Creator string `xml:"metadata>creator"`
		Items   []struct {
			ID   string `xml:"id,attr"`
			Href string `xml:"href,attr"`
		} `xml:"manifest>item"`
		Spine []struct {
			IDRef  string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"spine>itemref"`
	}
	if err := xml.Unmarshal(read(opfPath), &opf); err != nil {
		log.Fatal(err)
	}
	dir := path.Dir(opfPath)
	href := map[string]string{}
	for _, it := range opf.Items {
		href[it.ID] = path.Join(dir, it.Href)
	}

	p := &parser{book: &Book{Title: opf.Title, Author: opf.Creator, Notes: map[string]string{}}, ch: -1}
	for _, s := range opf.Spine {
		if s.Linear == "no" {
			continue
		}
		name := href[s.IDRef]
		// <a id="page43"/> is XHTML; an HTML parser reads it as an open <a>
		// that swallows the text after it and gets cloned on the next link.
		src := selfClosingA.ReplaceAllString(string(read(name)), "<a$1></a>")
		root, err := html.Parse(strings.NewReader(src))
		if err != nil {
			log.Fatal(err)
		}
		switch {
		case strings.Contains(name, "_en01"):
			p.endnotes(root)
		case strings.Contains(name, "_pt"), strings.Contains(name, "_fm01"),
			strings.Contains(name, "_ch"), strings.Contains(name, "_bm01"):
			p.walk(root)
		}
		p.flushPages()
	}
	p.flushPages()

	b, _ := json.Marshal(p.book)
	os.MkdirAll(path.Dir(out), 0o755)
	if err := os.WriteFile(out, b, 0o644); err != nil {
		log.Fatal(err)
	}
	words := 0
	for _, bl := range p.book.Blocks {
		words += len(strings.Fields(bl.T))
	}
	fmt.Printf("%s: %d chapters, %d blocks, %d pages, %d notes, %d words\n",
		out, len(p.book.Chapters), len(p.book.Blocks), len(p.book.Pages), len(p.book.Notes), words)
}

type parser struct {
	book    *Book
	ch      int
	part    string
	cur     *Block   // block being filled
	pending []string // page breaks seen outside a block: attach to the next one
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, prefix string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (p *parser) page(label string) {
	p.book.Pages = append(p.book.Pages, label)
	if p.cur != nil {
		p.cur.Pg = append(p.cur.Pg, PageAt{At: len(p.cur.T), Page: label})
		return
	}
	p.pending = append(p.pending, label)
}

// flushPages gives page breaks that fell between blocks to the next block
// (or, at the end of a file, the last one).
func (p *parser) flushPages() {}

func (p *parser) open(kind string) {
	p.cur = &Block{K: kind, Ch: p.ch}
	for _, l := range p.pending {
		p.cur.Pg = append(p.cur.Pg, PageAt{At: 0, Page: l})
	}
	p.pending = nil
}

func (p *parser) close() {
	b := p.cur
	p.cur = nil
	if b == nil {
		return
	}
	b.T = strings.TrimRight(b.T, " ")
	if strings.TrimSpace(b.T) == "" && b.K != "break" {
		// keep its page breaks for the next block
		for _, pg := range b.Pg {
			p.pending = append(p.pending, pg.Page)
		}
		return
	}
	for i := range b.Pg {
		if b.Pg[i].At > len(b.T) {
			b.Pg[i].At = len(b.T)
		}
	}
	p.book.Blocks = append(p.book.Blocks, *b)
}

func blockKind(n *html.Node) string {
	cls := attr(n, "class")
	switch {
	case n.Data == "h2" && strings.HasPrefix(cls, "partNumber"):
		return "part"
	case n.Data == "h2":
		return "h"
	case n.Data == "li":
		return "li"
	case n.Data != "p":
		return ""
	case strings.HasPrefix(cls, "chapterHead"), strings.HasPrefix(cls, "boxTitle"),
		strings.HasPrefix(cls, "extractHead"), strings.HasPrefix(cls, "boxHead"):
		return "sub"
	case strings.HasPrefix(cls, "spaceBreak"):
		return "break"
	case strings.HasPrefix(cls, "extract"):
		return "quote"
	case strings.HasPrefix(cls, "caption"):
		return "caption"
	case strings.HasPrefix(cls, "centerImage"):
		return "img"
	}
	return "p"
}

func (p *parser) walk(n *html.Node) {
	if n.Type == html.ElementNode {
		if n.Data == "a" {
			if m := pageID.FindStringSubmatch(attr(n, "id")); m != nil {
				p.page(m[1])
			}
		}
		if n.Data == "span" && hasClass(n, "xrefInternal") && p.cur != nil {
			id := ""
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && c.Data == "a" {
					if h := attr(c, "href"); strings.Contains(h, "#en_des_") {
						id = h[strings.Index(h, "#en_des_")+8:]
					}
				}
			}
			p.cur.Notes = append(p.cur.Notes, NoteRef{At: len(strings.TrimRight(p.cur.T, " ")), ID: id, Num: strings.TrimSpace(textOf(n))})
			return
		}
		if n.Data == "span" && hasClass(n, "footnoteRef") {
			return
		}
		if k := blockKind(n); k != "" {
			if k == "img" {
				return
			}
			if p.cur != nil { // nested block (li > p): fold into the outer one
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					p.walk(c)
				}
				return
			}
			switch k {
			case "part":
				p.part = strings.Join(strings.Fields(textOf(n)), " ")
			case "h":
				p.ch++
				pg := ""
				if len(p.pending) > 0 {
					pg = p.pending[len(p.pending)-1]
				} else if len(p.book.Pages) > 0 {
					pg = p.book.Pages[len(p.book.Pages)-1]
				}
				p.book.Chapters = append(p.book.Chapters, Chapter{
					N: p.ch, Title: strings.Join(strings.Fields(textOf(n)), " "),
					Part: p.part, First: len(p.book.Blocks), Page: pg,
				})
			}
			p.open(k)
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				p.walk(c)
			}
			if k == "part" {
				// the part title belongs to the next chapter
				p.cur.Ch = p.ch + 1
			}
			p.close()
			return
		}
		if n.Data == "br" && p.cur != nil {
			p.cur.T += " "
		}
	}
	if n.Type == html.TextNode && p.cur != nil {
		t := strings.Join(strings.Fields(n.Data), " ")
		if t == "" {
			if strings.TrimSpace(n.Data) != n.Data && !strings.HasSuffix(p.cur.T, " ") && p.cur.T != "" {
				p.cur.T += " "
			}
			return
		}
		lead := len(n.Data) > 0 && strings.ContainsRune(" \n\t", rune(n.Data[0]))
		if lead && p.cur.T != "" && !strings.HasSuffix(p.cur.T, " ") {
			p.cur.T += " "
		}
		p.cur.T += t
		last := n.Data[len(n.Data)-1]
		if last == ' ' || last == '\n' || last == '\t' {
			p.cur.T += " "
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.walk(c)
	}
}

func textOf(n *html.Node) string {
	var sb strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return sb.String()
}

// endnotes collects <p class="endnote"> bodies keyed by their en_des_ id.
func (p *parser) endnotes(n *html.Node) {
	if n.Type == html.ElementNode && n.Data == "p" && hasClass(n, "endnote") {
		id, body := "", ""
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode {
				continue
			}
			if hasClass(c, "endnoteNumber") {
				id = strings.TrimPrefix(attr(c, "id"), "en_des_")
			}
			if hasClass(c, "endnotePara") {
				body = strings.Join(strings.Fields(textOf(c)), " ")
			}
		}
		if id != "" {
			p.book.Notes[id] = body
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		p.endnotes(c)
	}
}
