// publish signs a device app build and uploads it to the listen-later
// server, from where the Kobo pulls it at its next sync (app/update_device.go).
//
//	go run ./publish key                       make the signing key (once); prints the public half
//	go run ./publish send APP BUILD FILE [NOTES]
//
// The private key stays on this machine (dev/.state/update.key, never
// committed). The device carries the public key and installs nothing that
// is not signed with it, so the server is only a place to leave the file.
// Server and token come from dev/.state/update-server and update-token (the
// device's own token), or KOBO_SERVER / KOBO_TOKEN.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func die(f string, a ...any) { fmt.Fprintf(os.Stderr, "publish: "+f+"\n", a...); os.Exit(1) }

func state(name, env string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	b, _ := os.ReadFile(filepath.Join(".state", name))
	return strings.TrimSpace(string(b))
}

func main() {
	keyPath := filepath.Join(".state", "update.key")
	if len(os.Args) >= 2 && os.Args[1] == "key" {
		if b, err := os.ReadFile(keyPath); err == nil {
			priv := ed25519.NewKeyFromSeed(b)
			fmt.Println(hex.EncodeToString(priv.Public().(ed25519.PublicKey)))
			return
		}
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		os.MkdirAll(".state", 0o755)
		if err := os.WriteFile(keyPath, priv.Seed(), 0o600); err != nil {
			die("%v", err)
		}
		fmt.Println(hex.EncodeToString(pub))
		return
	}
	if len(os.Args) < 5 || os.Args[1] != "send" {
		die("usage: publish key | publish send APP BUILD FILE [NOTES]")
	}
	app, build, file := os.Args[2], os.Args[3], os.Args[4]
	notes := strings.Join(os.Args[5:], " ")
	seed, err := os.ReadFile(keyPath)
	if err != nil {
		die("no signing key (%v): run `publish key` first", err)
	}
	server, token := state("update-server", "KOBO_SERVER"), state("update-token", "KOBO_TOKEN")
	if server == "" || token == "" {
		die("server and token needed (dev/.state/update-server, update-token)")
	}
	bin, err := os.ReadFile(file)
	if err != nil {
		die("%v", err)
	}
	sum := sha256.Sum256(bin)
	sha := hex.EncodeToString(sum[:])
	seq := time.Now().Unix()
	// what is signed: which app, which build, when, and exactly which bytes
	msg := fmt.Sprintf("%s\n%s\n%d\n%s", app, build, seq, sha)
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), []byte(msg))

	var gz bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	zw.Write(bin)
	zw.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range map[string]string{"app": app, "build": build, "seq": fmt.Sprint(seq), "sha256": sha,
		"sig": hex.EncodeToString(sig), "notes": notes} {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", app+".gz")
	fw.Write(gz.Bytes())
	mw.Close()
	req, _ := http.NewRequest("POST", strings.TrimRight(server, "/")+"/api/kobo/firmware", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		die("upload: %v", err)
	}
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		die("server said %d: %s", resp.StatusCode, out)
	}
	fmt.Printf("published %s build %s (%d KB gzipped, seq %d)\n", app, build, gz.Len()/1024, seq)
}
