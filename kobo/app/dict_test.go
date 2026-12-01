package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDictPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"test": "te", "a": "aa", "123": "11", "": "11", "Test": "te",
		"black hole": "bl", "a priori": "aa", " x": "xa", "x1": "11",
		"éte": "ét", "жук": "жу", "ж": "ж", "o'clock": "11", "ab\x00cd": "ab",
	} {
		if got := dictPrefix(in); got != want {
			t.Errorf("dictPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func testDict(t *testing.T) *Dicts {
	t.Helper()
	dir := t.TempDir()
	words := []dictWord{
		{head: "run", variants: []string{"ran"}, body: `<p><b>verb</b></p><ol><li>move fast on foot<br/><i>&#8220;run home&#8221;</i></li><li>be in charge of</li></ol>`},
		{head: "Paris", body: `<p><b>noun</b></p><ol><li>the capital of France</li></ol>`},
		{head: "black hole", body: `<p><b>noun</b></p><ol><li>a region of space</li></ol>`},
		{head: "child", variants: []string{"children"}, body: `<p>a young person</p>`},
		{head: "stop", body: `<p>cease</p>`},
		{head: "make", body: `<p>create</p>`},
		{head: "big", body: `<p>large</p>`},
		{head: "berry", body: `<p>a small fruit</p>`},
		{head: "box", body: `<p>a container</p>`},
		{head: "hope", body: `<p>expect</p>`},
		{head: "carry", body: `<p>bear</p>`},
	}
	if err := writeDictZip(filepath.Join(dir, "dicthtml-test.zip"), words); err != nil {
		t.Fatal(err)
	}
	// an "encrypted" dictionary: entries that are not gzip — must be skipped
	f, _ := os.Create(filepath.Join(dir, "dicthtml.zip"))
	zw := zip.NewWriter(f)
	w, _ := zw.Create("ru.html")
	w.Write([]byte("\x8a\x11not gzip at all"))
	zw.Close()
	f.Close()
	// and something that is not a zip
	os.WriteFile(filepath.Join(dir, "junk.zip"), []byte("nope"), 0644)
	d := OpenDicts(dir)
	t.Cleanup(d.Close)
	if d.Count() != 1 {
		t.Fatalf("opened %d dictionaries, want 1 (the encrypted one and the junk skipped)", d.Count())
	}
	return d
}

func TestDictLookup(t *testing.T) {
	d := testDict(t)
	for in, want := range map[string]string{
		"run": "run", "ran": "run", "Run,": "run", "“running”": "run", "runs.": "run",
		"paris": "Paris", "Paris's": "Paris", "Paris’": "Paris",
		"black hole": "black hole", "Black holes": "black hole",
		"children": "child", "stopped": "stop", "stopping": "stop", "making": "make", "hoped": "hope",
		"bigger": "big", "biggest": "big", "berries": "berry", "boxes": "box", "carried": "carry",
	} {
		es, _ := d.Lookup(in)
		if len(es) == 0 {
			t.Errorf("Lookup(%q): nothing, want %q", in, want)
			continue
		}
		if es[0].Head != want {
			t.Errorf("Lookup(%q) = %q, want %q", in, es[0].Head, want)
		}
	}
	for _, in := range []string{"zebra", "", "…", "123"} {
		if es, _ := d.Lookup(in); len(es) != 0 {
			t.Errorf("Lookup(%q) found %q", in, es[0].Head)
		}
	}
	es, _ := d.Lookup("run")
	p := es[0].Paras
	if len(p) != 4 || p[0] != (DictPara{Text: "verb", Style: dictHead}) ||
		p[1].Text != "1. move fast on foot" || p[1].Style != dictPlain ||
		p[2] != (DictPara{Text: "“run home”", Style: dictAux, Indent: true}) ||
		p[3].Text != "2. be in charge of" || p[3].Indent {
		t.Errorf("paragraphs: %+v", p)
	}
}

func TestDictNone(t *testing.T) {
	d := OpenDicts(filepath.Join(t.TempDir(), "missing"))
	if es, _ := d.Lookup("run"); d.Count() != 0 || es != nil {
		t.Fatal("an empty dictionary directory should find nothing, quietly")
	}
	var nilD *Dicts
	if es, _ := nilD.Lookup("run"); es != nil {
		t.Fatal("nil Dicts")
	}
}

// The generated WordNet dictionary, when it has been built
// (go run ./tools/mkdict -wn <WordNet>/dict).
func TestDictRealFile(t *testing.T) {
	if _, err := os.Stat("assets/dict/dicthtml-wordnet.zip"); err != nil {
		t.Skip("assets/dict/dicthtml-wordnet.zip not generated")
	}
	d := OpenDicts("assets/dict")
	defer d.Close()
	for in, want := range map[string]string{
		"serendipity": "serendipity", "ran": "run", "children": "child", "Black holes": "black hole",
		"Paris": "Paris", "geese": "goose", "walked": "walk", "a priori": "a priori",
	} {
		t0 := time.Now()
		es, _ := d.Lookup(in)
		if len(es) == 0 {
			t.Errorf("Lookup(%q): nothing", in)
			continue
		}
		heads := []string{}
		for _, e := range es {
			heads = append(heads, e.Head)
		}
		if !strings.EqualFold(es[0].Head, want) {
			t.Errorf("Lookup(%q) = %v, want %q", in, heads, want)
		}
		if len(es[0].Paras) < 2 {
			t.Errorf("Lookup(%q): only %+v", in, es[0].Paras)
		}
		t.Logf("%q -> %v in %v", in, heads, time.Since(t0))
	}
}
