package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSummaryAndLastDoor(t *testing.T) {
	b, err := LoadBook("assets/book.json")
	if err != nil {
		t.Skip("no book.json")
	}
	initType()
	dir := t.TempDir()
	st := OpenStore(dir)
	a := NewApp(nil, nil, b, st)
	st.OnSave = func() { a.writeSummary(dir) }
	p, _ := b.PageStart("50")
	st.SetPos(p, true)
	st.S.Calibrated, st.S.LastDoor = true, "pad"
	st.Save()
	raw, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s summary
	json.Unmarshal(raw, &s)
	if s.Page != "50" || s.Door != "pad" || s.Title == "" || s.Pct <= 0 || s.Last == "" {
		t.Fatalf("summary %+v", s)
	}
	a.OpenLastDoor()
	if _, ok := a.top().(*PadOpen); !ok || len(a.stack) != 2 {
		t.Fatalf("stack %T", a.top())
	}
	st.StartSession("glance")
	a.OpenLastDoor()
	if _, ok := a.top().(*GlanceFace); !ok {
		t.Fatalf("resume %T", a.top())
	}
}
