package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The paper book, as prep wrote it: paragraph blocks with the print edition's
// page breaks kept as offsets inside them. Everything in the companion speaks
// in Pos (a spot in the text) and converts to page labels only at the edges,
// because the page is what the owner sees in their hands.

type Chapter struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	Part  string `json:"part,omitempty"`
	First int    `json:"first"`
	Page  string `json:"page"`
}

type PageAt struct {
	At   int    `json:"at"`
	Page string `json:"page"`
}

type NoteRef struct {
	At  int    `json:"at"`
	ID  string `json:"id"`
	Num string `json:"num"`
}

type Block struct {
	K     string    `json:"k"`
	Ch    int       `json:"ch"`
	T     string    `json:"t"`
	Pg    []PageAt  `json:"pg,omitempty"`
	Notes []NoteRef `json:"notes,omitempty"`
}

type Book struct {
	Title    string            `json:"title"`
	Author   string            `json:"author"`
	Chapters []Chapter         `json:"chapters"`
	Blocks   []Block           `json:"blocks"`
	Notes    map[string]string `json:"notes"`
	Pages    []string          `json:"pages"`

	cum       []int // words before block i (len = blocks+1)
	pageStart map[string]Pos
	pageIdx   map[string]int
}

// Pos is a spot in the text: block index and byte offset into its text.
type Pos struct {
	B   int `json:"b"`
	Off int `json:"off"`
}

func (p Pos) Less(q Pos) bool { return p.B < q.B || (p.B == q.B && p.Off < q.Off) }

func LoadBook(path string) (*Book, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b := &Book{}
	if err := json.Unmarshal(raw, b); err != nil {
		return nil, err
	}
	b.index()
	return b, nil
}

func (b *Book) index() {
	b.cum = make([]int, len(b.Blocks)+1)
	for i, bl := range b.Blocks {
		b.cum[i+1] = b.cum[i] + len(strings.Fields(bl.T))
	}
	b.pageStart = map[string]Pos{}
	b.pageIdx = map[string]int{}
	for i, l := range b.Pages {
		b.pageIdx[l] = i
	}
	for i := range b.Blocks {
		bl := &b.Blocks[i]
		for j := range bl.Pg {
			// a print page can break inside a hyphenated word: start the
			// page at that word
			at := clamp(bl.Pg[j].At, 0, len(bl.T))
			for at > 0 && bl.T[at-1] != ' ' {
				at--
			}
			bl.Pg[j].At = at
		}
		for _, pg := range bl.Pg {
			if _, ok := b.pageStart[pg.Page]; !ok {
				b.pageStart[pg.Page] = Pos{i, pg.At}
			}
		}
	}
}

func (b *Book) TotalWords() int { return b.cum[len(b.Blocks)] }

// WordAt is the global index of the word at p.
func (b *Book) WordAt(p Pos) int {
	if p.B >= len(b.Blocks) {
		return b.TotalWords()
	}
	t := b.Blocks[p.B].T
	off := clamp(p.Off, 0, len(t))
	return b.cum[p.B] + len(strings.Fields(t[:off]))
}

// PosAtWord is the inverse of WordAt (to the start of that word).
func (b *Book) PosAtWord(w int) Pos {
	if w <= 0 {
		return Pos{}
	}
	if w >= b.TotalWords() {
		return Pos{len(b.Blocks) - 1, 0}
	}
	lo, hi := 0, len(b.Blocks)-1
	for lo < hi { // last block with cum <= w
		mid := (lo + hi + 1) / 2
		if b.cum[mid] <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return Pos{lo, wordOffset(b.Blocks[lo].T, w-b.cum[lo])}
}

// wordOffset is the byte offset of the n-th word of t.
func wordOffset(t string, n int) int {
	i, inWord, k := 0, false, -1
	for i < len(t) {
		r, sz := utf8.DecodeRuneInString(t[i:])
		sp := r == ' '
		if !sp && !inWord {
			k++
			if k == n {
				return i
			}
		}
		inWord = !sp
		i += sz
	}
	return len(t)
}

// PageAt is the printed page p falls on.
func (b *Book) PageAt(p Pos) string {
	for bi := clamp(p.B, 0, len(b.Blocks)-1); bi >= 0; bi-- {
		pg := b.Blocks[bi].Pg
		for j := len(pg) - 1; j >= 0; j-- {
			if bi < p.B || pg[j].At <= p.Off {
				return pg[j].Page
			}
		}
	}
	if len(b.Pages) > 0 {
		return b.Pages[0]
	}
	return ""
}

func (b *Book) PageStart(label string) (Pos, bool) {
	p, ok := b.pageStart[strings.ToLower(strings.TrimSpace(label))]
	return p, ok
}

// PageNumber is a page label as a number, roman front matter negative.
func PageNumber(label string) int {
	if n, err := strconv.Atoi(label); err == nil {
		return n
	}
	return -1
}

// PageIndex is the ordinal of a page in reading order (front matter first).
func (b *Book) PageIndex(label string) int {
	if i, ok := b.pageIdx[label]; ok {
		return i
	}
	return -1
}

// PageEnd is where the page after label starts (the end of label).
func (b *Book) PageEnd(label string) Pos {
	i := b.PageIndex(label)
	if i >= 0 && i+1 < len(b.Pages) {
		if p, ok := b.pageStart[b.Pages[i+1]]; ok {
			return p
		}
	}
	return Pos{len(b.Blocks), 0}
}

func (b *Book) ChapterOf(block int) *Chapter {
	var c *Chapter
	for i := range b.Chapters {
		if b.Chapters[i].First <= block {
			c = &b.Chapters[i]
		}
	}
	if c == nil && len(b.Chapters) > 0 {
		c = &b.Chapters[0]
	}
	return c
}

// ChapterEnd is the first block after chapter n.
func (b *Book) ChapterEnd(n int) int {
	for _, c := range b.Chapters {
		if c.N == n+1 {
			return c.First
		}
	}
	return len(b.Blocks)
}

// Words returns up to n words of text starting at p (for snippets).
func (b *Book) Words(p Pos, n int) string {
	var out []string
	for bi := p.B; bi < len(b.Blocks) && len(out) < n; bi++ {
		t := b.Blocks[bi].T
		if bi == p.B {
			t = t[clamp(p.Off, 0, len(t)):]
		}
		for _, w := range strings.Fields(t) {
			out = append(out, w)
			if len(out) == n {
				break
			}
		}
	}
	return strings.Join(out, " ")
}

// IsText reports blocks worth pointing at (prose, quotes, list items).
func (b *Book) IsText(i int) bool {
	if i < 0 || i >= len(b.Blocks) {
		return false
	}
	switch b.Blocks[i].K {
	case "p", "quote", "li", "caption":
		return true
	}
	return false
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Label is "ch.3 · Title", or just the title for unnumbered front matter.
func (c Chapter) Label() string {
	if c.N > 0 {
		return fmt.Sprintf("ch.%d · %s", c.N, c.Title)
	}
	return c.Title
}
