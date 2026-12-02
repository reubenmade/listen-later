//go:build sim

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

func TestVerifyUpdate(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	bin := []byte("a build")
	sum := sha256.Sum256(bin)
	m := updateMeta{App: "listenlater", Build: "abc123", Seq: 100, SHA256: hex.EncodeToString(sum[:])}
	sign := func(m updateMeta) string {
		return hex.EncodeToString(ed25519.Sign(priv, []byte(fmt.Sprintf("%s\n%s\n%d\n%s", m.App, m.Build, m.Seq, m.SHA256))))
	}
	m.Sig = sign(m)
	ph := hex.EncodeToString(pub)
	if err := verifyUpdate(ph, m, bin); err != nil {
		t.Fatalf("a good build was refused: %v", err)
	}
	if verifyUpdate(ph, m, []byte("another build")) == nil {
		t.Fatal("different bytes were accepted")
	}
	replay := m
	replay.Seq = 200 // an old signature presented as something newer
	if verifyUpdate(ph, replay, bin) == nil {
		t.Fatal("a changed sequence number was accepted")
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if verifyUpdate(hex.EncodeToString(other), m, bin) == nil {
		t.Fatal("a build signed with another key was accepted")
	}
}
