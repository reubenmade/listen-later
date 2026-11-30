//go:build linux

package main

import (
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gliderlabs/ssh"
	"golang.org/x/sys/unix"
)

// USB transport: the same ssh server, spoken over a USB serial port, for when
// Wi-Fi is gone. The Mac side is dev/usbproxy.py used as an ssh ProxyCommand,
// so every `dev` command works over the cable unchanged.
//
// Nickel creates its own configfs gadget (g1, mass storage) when it starts and
// binds it to the controller only while "Connect" is showing. We never touch
// g1. Instead we own a second gadget ("ros", ACM serial only) and the rule is:
//
//	Nickel running      -> our gadget is unbound and removed; USB is stock
//	Nickel NOT running  -> (reubenOS app, or a wedge) our gadget is bound and
//	                       ssh is served on /dev/ttyGS0 (same keys as Wi-Fi)
//
// A serial line has no connect/disconnect, so each session starts with a
// one-line handshake (usbHello / usbReady): a client that arrives while a dead
// session is still being served corrupts it, the server drops back to waiting,
// and the client's retried hello then starts a clean session.
// RNDIS (USB networking) also exists in this kernel but macOS has no driver.
const (
	gadgetRoot = "/sys/kernel/config/usb_gadget"
	gadget     = gadgetRoot + "/ros"
	acmFunc    = gadget + "/functions/acm.GS0"
	acmLink    = gadget + "/configs/c.1/acm.GS0"
	ttyGS      = "/dev/ttyGS0"
)

func usbRescueLoop(srv *ssh.Server) {
	if _, err := os.Stat(gadgetRoot); err != nil {
		log.Printf("usb: no configfs gadget support at %s — rescue console disabled", gadgetRoot)
		return
	}
	go serveSerialSSH(srv)
	for ; ; time.Sleep(3 * time.Second) {
		nickel := processRunning("nickel")
		// Debug override: keep the console even under Nickel (its own USB
		// "Connect" cannot work meanwhile). For watching a Nickel handover.
		if _, err := os.Stat("/tmp/reubenos/usb-keep"); err == nil {
			nickel = false
		}
		_, err := os.Stat(gadget)
		exists := err == nil
		switch {
		case nickel && exists:
			// Get out of the way before Nickel wants the controller.
			gadgetDown()
			log.Printf("usb: nickel is up — rescue gadget removed, USB is stock")
		case !nickel && !exists:
			if readFileTrim(gadgetRoot+"/g1/UDC") != "" {
				continue // stock gadget still holds the controller
			}
			if err := gadgetUp(); err != nil {
				log.Printf("usb: %v", err)
				gadgetDown()
				continue
			}
			log.Printf("usb: rescue console bound (%s)", ttyGS)
		}
	}
}

func gadgetUp() error {
	for _, d := range []string{gadget, gadget + "/strings/0x409", gadget + "/configs/c.1", gadget + "/configs/c.1/strings/0x409", acmFunc} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// Linux Foundation "multifunction composite gadget" ids: deliberately not
	// Kobo's, so the Mac never confuses this with the e-reader's storage.
	writeFile(gadget+"/idVendor", "0x1d6b")
	writeFile(gadget+"/idProduct", "0x0104")
	writeFile(gadget+"/bDeviceClass", "0x02") // CDC
	writeFile(gadget+"/strings/0x409/manufacturer", "reubenOS")
	writeFile(gadget+"/strings/0x409/product", "Kobo rescue console")
	writeFile(gadget+"/strings/0x409/serialnumber", "ros0001")
	writeFile(gadget+"/configs/c.1/strings/0x409/configuration", "serial")
	if _, err := os.Lstat(acmLink); err != nil {
		if err := os.Symlink(acmFunc, acmLink); err != nil {
			return err
		}
	}
	udc := firstUDC()
	if udc == "" {
		return os.ErrNotExist
	}
	return writeFile(gadget+"/UDC", udc)
}

// gadgetDown unbinds and deletes our gadget (configfs wants children first).
func gadgetDown() {
	writeFile(gadget+"/UDC", "\n")
	os.Remove(acmLink)
	for _, d := range []string{gadget + "/configs/c.1/strings/0x409", gadget + "/configs/c.1", acmFunc, gadget + "/strings/0x409", gadget} {
		os.Remove(d)
	}
}

const (
	usbHello = "KOBOD-USB-HELLO"
	usbReady = "KOBOD-USB-READY\n"
)

// ttyConn makes the gadget tty look like a network connection to the ssh server.
type ttyConn struct{ *os.File }

type ttyAddr string

func (a ttyAddr) Network() string      { return "usb" }
func (a ttyAddr) String() string       { return string(a) }
func (c ttyConn) LocalAddr() net.Addr  { return ttyAddr(ttyGS) }
func (c ttyConn) RemoteAddr() net.Addr { return ttyAddr("usb-host") }

func serveSerialSSH(srv *ssh.Server) {
	for ; ; time.Sleep(time.Second) {
		if _, err := os.Stat(gadget); err != nil {
			continue
		}
		tty, err := os.OpenFile(ttyGS, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		// Raw 8-bit pipe: no echo, no line editing, no CR/LF or flow-control
		// translation — ssh is a binary protocol.
		if t, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS); err == nil {
			t.Iflag = 0
			t.Oflag = 0
			t.Lflag = 0
			t.Cflag |= unix.CS8 | unix.CLOCAL | unix.CREAD
			t.Cc[unix.VMIN] = 1
			t.Cc[unix.VTIME] = 0
			unix.IoctlSetTermios(int(tty.Fd()), unix.TCSETS, t)
		}
		if waitHello(tty) {
			tty.WriteString(usbReady)
			log.Printf("usb: ssh session start")
			srv.HandleConn(ttyConn{tty})
			log.Printf("usb: ssh session end")
		}
		tty.Close()
	}
}

// waitHello discards input until a line that is exactly the hello arrives.
// Returns false when the tty goes away (gadget unbound, cable pulled).
func waitHello(tty *os.File) bool {
	var line []byte
	buf := make([]byte, 1)
	for {
		if n, err := tty.Read(buf); err != nil || n == 0 {
			return false
		}
		if buf[0] == '\n' {
			if string(line) == usbHello {
				return true
			}
			line = line[:0]
			continue
		}
		if len(line) < 64 {
			line = append(line, buf[0])
		} else {
			line = line[:0]
		}
	}
}

func firstUDC() string {
	m, _ := filepath.Glob("/sys/class/udc/*")
	if len(m) == 0 {
		return ""
	}
	return filepath.Base(m[0])
}

func processRunning(name string) bool {
	m, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, p := range m {
		if readFileTrim(p) == name {
			return true
		}
	}
	return false
}

func readFileTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

func writeFile(p, v string) error { return os.WriteFile(p, []byte(v), 0o644) }
