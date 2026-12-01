package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"html"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Offline dictionaries in Kobo's "dicthtml" layout: a zip whose root holds
// "<prefix>.html" entries, each gzip data of HTML that is a run of
//
//	<w><a name="HEADWORD" /><var><variant name="form"/>…</var>…display HTML…</w>
//
// Every *.zip in <app>/dict/ is opened (once, lazily). The dictionaries that
// ship with Nickel are encrypted — their entries are not gzip — and are
// skipped without any attempt to read them; ours (tools/mkdict, from
// WordNet) and any user-made unencrypted dicthtml file are read.
//
// A lookup reads exactly one prefix file per dictionary per form tried, and
// keeps the last few decoded ones: no scans, nothing slow on the ARM core.

// DictPara is one paragraph of a definition as the card draws it.
type DictPara struct {
	Text   string
	Style  uint8 // dictPlain, dictHead (all bold: a part of speech), dictAux (all italic: examples)
	Indent bool  // a continuation inside a numbered sense
}

const (
	dictPlain uint8 = iota
	dictHead
	dictAux
)

// DictEntry is one headword's definition.
type DictEntry struct {
	Head  string
	Paras []DictPara
	From  string // the dictionary file it came from
}

type dictFile struct {
	name  string
	zr    *zip.ReadCloser
	files map[string]*zip.File // "<prefix>" -> entry
}

// dictWord is one <w> of a decoded prefix file (the body stays raw HTML
// until it is shown).
type dictWord struct {
	head     string
	variants []string
	body     string
}

type dictChunk struct {
	words   []dictWord
	exact   map[string][]int
	lower   map[string][]int
	variant map[string][]int
}

type dictCacheKey struct {
	dict   int
	prefix string
}

// Dicts is the set of dictionaries in one directory.
type Dicts struct {
	mu    sync.Mutex
	dir   string
	list  []*dictFile
	cache map[dictCacheKey]*dictChunk
	order []dictCacheKey // least recently used first
}

const dictCacheSize = 6

var (
	dictsMu  sync.Mutex
	dictsSet *Dicts
)

// dictDir is where the app's dictionaries live: <app>/dict, beside data/.
func dictDir(a *App) string { return filepath.Join(filepath.Dir(a.Store.dir), "dict") }

// dictionaries returns the dictionaries in dir, opening them the first time.
func dictionaries(dir string) *Dicts {
	dictsMu.Lock()
	defer dictsMu.Unlock()
	if dictsSet != nil && dictsSet.dir == dir {
		return dictsSet
	}
	if dictsSet != nil {
		dictsSet.Close()
	}
	dictsSet = OpenDicts(dir)
	return dictsSet
}

// OpenDicts opens every readable dicthtml zip in dir. None is fine.
func OpenDicts(dir string) *Dicts {
	d := &Dicts{dir: dir, cache: map[dictCacheKey]*dictChunk{}}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
	sort.Strings(paths)
	for _, p := range paths {
		zr, err := zip.OpenReader(p)
		if err != nil {
			log.Printf("dict: %s: %v", filepath.Base(p), err)
			continue
		}
		df := &dictFile{name: filepath.Base(p), zr: zr, files: map[string]*zip.File{}}
		for _, f := range zr.File {
			if !strings.Contains(f.Name, "/") && strings.HasSuffix(f.Name, ".html") {
				df.files[strings.TrimSuffix(f.Name, ".html")] = f
			}
		}
		if len(df.files) == 0 || !dictReadable(df) {
			log.Printf("dict: %s skipped (no entries, or encrypted)", df.name)
			zr.Close()
			continue
		}
		log.Printf("dict: %s, %d prefix files", df.name, len(df.files))
		d.list = append(d.list, df)
	}
	return d
}

// dictReadable: the entries are plain gzip. Kobo's own dictionaries are
// encrypted and fail this; they are left alone.
func dictReadable(df *dictFile) bool {
	for _, f := range df.files {
		rc, err := f.Open()
		if err != nil {
			return false
		}
		var magic [2]byte
		_, err = io.ReadFull(rc, magic[:])
		rc.Close()
		return err == nil && magic[0] == 0x1f && magic[1] == 0x8b
	}
	return false
}

func (d *Dicts) Close() {
	for _, df := range d.list {
		df.zr.Close()
	}
	d.list = nil
}

