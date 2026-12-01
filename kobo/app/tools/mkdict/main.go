// Command mkdict turns WordNet 3.1 into one dictionary in Kobo's "dicthtml"
// layout, unencrypted, for the reader's lookup card (app/dict.go):
//
//	go run ./tools/mkdict -wn <wordnet>/dict -o assets/dict/dicthtml-wordnet.zip
//
// (from app/). WordNet: https://wordnetcode.princeton.edu/wn3.1.dict.tar.gz
// — its licence (WORDNET-LICENSE, next to this file) travels inside the zip.
//
// The layout: a zip whose root holds one entry per two-letter prefix,
// "<prefix>.html", each gzip data of
//
//	<html><w><a name="HEADWORD" /><var><variant name="form"/>…</var>BODY</w>…</html>
//
// An entry is filed under its headword's prefix and again under the prefix of
// each variant, so a lookup only ever opens the one file its own word names.
// BODY is kept tiny and regular (the app's reader is the only consumer):
//
//	<p><b>noun</b></p><ol><li>gloss<br/><i>"example"; "example"</i><br/><i>also: synonym, synonym</i></li>…</ol>
//
// Senses are grouped by part of speech (noun, verb, adjective, adverb), most
// common first (the order of WordNet's index files). Irregular forms from the
// .exc files ("ran", "children", "better") become variants of their base.
// There is no "words" trie: Nickel would want one, this reader does not.
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"flag"
	"fmt"
	"html"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type sense struct {
	def      string
	examples []string
	also     []string
}

type entry struct {
	head     string             // display form, e.g. "Paris", "black hole"
	pos      map[string][]sense // part of speech -> senses, commonest first
	variants map[string]bool    // lowercased inflected forms
}

var posFiles = []struct{ file, name, exc string }{
	{"noun", "noun", "noun.exc"},
	{"verb", "verb", "verb.exc"},
	{"adj", "adjective", "adj.exc"},
	{"adv", "adverb", "adv.exc"},
}

var (
	quoted   = regexp.MustCompile(`"([^"]*)"`)
	adjMark  = regexp.MustCompile(`\([a-z]+\)$`)
	spaceRun = regexp.MustCompile(`\s+`)
)

