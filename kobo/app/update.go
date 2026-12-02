package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
)

// Updates over the air. `./dev/dev publish` signs a build on the owner's
// computer and leaves it on the listen-later server; after a sync the device
// asks whether there is one, and if so downloads it, checks it, and stages it
// as <app>.new — exactly what a push over ssh leaves, so the supervisor
// (os/session.sh) swaps it in at the next launch and rolls back to the
// previous build if the new one dies at once.
//
// Trust is in the signature, not the server: the build must be signed with
// the key whose public half is below (the private half never leaves the
// owner's computer), and must be newer than anything installed this way
// before, so an old build cannot be replayed.
const updatePubKey = "e85a97b1687a183c96ffdf1f2cc47bc13072de3a447a08644fc6a69397a7951c"

type updateMeta struct {
	App    string `json:"app"`
	Build  string `json:"build"`
	Seq    int64  `json:"seq"`
	SHA256 string `json:"sha256"`
	Sig    string `json:"sig"`
	Notes  string `json:"notes"`
}

// updateReady is the build staged and waiting for a restart ("" = none).
var updateReady string

// checkUpdate, when set (the device, under the supervisor), runs after a
// successful sync, off the UI thread, and returns the build it staged.
var checkUpdate func(dataDir string) string

// verifyUpdate checks a downloaded build against its description.
func verifyUpdate(pubHex string, m updateMeta, bin []byte) error {
	pub, err := hex.DecodeString(pubHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("bad public key")
	}
	sig, err := hex.DecodeString(m.Sig)
	if err != nil {
		return fmt.Errorf("bad signature encoding")
	}
	sum := sha256.Sum256(bin)
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return fmt.Errorf("checksum mismatch")
	}
	msg := fmt.Sprintf("%s\n%s\n%d\n%s", m.App, m.Build, m.Seq, m.SHA256)
	if !ed25519.Verify(pub, []byte(msg), sig) {
		return fmt.Errorf("signature does not verify")
	}
	return nil
}

// fetchUpdate asks the server for a newer build of app and stages it in base
// (the app's directory). It returns the build now waiting, "" if none.
func fetchUpdate(c SyncConfig, base, dataDir, app, curBuild, pubHex string) (string, error) {
	statePath := filepath.Join(dataDir, "update.json")
	var st struct {
		Seq   int64  `json:"seq"`
		Build string `json:"build"`
	}
	if data, err := os.ReadFile(statePath); err == nil {
		json.Unmarshal(data, &st)
	}
	staged := filepath.Join(base, app+".new")
	waiting := func() string {
		if _, err := os.Stat(staged); err == nil && st.Build != curBuild {
			return st.Build
		}
		return ""
	}
	var m updateMeta
	if err := c.do("GET", "/api/kobo/firmware?app="+app, nil, &m); err != nil {
		return waiting(), err
	}
	if m.Build == "" || m.Build == curBuild || m.Seq <= st.Seq {
		return waiting(), nil
	}
	m.App = app
	gz, ok, err := c.getRaw("/api/kobo/firmware/" + app + ".gz")
	if err != nil || !ok {
		return waiting(), fmt.Errorf("download: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return waiting(), err
	}
	bin, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return waiting(), err
	}
	if err := verifyUpdate(pubHex, m, bin); err != nil {
		return waiting(), fmt.Errorf("build %s refused: %v", m.Build, err)
	}
	// Written, flushed and only then given its real name: FAT loses unsynced
	// writes on a hard power-off, and a half-written binary must never be
	// what the supervisor finds.
	tmp := staged + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return waiting(), err
	}
	_, err = f.Write(bin)
	if err == nil {
		err = f.Sync()
	}
	f.Close()
	if err == nil {
		err = os.Rename(tmp, staged)
	}
	if err != nil {
		os.Remove(tmp)
		return waiting(), err
	}
	if d, err := os.Open(base); err == nil {
		d.Sync()
		d.Close()
	}
	st.Seq, st.Build = m.Seq, m.Build
	if data, err := json.Marshal(st); err == nil {
		writeFileAtomic(statePath, data)
	}
	log.Printf("update: build %s staged (%d KB) — installs at the next restart", m.Build, len(bin)/1024)
	return m.Build, nil
}
