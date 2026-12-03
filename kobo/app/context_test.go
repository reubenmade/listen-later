package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// DEV-14: what the reader sends Claude, and what it never does.
func TestContextAnswersOnlyWhatItShould(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "data")
	os.MkdirAll(filepath.Join(dir, "library"), 0755)
	saved := Sync
	Sync = SyncConfig{Server: "https://example.invalid", Token: "tok-SECRET-123"}
	defer func() { Sync = saved }()

	os.WriteFile(filepath.Join(base, "config.cfg"), []byte("token=tok-SECRET-123\n"), 0644)
	os.WriteFile(filepath.Join(dir, "highlights.json"), []byte(`{"a":1}`), 0644)
	os.WriteFile(filepath.Join(dir, "library", "doc.json"), []byte(`{"title":"x"}`), 0644)
	os.WriteFile(filepath.Join(dir, "wifi-keep.json"), []byte(`{}`), 0644)
	os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0, 1, 2, 0xff}, 0644)
	os.WriteFile(filepath.Join(dir, "big.json"), make([]byte, ctxMaxFile+1), 0644)
	os.Symlink(filepath.Join(base, "config.cfg"), filepath.Join(dir, "sneaky.json"))
	var log strings.Builder
	for i := 1; i <= 50; i++ {
		log.WriteString("line " + string(rune('0'+i%10)) + " Authorization: Bearer tok-SECRET-123\n")
	}
	os.WriteFile(filepath.Join(base, "log.log"), []byte(log.String()), 0644)

	if a := ctxFile(dir, "highlights.json"); a.Refused != "" || a.Text != `{"a":1}` || a.Mime != "application/json" {
		t.Fatalf("highlights: %+v", a)
	}
	if a := ctxFile(dir, "library/doc.json"); a.Refused != "" {
		t.Fatalf("nested file refused: %+v", a)
	}
	for _, bad := range []string{"../config.cfg", "/etc/passwd", "sneaky.json", "wifi-keep.json", "blob.bin",
		"big.json", "missing.json", "", ".", "library"} {
		if a := ctxFile(dir, bad); a.Refused == "" {
			t.Errorf("%q was sent: %.60q", bad, a.Text)
		}
	}
	l := ctxLog(filepath.Join(base, "log.log"), 5)
	if got := strings.Count(l.Text, "\n"); got != 5 || strings.Contains(l.Text, "SECRET") {
		t.Fatalf("log tail: %d lines, %q", got, l.Text)
	}
	f := ctxFiles(dir)
	if !strings.Contains(f.Text, "library/doc.json") || strings.Contains(f.Text, "wifi-keep") {
		t.Fatalf("listing: %s", f.Text)
	}
}