func main() {
	wn := flag.String("wn", "", "WordNet dict directory (data.noun, index.noun, noun.exc, …)")
	out := flag.String("o", "assets/dict/dicthtml-wordnet.zip", "output zip")
	flag.Parse()
	if *wn == "" {
		log.Fatal("mkdict: -wn <WordNet dict dir> is required")
	}
	entries := map[string]*entry{} // lowercased lemma -> entry
	for _, pf := range posFiles {
		synsets := readData(filepath.Join(*wn, "data."+pf.file))
		forEachLine(filepath.Join(*wn, "index."+pf.file), func(line string) {
			f := strings.Fields(line)
			if len(f) < 4 {
				return
			}
			lemma := f[0]
			// lemma pos synset_cnt p_cnt [ptr…] sense_cnt tagsense_cnt offset…
			var n, p int
			fmt.Sscan(f[2], &n)
			fmt.Sscan(f[3], &p)
			offs := f[4+p+2:]
			key := strings.ReplaceAll(lemma, "_", " ")
			e := entries[key]
			if e == nil {
				e = &entry{head: key, pos: map[string][]sense{}, variants: map[string]bool{}}
				entries[key] = e
			}
			for i, off := range offs {
				ss, ok := synsets[off]
				if !ok {
					continue
				}
				if i == 0 && len(e.pos) == 0 { // the casing WordNet gives the word ("Paris")
					for _, w := range ss.words {
						if strings.EqualFold(w, key) {
							e.head = w
							break
						}
					}
				}
				s := sense{def: ss.def, examples: ss.examples}
				for _, w := range ss.words {
					if !strings.EqualFold(w, key) && len(s.also) < 5 {
						s.also = append(s.also, w)
					}
				}
				e.pos[pf.name] = append(e.pos[pf.name], s)
			}
		})
		forEachLine(filepath.Join(*wn, pf.exc), func(line string) {
			f := strings.Fields(line)
			if len(f) < 2 {
				return
			}
			form := strings.ReplaceAll(f[0], "_", " ")
			for _, base := range f[1:] {
				if e := entries[strings.ReplaceAll(base, "_", " ")]; e != nil && !strings.EqualFold(form, e.head) {
					e.variants[strings.ToLower(form)] = true
				}
			}
		})
	}

	files := map[string][]*entry{}
	for _, e := range entries {
		seen := map[string]bool{}
		add := func(word string) {
			p := wordPrefix(word)
			if !seen[p] {
				seen[p] = true
				files[p] = append(files[p], e)
			}
		}
		add(e.head)
		for v := range e.variants {
			add(v)
		}
	}

	if err := os.MkdirAll(filepath.Dir(*out), 0755); err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	zw := zip.NewWriter(f)
	var prefixes []string
	for p := range files {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	for _, p := range prefixes {
		es := files[p]
		sort.Slice(es, func(i, j int) bool { return strings.ToLower(es[i].head) < strings.ToLower(es[j].head) })
		var b bytes.Buffer
		b.WriteString("<html>")
		for _, e := range es {
			writeEntry(&b, e)
		}
		b.WriteString("</html>")
		var gz bytes.Buffer
		gw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		gw.Write(b.Bytes())
		gw.Close()
		// stored, not deflated: the entry is gzip already
		w, err := zw.CreateHeader(&zip.FileHeader{Name: p + ".html", Method: zip.Store})
		if err != nil {
			log.Fatal(err)
		}
		w.Write(gz.Bytes())
	}
	w, _ := zw.Create("LICENSE.txt") // the licence goes with every copy
	w.Write([]byte(licence))
	if err := zw.Close(); err != nil {
		log.Fatal(err)
	}
	f.Close()
	st, _ := os.Stat(*out)
	log.Printf("mkdict: %d headwords in %d prefix files -> %s (%.1f MB)",
		len(entries), len(prefixes), *out, float64(st.Size())/(1<<20))
}

func writeEntry(b *bytes.Buffer, e *entry) {
	esc := html.EscapeString
	b.WriteString(`<w><a name="` + esc(e.head) + `" />`)
	if len(e.variants) > 0 {
		var vs []string
		for v := range e.variants {
			vs = append(vs, v)
		}
		sort.Strings(vs)
		b.WriteString("<var>")
		for _, v := range vs {
			b.WriteString(`<variant name="` + esc(v) + `"/>`)
		}
		b.WriteString("</var>")
	}
	for _, pf := range posFiles {
		ss := e.pos[pf.name]
		if len(ss) == 0 {
			continue
		}
		b.WriteString("<p><b>" + pf.name + "</b></p><ol>")
		for _, s := range ss {
			b.WriteString("<li>" + esc(s.def))
			if len(s.examples) > 0 {
				b.WriteString("<br/><i>" + esc("“"+strings.Join(s.examples, "”; “")+"”") + "</i>")
			}
			if len(s.also) > 0 {
				b.WriteString("<br/><i>also: " + esc(strings.Join(s.also, ", ")) + "</i>")
			}
			b.WriteString("</li>")
		}
		b.WriteString("</ol>")
	}
	b.WriteString("</w>")
}

type synset struct {
	words    []string
	def      string
	examples []string
}

// readData reads data.<pos>: offset lex_filenum ss_type w_cnt word lex_id … | gloss
func readData(path string) map[string]synset {
	out := map[string]synset{}
	forEachLine(path, func(line string) {
		bar := strings.Index(line, " | ")
		if bar < 0 {
			return
		}
		f := strings.Fields(line[:bar])
		if len(f) < 6 {
			return
		}
		var n int
		fmt.Sscanf(f[3], "%x", &n)
		var ss synset
		for i := 0; i < n && 4+2*i < len(f); i++ {
			w := adjMark.ReplaceAllString(f[4+2*i], "")
			ss.words = append(ss.words, strings.ReplaceAll(w, "_", " "))
		}
		gloss := strings.TrimSpace(line[bar+3:])
		def := gloss
		if q := strings.Index(gloss, `"`); q >= 0 {
			def = gloss[:q]
			for _, m := range quoted.FindAllStringSubmatch(gloss[q:], -1) {
				if ex := strings.TrimSpace(m[1]); ex != "" {
					ss.examples = append(ss.examples, ex)
				}
			}
		}
		ss.def = strings.TrimRight(strings.TrimSpace(spaceRun.ReplaceAllString(def, " ")), ";: ")
		out[f[0]] = ss
	})
	return out
}

// forEachLine calls fn for every line that is not WordNet's licence header
// (those start with two spaces). A missing file is skipped (adv.exc is tiny,
// cousin.exc empty — neither matters).
func forEachLine(path string, fn func(string)) {
	f, err := os.Open(path)
	if err != nil {
		log.Printf("mkdict: skipping %s: %v", path, err)
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "  ") || line == "" {
			continue
		}
		fn(line)
	}
}

// wordPrefix is Kobo's dicthtml file prefix of a word. Keep it identical to
// dictPrefix in app/dict.go (TestDictRealFile catches a drift).
func wordPrefix(word string) string {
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

//go:embed WORDNET-LICENSE
var licence string
