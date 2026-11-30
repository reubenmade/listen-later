package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/gliderlabs/ssh"
	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

// newSSHServer builds the server; main serves it on TCP and, with -usb, the
// same instance also answers on the USB serial port.
func newSSHServer(addr, dir string) (*ssh.Server, error) {
	signer, err := loadHostKey(dir)
	if err != nil {
		return nil, fmt.Errorf("host key: %w", err)
	}
	keys := &keyring{path: filepath.Join(dir, "authorized_keys")}
	if n := keys.load(); n == 0 {
		log.Printf("WARNING: no usable keys in %s — nobody can log in", keys.path)
	} else {
		log.Printf("loaded %d authorized key(s)", n)
	}

	srv := &ssh.Server{
		Addr:    addr,
		Handler: handleSession,
		PublicKeyHandler: func(ctx ssh.Context, key ssh.PublicKey) bool {
			ok := keys.allowed(key)
			if !ok {
				log.Printf("auth: rejected key from %s", ctx.RemoteAddr())
			}
			return ok
		},
		SubsystemHandlers: map[string]ssh.SubsystemHandler{
			"sftp": func(s ssh.Session) {
				server, err := sftp.NewServer(s)
				if err != nil {
					log.Printf("sftp: %v", err)
					return
				}
				if err := server.Serve(); err != nil && !errors.Is(err, io.EOF) {
					log.Printf("sftp: %v", err)
				}
				s.Exit(0)
				server.Close()
			},
		},
	}
	srv.AddHostKey(signer)
	log.Printf("kobod: ssh listening on %s (state %s)", addr, dir)
	return srv, nil
}

func sessionEnv() []string {
	self, _ := os.Executable()
	return []string{
		"PATH=" + filepath.Dir(self) + ":/sbin:/bin:/usr/sbin:/usr/bin:/usr/local/bin",
		"HOME=/",
		"USER=root",
		"SHELL=/bin/sh",
		"LD_LIBRARY_PATH=/usr/local/Kobo",
	}
}

func handleSession(s ssh.Session) {
	var cmd *exec.Cmd
	if raw := s.RawCommand(); raw != "" {
		cmd = exec.Command("/bin/sh", "-c", raw)
	} else {
		cmd = exec.Command("/bin/sh", "-l")
	}
	cmd.Env = sessionEnv()
	cmd.Dir = "/"
	if st, err := os.Stat("/mnt/onboard/.adds"); err == nil && st.IsDir() {
		cmd.Dir = "/mnt/onboard/.adds"
	}

	ptyReq, winCh, isPty := s.Pty()
	if isPty {
		cmd.Env = append(cmd.Env, "TERM="+ptyReq.Term)
		f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: uint16(ptyReq.Window.Height), Cols: uint16(ptyReq.Window.Width)})
		if err != nil {
			fmt.Fprintf(s.Stderr(), "kobod: pty: %v\r\n", err)
			s.Exit(1)
			return
		}
		go func() {
			for w := range winCh {
				pty.Setsize(f, &pty.Winsize{Rows: uint16(w.Height), Cols: uint16(w.Width)})
			}
		}()
		go io.Copy(f, s)
		done := make(chan struct{})
		go func() { io.Copy(s, f); close(done) }()
		// Client vanished (Wi-Fi drop, closed terminal): hang up the shell.
		go func() {
			select {
			case <-s.Context().Done():
				f.Close()
				cmd.Process.Signal(syscall.SIGHUP)
			case <-done:
			}
		}()
		err = cmd.Wait()
		// Drain what the shell printed just before exiting, but don't wait on
		// background children that still hold the pty.
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
		}
		f.Close()
		s.Exit(exitCode(err))
		return
	}

	// No pty: plain pipes, own process group so a dropped client (Ctrl-C on
	// `dev log`) takes the whole pipeline down. `kobod detach` escapes this
	// with its own session.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = s
	cmd.Stderr = s.Stderr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.Exit(1)
		return
	}
	// If the command exits while a grandchild still holds our pipes, don't
	// hang the session forever.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(s.Stderr(), "kobod: %v\n", err)
		s.Exit(127)
		return
	}
	go func() {
		io.Copy(stdin, s)
		stdin.Close()
	}()
	finished := make(chan struct{})
	go func() {
		select {
		case <-s.Context().Done():
			syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-finished:
		}
	}()
	err = cmd.Wait()
	close(finished)
	s.Exit(exitCode(err))
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

// keyring re-reads authorized_keys on every auth attempt (so adding a key
// needs no restart) but keeps the last good set in memory for when the state
// dir is unmounted (USB mass storage).
type keyring struct {
	path string
	mu   sync.Mutex
	keys []ssh.PublicKey
}

func (k *keyring) load() int {
	data, err := os.ReadFile(k.path)
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil {
		return len(k.keys)
	}
	var keys []ssh.PublicKey
	for len(bytes.TrimSpace(data)) > 0 {
		pk, _, _, rest, err := gossh.ParseAuthorizedKey(data)
		if err != nil {
			break
		}
		keys = append(keys, pk)
		data = rest
	}
	if len(keys) > 0 {
		k.keys = keys
	}
	return len(k.keys)
}

func (k *keyring) allowed(key ssh.PublicKey) bool {
	k.load()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, a := range k.keys {
		if ssh.KeysEqual(a, key) {
			return true
		}
	}
	return false
}

func loadHostKey(dir string) (gossh.Signer, error) {
	path := filepath.Join(dir, "hostkey")
	if data, err := os.ReadFile(path); err == nil {
		if signer, err := gossh.ParsePrivateKey(data); err == nil {
			return signer, nil
		}
		log.Printf("hostkey unreadable, regenerating")
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := gossh.MarshalPrivateKey(priv, "kobod")
	if err != nil {
		return nil, err
	}
	// Best effort: an unwritable state dir just means a fresh key per boot.
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		log.Printf("hostkey not persisted: %v", err)
	}
	return gossh.NewSignerFromKey(priv)
}
