//go:build linux && !sim

package main

import (
	"log"
	"os"
	"path/filepath"
	"syscall"

	"github.com/reubenmade/kobo-pkm/kit"
)

const updateApp = "listenlater"

// Only under the supervisor: it is what swaps a staged build in, and what
// puts the old one back if the new one fails.
func init() {
	if os.Getenv("REUBENOS") == "" {
		return
	}
	checkUpdate = func(dataDir string) string {
		b, err := fetchUpdate(Sync, filepath.Dir(dataDir), dataDir, updateApp, kit.Build, updatePubKey)
		if err != nil {
			log.Printf("update: %v", err)
		}
		return b
	}
}

// installUpdate restarts into the staged build: tell the supervisor to launch
// the app again when this one goes, then leave the way a dev relaunch does
// (no splash, well under a second).
func installUpdate() {
	if err := os.WriteFile("/tmp/reubenos/next", []byte(updateApp), 0o644); err != nil {
		log.Printf("update: cannot ask for a relaunch: %v", err)
		return
	}
	log.Printf("update: restarting into build %s", updateReady)
	syscall.Kill(os.Getpid(), syscall.SIGHUP)
}