// Count is how many dictionaries are open.
func (d *Dicts) Count() int { return len(d.list) }

// dictPrefix is the dicthtml file a word lives in: its first two runes
// (cut at a NUL), lowercased, spaces trimmed; "11" for nothing. Outside
// Cyrillic, a short word is padded with 'a' and anything not two letters is
// "11". ("test" -> "te", "a" -> "aa", "123" -> "11".) tools/mkdict has the
// same function.
func dictPrefix(word string) string {
	if i := strings.IndexByte(word, 0); i >= 0 {
		word = word[:i]
	}
	r := []rune(word)
	if len(r) > 2 {
		r = r[:2]
	}
	s := strings.TrimFunc(strings.ToLower(string(r)), unicode.IsSpace)
	if s == "" {
		return "11"
	}
	r = []rune(s)
	if !unicode.Is(unicode.Cyrillic, r[0]) {
		for len(r) < 2 {
			r = append(r, 'a')
		}
		if !unicode.IsLetter(r[0]) || !unicode.IsLetter(r[1]) {
			return "11"
		}
	}
	return string(r)
}

// chunk returns the decoded prefix file, from the cache when it can.
func (d *Dicts) chunk(i int, prefix string) *dictChunk {
	key := dictCacheKey{i, prefix}
	if c, ok := d.cache[key]; ok {
		for j, k := range d.order {
			if k == key {
				d.order = append(append(d.order[:j:j], d.order[j+1:]...), key)
				break
			}
		}
		return c
	}
	f := d.list[i].files[prefix]
	var c *dictChunk
	if f != nil {
		c = decodeChunk(f)
	}
	if c == nil {
		c = &dictChunk{}
	}
	d.cache[key] = c
	d.order = append(d.order, key)
	if len(d.order) > dictCacheSize {
		delete(d.cache, d.order[0])
		d.order = d.order[1:]
	}
	return c
}

func decodeChunk(f *zip.File) *dictChunk {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	zr, err := gzip.NewReader(rc)
	if err != nil { // not gzip: encrypted, or damaged
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		log.Printf("dict: %s: %v", f.Name, err)
		return nil
	}
	c := &dictChunk{exact: map[string][]int{}, lower: map[string][]int{}, variant: map[string][]int{}}
	s := string(raw)
	for {
		i := strings.Index(s, "<w>")
		if i < 0 {
			break
		}
		s = s[i+3:]
		j := strings.Index(s, "</w>")
		if j < 0 {
			j = len(s)
		}
		w := parseWord(s[:j])
		s = s[min(j+4, len(s)):]
		if w.head == "" {
			continue
		}
		n := len(c.words)
		c.words = append(c.words, w)
		c.exact[w.head] = append(c.exact[w.head], n)
		lw := strings.ToLower(w.head)
		c.lower[lw] = append(c.lower[lw], n)
		for _, v := range w.variants {
			c.variant[v] = append(c.variant[v], n)
		}
	}
	return c
}

// parseWord splits one <w>…</w> into headword, variants and body.
func parseWord(s string) dictWord {
	var w dictWord
	if i := strings.Index(s, "<a name=\""); i >= 0 {
		rest := s[i+9:]
		if j := strings.IndexByte(rest, '"'); j >= 0 {
			w.head = strings.TrimSpace(html.UnescapeString(rest[:j]))
			// drop the anchor tag itself
			if k := strings.IndexByte(rest[j:], '>'); k >= 0 {
				s = s[:i] + rest[j+k+1:]
			}
		}
	}
	if i := strings.Index(s, "<var>"); i >= 0 {
		if j := strings.Index(s[i:], "</var>"); j >= 0 {
			vs := s[i+5 : i+j]
			for {
				k := strings.Index(vs, "name=\"")
				if k < 0 {
					break
				}
				vs = vs[k+6:]
				e := strings.IndexByte(vs, '"')
				if e < 0 {
					break
				}
				if v := strings.ToLower(strings.TrimSpace(html.UnescapeString(vs[:e]))); v != "" {
					w.variants = append(w.variants, v)
				}
				vs = vs[e:]
			}
			s = s[:i] + s[i+j+6:]
		}
	}
	w.body = s
	return w
}

