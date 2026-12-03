//go:build sim

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The prune at the end of a sync deletes every file in the library folder
// that is not a listed document, unless it is in libKeep. The reading numbers
// were deleted that way at every sync, so the band and the Stats page stayed
// at zero.
func TestSyncPruneKeepsTheReadingNumbers(t *testing.T) {
	dir := t.TempDir()
	loadHabit(dir)
	habitSitting(time.Now().Format("2006-01-02"), 600, 2000) // writes stats-local.json
	if _, err := os.Stat(filepath.Join(libDir(dir), "stats-local.json")); err != nil {
		t.Fatalf("stats-local.json not written: %v", err)
	}
	for _, f := range []string{"stats.json", "stats-local.json"} {
		if !libKeep[f] {
			t.Errorf("%s would be pruned at every sync", f)
		}
	}
}
