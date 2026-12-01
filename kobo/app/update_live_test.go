//go:build sim

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Against a real server (KOBO_TEST_SERVER / KOBO_TEST_TOKEN): whatever build
// is published there is fetched, verified with the real key and staged; a
// second ask stages nothing new.
func TestFetchUpdateLive(t *testing.T) {
	srv, tok := os.Getenv("KOBO_TEST_SERVER"), os.Getenv("KOBO_TEST_TOKEN")
	if srv == "" || os.Getenv("KOBO_TEST_UPDATE") == "" {
		t.Skip("set KOBO_TEST_SERVER, KOBO_TEST_TOKEN and KOBO_TEST_UPDATE=1")
	}
	base := t.TempDir()
	data := filepath.Join(base, "data")
	os.MkdirAll(data, 0o755)
	c := SyncConfig{Server: srv, Token: tok, Device: "test"}
	b, err := fetchUpdate(c, base, data, "listenlater", "an-older-build", updatePubKey)
	if err != nil || b == "" {
		t.Fatalf("nothing staged: build %q, err %v", b, err)
	}
	st, err := os.Stat(filepath.Join(base, "listenlater.new"))
	if err != nil || st.Size() < 1<<20 || st.Mode()&0o100 == 0 {
		t.Fatalf("staged file wrong: %v %v", st, err)
	}
	os.Remove(filepath.Join(base, "listenlater.new"))
	if b2, err := fetchUpdate(c, base, data, "listenlater", b, updatePubKey); err != nil || b2 != "" {
		t.Fatalf("the running build was offered again: %q %v", b2, err)
	}
	if _, err := fetchUpdate(c, base, data, "listenlater", "x", "00"+updatePubKey[2:]); err != nil {
		t.Fatalf("already-seen build should be skipped quietly: %v", err)
	}
	os.Remove(filepath.Join(data, "update.json"))
	if b3, err := fetchUpdate(c, base, data, "listenlater", "x", "00"+updatePubKey[2:]); err == nil || b3 != "" {
		t.Fatalf("a build was accepted under the wrong key: %q", b3)
	}
	t.Logf("staged build %s (%d KB)", b, st.Size()/1024)
}