// Lookup finds a word or phrase: as given, then (in every dictionary) its
// headword exactly, case-insensitively, or as a listed variant; failing all
// of that, simple English de-inflections of its last word. Returns the
// entries for the first form that matched anywhere, and that form.
func (d *Dicts) Lookup(query string) ([]DictEntry, string) {
	if d == nil {
		return nil, ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.list) == 0 {
		return nil, ""
	}
	q := cleanQuery(query)
	if q == "" {
		return nil, ""
	}
	for _, form := range lookupForms(q) {
		var out []DictEntry
		for i, df := range d.list {
			c := d.chunk(i, dictPrefix(form))
			if c.exact == nil {
				continue
			}
			idx := c.exact[form]
			if len(idx) == 0 {
				idx = c.lower[strings.ToLower(form)]
			}
			if len(idx) == 0 {
				idx = c.variant[strings.ToLower(form)]
			}
			for _, n := range idx {
				w := c.words[n]
				out = append(out, DictEntry{Head: w.head, Paras: dictParas(w.body), From: df.name})
			}
		}
		if len(out) > 0 {
			return out, form
		}
	}
	return nil, ""
}

// cleanQuery strips what clings to a word on the page: quotes, brackets,
// trailing punctuation, a possessive — and joins a phrase's words with
// single spaces.
func cleanQuery(s string) string {
	trim := func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}
	var words []string
	for _, w := range strings.Fields(s) {
		w = strings.TrimFunc(w, trim)
		if w != "" {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return ""
	}
	last := words[len(words)-1]
	for _, suf := range []string{"'s", "’s", "'S", "’S"} {
		if strings.HasSuffix(last, suf) && len(last) > len(suf) {
			last = strings.TrimSuffix(last, suf)
			break
		}
	}
	words[len(words)-1] = last
	return strings.Join(words, " ")
}

// lookupForms: the query, then de-inflected guesses for its last word,
// without repeats.
func lookupForms(q string) []string {
	forms := []string{q}
	seen := map[string]bool{q: true}
	add := func(f string) {
		if f != "" && !seen[f] {
			seen[f] = true
			forms = append(forms, f)
		}
	}
	head, last := "", q
	if i := strings.LastIndexByte(q, ' '); i >= 0 {
		head, last = q[:i+1], q[i+1:]
	}
	for _, f := range deinflect(strings.ToLower(last)) {
		add(head + f)
	}
	return forms
}

// deinflect guesses the base forms of an English word: plurals (-s, -es,
// -ies), past tenses (-ed, -ied), -ing, comparatives (-er, -est), with the
// doubled consonant (stopped, running, bigger) and the dropped e (making,
// hoped, later) undone. Wrong guesses are harmless: they just don't match.
func deinflect(w string) []string {
	var out []string
	add := func(s string) {
		if len([]rune(s)) >= 2 {
			out = append(out, s)
		}
	}
	undouble := func(stem string) {
		n := len(stem)
		if n >= 3 && stem[n-1] == stem[n-2] && !strings.ContainsRune("aeiou", rune(stem[n-1])) {
			add(stem[:n-1])
		}
	}
	type rule struct{ suf, rep string }
	try := func(rules ...rule) {
		for _, r := range rules {
			if strings.HasSuffix(w, r.suf) && len(w) > len(r.suf)+1 {
				stem := w[:len(w)-len(r.suf)]
				add(stem + r.rep)
				if r.rep == "" {
					undouble(stem)
				}
			}
		}
	}
	switch {
	case strings.HasSuffix(w, "ies"):
		try(rule{"ies", "y"}, rule{"s", ""})
	case strings.HasSuffix(w, "es"):
		try(rule{"s", ""}, rule{"es", ""})
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		try(rule{"s", ""})
	case strings.HasSuffix(w, "ied"):
		try(rule{"ied", "y"}, rule{"d", ""})
	case strings.HasSuffix(w, "ed"):
		try(rule{"ed", ""}, rule{"d", ""})
	case strings.HasSuffix(w, "ing"):
		try(rule{"ing", ""}, rule{"ing", "e"})
	case strings.HasSuffix(w, "iest"):
		try(rule{"iest", "y"})
	case strings.HasSuffix(w, "est"):
		try(rule{"est", ""}, rule{"st", ""})
	case strings.HasSuffix(w, "ier"):
		try(rule{"ier", "y"})
	case strings.HasSuffix(w, "er"):
		try(rule{"er", ""}, rule{"r", ""})
	}
	return out
}

