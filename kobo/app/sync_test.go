//go:build sim

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// End-to-end against a real listen-later server:
//
//	KOBO_TEST_SERVER=http://localhost:5055 KOBO_TEST_TOKEN=... go test -tags sim -run Sync .
//
// Skipped without the env vars (it needs the Python server running).
func TestSyncRoundTrip(t *testing.T) {
	server, token := os.Getenv("KOBO_TEST_SERVER"), os.Getenv("KOBO_TEST_TOKEN")
	if server == "" || token == "" {
		t.Skip("KOBO_TEST_SERVER / KOBO_TEST_TOKEN not set")
	}
	Sync = SyncConfig{Server: server, Token: token, Device: "gotest"}
	dir := t.TempDir()
	if keep := os.Getenv("KOBO_TEST_DIR"); keep != "" { // leave the synced library behind for the sim
		os.RemoveAll(keep)
		os.MkdirAll(keep, 0755)
		dir = keep
	}
	store := OpenStore(dir)

	// First sync: pulls the queue.
	res, err := SyncNow(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total == 0 || res.Fetched != res.Total {
		t.Fatalf("first sync: %+v (want every article fetched)", res)
	}
	if n := LoadLibrary(dir, store); n != res.Total {
		t.Fatalf("LoadLibrary = %d, want %d", n, res.Total)
	}
	// the reading numbers survive the sync's prune of the library folder (STAT-01)
	if _, err := os.Stat(filepath.Join(libDir(dir), "stats.json")); err != nil {
		t.Fatalf("stats.json after a sync: %v", err)
	}
	if habit == nil {
		t.Fatal("no habit snapshot loaded after a sync")
	}
	art := articles[0]
	if len(art.Paras) == 0 || art.Title == "" {
		t.Fatalf("empty article: %+v", art)
	}

	// Annotate, then sync again: the queue drains, nothing is re-fetched.
	store.Add(Highlight{ID: "t-hl-1", Article: art.ID, Start: 2, End: 6, Text: "test highlight", Color: "yellow"})
	store.AddMargin(MarginInk{ID: "t-mg-1", Article: art.ID, Page: 0, Para: 1, Stroke: [][3]int{{1, 2, 30}, {3, 4, 42}}})
	store.Event("open", art.ID, map[string]any{"pages": 3})
	res, err = SyncNow(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pushed != 3 || res.Rejected != 0 || res.Fetched != 0 {
		t.Fatalf("second sync: %+v (want 3 pushed, 0 rejected, 0 fetched)", res)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "queue", "*.json")); len(left) != 0 {
		t.Fatalf("queue not drained: %v", left)
	}

	// A malformed op is parked, not retried forever.
	os.WriteFile(filepath.Join(dir, "queue", "1-bogus-x.json"), []byte(`{"op":"bogus"}`), 0644)
	res, err = SyncNow(dir)
	if err != nil || res.Rejected != 1 {
		t.Fatalf("bogus op: %+v err=%v (want 1 rejected)", res, err)
	}
	if parked, _ := filepath.Glob(filepath.Join(dir, "queue-failed", "*.json")); len(parked) != 1 {
		t.Fatalf("bogus op not parked")
	}
}
