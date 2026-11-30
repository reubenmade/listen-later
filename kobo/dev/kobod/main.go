// kobod is the on-device dev agent: a tiny pure-Go SSH server (shell, exec,
// sftp/scp, public-key auth only) plus an mDNS responder so the Kobo answers
// to `kobo.local`. One static ARM binary, no dropbear, no rootfs changes
// needed to try it (it runs happily from /tmp).
//
//	kobod serve  [-dir STATE] [-addr :22] [-name kobo] [-daemon]
//	kobod detach CMD [ARGS...]   run CMD fully detached (survives the ssh session)
//	kobod shot   [-rot N]        framebuffer screenshot as PNG on stdout
//	kobod keyheld CODE...        exit 0 if a gpio key (page button) is held
//
// STATE holds `authorized_keys` and the generated `hostkey`. Both are read into
// memory and no file under STATE stays open, so the daemon never pins
// /mnt/onboard (Nickel must be able to unmount it for USB mass storage).
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		serveCmd(os.Args[2:])
	case "supervise":
		superviseCmd(os.Args[2:])
	case "detach":
		detachCmd(os.Args[2:])
	case "shot":
		shotCmd(os.Args[2:])
	case "keyheld":
		keyheldCmd(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: kobod serve [-dir DIR] [-addr :22] [-name kobo] [-daemon] | detach CMD... | shot [-rot N]")
	os.Exit(2)
}

func serveCmd(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dir := fs.String("dir", ".", "state dir (authorized_keys, hostkey)")
	addr := fs.String("addr", ":22", "listen address")
	name := fs.String("name", "kobo", "mDNS host name (<name>.local)")
	iface := fs.String("iface", "wlan0", "interface to announce on (empty = any)")
	logPath := fs.String("log", "/tmp/kobod.log", "log file when daemonized")
	daemon := fs.Bool("daemon", false, "fork into the background")
	usb := fs.Bool("usb", false, "serve a rescue shell on USB serial while Nickel is not running")
	fs.Parse(args)

	if *daemon {
		// Detach a SUPERVISOR in its own session; it keeps a `serve` child
		// alive forever. kobod is the only way into a device with no working
		// UI, so one panic must never be the end of it (2026-11-30: it died
		// once under Nickel and the device was unreachable until a reboot).
		null, _ := os.Open(os.DevNull)
		self, err := os.Executable()
		if err != nil {
			self = os.Args[0]
		}
		child := exec.Command(self, "supervise", "-dir", *dir, "-addr", *addr, "-name", *name, "-iface", *iface, "-log", *logPath)
		if *usb {
			child.Args = append(child.Args, "-usb")
		}
		child.Stdin, child.Stdout, child.Stderr = null, nil, nil
		child.Dir = "/"
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "kobod: daemonize:", err)
			os.Exit(1)
		}
		return
	}

	log.SetFlags(log.LstdFlags)
	ensurePTS()
	go mdnsLoop(*name, *iface)
	srv, err := newSSHServer(*addr, *dir)
	if err != nil {
		log.Fatalf("kobod: %v", err)
	}
	if *usb {
		go usbRescueLoop(srv)
	}
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("kobod: %v", err)
	}
}

// superviseCmd runs `serve` with the same flags in a loop, appending its output
// (including any panic trace) to the log, which is trimmed when it grows.
func superviseCmd(args []string) {
	logPath := "/tmp/kobod.log"
	var pass []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-log" && i+1 < len(args) {
			logPath = args[i+1]
			i++
			continue
		}
		pass = append(pass, args[i])
	}
	self, err := os.Executable()
	if err != nil {
		self = os.Args[0]
	}
	for {
		if st, err := os.Stat(logPath); err == nil && st.Size() > 512<<10 {
			if data, err := os.ReadFile(logPath); err == nil {
				os.WriteFile(logPath, data[len(data)-(128<<10):], 0o644)
			}
		}
		lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			lf, _ = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		}
		c := exec.Command(self, append([]string{"serve"}, pass...)...)
		c.Stdout, c.Stderr = lf, lf
		c.Dir = "/"
		start := time.Now()
		err = c.Run()
		fmt.Fprintf(lf, "%s kobod: serve exited (%v) after %s — restarting\n", time.Now().Format("2006/01/02 15:04:05"), err, time.Since(start).Round(time.Second))
		lf.Sync()
		lf.Close()
		if time.Since(start) < 5*time.Second {
			time.Sleep(5 * time.Second) // port busy / crash loop: don't spin
		} else {
			time.Sleep(time.Second)
		}
	}
}

// detachCmd starts a command in its own session with stdio on /dev/null and
// returns immediately. This is how a dev session outlives the ssh connection
// that started it (and the Wi-Fi drop when Nickel dies).
func detachCmd(args []string) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		usage()
	}
	null, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	c := exec.Command(args[0], args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = null, null, null
	c.Dir = "/"
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "kobod detach:", err)
		os.Exit(1)
	}
	fmt.Println(c.Process.Pid)
}