// dictParas turns an entry's display HTML into paragraphs: block tags
// (p, div, br, li, headings) break them; an <ol>'s items are numbered; a
// paragraph that is all bold is a heading, one that is all italic is an
// aside (examples). Everything else in the markup is dropped.
func dictParas(body string) []DictPara {
	var out []DictPara
	var cur strings.Builder
	var bold, ital, plain int // characters of the paragraph in each style
	inB, inI := 0, 0
	type list struct {
		ordered bool
		n       int
	}
	var lists []list
	indent := false
	pending := "" // a number waiting for the item's first text
	flush := func() {
		t := strings.Join(strings.Fields(cur.String()), " ")
		cur.Reset()
		if t != "" {
			st := dictPlain
			switch {
			case plain == 0 && bold > 0 && ital == 0:
				st = dictHead
			case plain == 0 && ital > 0:
				st = dictAux
			}
			out = append(out, DictPara{Text: t, Style: st, Indent: indent})
			if len(lists) > 0 {
				indent = true // the rest of this item hangs under its number
			}
		}
		bold, ital, plain = 0, 0, 0
	}
	s := body
	for len(s) > 0 {
		lt := strings.IndexByte(s, '<')
		if lt != 0 {
			text := s
			if lt > 0 {
				text = s[:lt]
			}
			t := html.UnescapeString(text)
			if strings.TrimSpace(t) != "" {
				if pending != "" {
					cur.WriteString(pending)
					pending = ""
				}
				n := len(strings.TrimSpace(t))
				switch {
				case inB > 0:
					bold += n
				case inI > 0:
					ital += n
				default:
					plain += n
				}
			}
			cur.WriteString(t)
			if lt < 0 {
				break
			}
			s = s[lt:]
			continue
		}
		gt := strings.IndexByte(s, '>')
		if gt < 0 {
			break
		}
		tag := strings.ToLower(strings.TrimSpace(s[1:gt]))
		s = s[gt+1:]
		closing := strings.HasPrefix(tag, "/")
		tag = strings.TrimPrefix(tag, "/")
		tag = strings.TrimSuffix(tag, "/")
		if sp := strings.IndexAny(tag, " \t\n"); sp >= 0 {
			tag = tag[:sp]
		}
		switch tag {
		case "b", "strong":
			if closing {
				inB = max(inB-1, 0)
			} else {
				inB++
			}
		case "i", "em":
			if closing {
				inI = max(inI-1, 0)
			} else {
				inI++
			}
		case "ol", "ul":
			flush()
			if closing {
				if len(lists) > 0 {
					lists = lists[:len(lists)-1]
				}
			} else {
				lists = append(lists, list{ordered: tag == "ol"})
			}
			indent = false
		case "li":
			flush()
			indent = false
			if !closing && len(lists) > 0 {
				l := &lists[len(lists)-1]
				l.n++
				if l.ordered {
					pending = itoa(l.n) + ". "
				} else {
					pending = "• "
				}
			}
		case "p", "div", "br", "h1", "h2", "h3", "h4", "h5", "h6", "tr", "blockquote":
			flush()
		}
	}
	flush()
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// writeDictZip writes an unencrypted dicthtml zip from headword -> (variants,
// body HTML): what the sim and the tests use for a dictionary of their own.
func writeDictZip(path string, words []dictWord) error {
	files := map[string][]dictWord{}
	for _, w := range words {
		seen := map[string]bool{}
		for _, k := range append([]string{w.head}, w.variants...) {
			p := dictPrefix(k)
			if !seen[p] {
				seen[p] = true
				files[p] = append(files[p], w)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for p, ws := range files {
		var b bytes.Buffer
		b.WriteString("<html>")
		for _, w := range ws {
			b.WriteString(`<w><a name="` + html.EscapeString(w.head) + `" />`)
			if len(w.variants) > 0 {
				b.WriteString("<var>")
				for _, v := range w.variants {
					b.WriteString(`<variant name="` + html.EscapeString(v) + `"/>`)
				}
				b.WriteString("</var>")
			}
			b.WriteString(w.body + "</w>")
		}
		b.WriteString("</html>")
		zf, err := zw.CreateHeader(&zip.FileHeader{Name: p + ".html", Method: zip.Store})
		if err != nil {
			f.Close()
			return err
		}
		gw := gzip.NewWriter(zf)
		gw.Write(b.Bytes())
		gw.Close()
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
