//go:build !sim

package main

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// wpaWifi drives wpa_supplicant through wpa_cli. Arguments go straight to
// exec (never through a shell), and network names travel as hex, so nothing a
// network calls itself or a password contains can be misread as a command.
type wpaWifi struct{}

func init() { Wifi = wpaWifi{} }

func wpa(args ...string) (string, error) {
	return wpaWithin(6*time.Second, args...)
}

// wpaWithin runs wpa_cli and stops waiting after d. Not CommandContext: that
// kills on time but then still waits for the process to be reaped, and a
// wpa_cli behind a supplicant stuck in the driver is exactly what never is.
func wpaWithin(d time.Duration, args ...string) (string, error) {
	full := append([]string{"-p", "/var/run/wpa_supplicant", "-i", wlan}, args...)
	c := exec.Command("wpa_cli", full...)
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		return "", fmt.Errorf("wpa_cli %s: %v", args[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		s := strings.TrimSpace(buf.String())
		if err != nil {
			return s, fmt.Errorf("wpa_cli %s: %v", args[0], err)
		}
		return s, nil
	case <-time.After(d):
		c.Process.Kill()
		return "", fmt.Errorf("wpa_cli %s: no answer in %s", args[0], d)
	}
}

// wpaOK runs a command that answers "OK".
func wpaOK(args ...string) error {
	out, err := wpa(args...)
	if err != nil {
		return err
	}
	if out != "OK" {
		return fmt.Errorf("%s: %s", args[0], out)
	}
	return nil
}

func (wpaWifi) Ready() bool {
	// Asked on the UI thread too (opening the panel): a short leash.
	out, err := wpaWithin(2*time.Second, "ping")
	return err == nil && out == "PONG"
}

// wpaUnescape undoes wpa_cli's printf-style escaping of network names.
func wpaUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b = append(b, s[i])
			continue
		}
		i++
		switch s[i] {
		case 'x':
			if i+2 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
					b = append(b, byte(v))
					i += 2
					continue
				}
			}
			b = append(b, '\\', 'x')
		case 'n':
			b = append(b, '\n')
		case 'r':
			b = append(b, '\r')
		case 't':
			b = append(b, '\t')
		case 'e':
			b = append(b, 0x1b)
		default: // \\ and \"
			b = append(b, s[i])
		}
	}
	return string(b)
}

func wpaStatus() map[string]string {
	st := map[string]string{}
	out, _ := wpa("status")
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			st[k] = v
		}
	}
	return st
}

func (wpaWifi) Networks(scan bool) ([]WifiNet, error) {
	res, err := "", error(nil)
	if scan {
		// A scan of both bands takes this chip anything from 3 to 9 s, and
		// until it ends scan_results is the previous scan's — nothing at
		// all, straight after the radio comes on. So: wait for results,
		// and ask again if a scan was refused or came back empty.
		t0 := time.Now()
		asked, _ := wpa("scan") // "FAIL-BUSY" just means one is already running
		for i := 0; ; i++ {
			time.Sleep(time.Second)
			if res, err = wpa("scan_results"); err != nil {
				return nil, err
			}
			found := strings.Count(res, "\n")
			if (found > 0 && i >= 3) || i >= 11 {
				if found == 0 {
					wifiDeaf(asked, time.Since(t0))
				}
				break
			}
			if found == 0 && i%4 == 3 {
				asked, _ = wpa("scan")
			}
		}
	} else if res, err = wpa("scan_results"); err != nil {
		return nil, err
	}
	byName := map[string]*WifiNet{}
	var order []string
	for _, line := range strings.Split(res, "\n") {
		f := strings.SplitN(line, "\t", 5) // bssid, freq, signal, flags, ssid
		if len(f) < 5 || f[0] == "bssid" {
			continue
		}
		ssid := wpaUnescape(f[4])
		if strings.Trim(ssid, "\x00") == "" { // hidden
			continue
		}
		sig, _ := strconv.Atoi(f[2])
		flags := f[3]
		n := WifiNet{SSID: ssid, Signal: sig, ID: -1}
		psk := strings.Contains(flags, "PSK")
		sae := strings.Contains(flags, "SAE")
		switch {
		case strings.Contains(flags, "EAP"):
			n.Secure, n.Unsupp = true, "needs a username login, not supported here"
		case psk || sae:
			n.Secure, n.SAE = true, sae && !psk
		case strings.Contains(flags, "WEP"):
			n.Secure, n.Unsupp = true, "uses WEP security, not supported here"
		}
		if old, ok := byName[ssid]; ok { // several access points, one name
			if sig > old.Signal {
				old.Signal = sig
			}
			continue
		}
		byName[ssid] = &n
		order = append(order, ssid)
	}
	cur := wpaStatus()
	curID := -1
	if cur["wpa_state"] == "COMPLETED" {
		curID, _ = strconv.Atoi(cur["id"])
	}
	saved, err := wpa("list_networks")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(saved, "\n") {
		f := strings.Split(line, "\t") // id, ssid, bssid, flags
		id, err := strconv.Atoi(f[0])
		if err != nil || len(f) < 2 {
			continue
		}
		ssid := wpaUnescape(f[1])
		n, ok := byName[ssid]
		if !ok {
			n = &WifiNet{SSID: ssid, Secure: true}
			byName[ssid] = n
			order = append(order, ssid)
		}
		n.Saved, n.ID, n.Current = true, id, id == curID
		n.Unsupp = "" // it is saved, so it has worked
	}
	nets := make([]WifiNet, 0, len(order))
	for _, s := range order {
		nets = append(nets, *byName[s])
	}
	return nets, nil
}

// wifiDeaf records what there is to know when a scan heard no network at
// all. That is not a place without Wi-Fi: it is a radio that is not
// listening, and the log is the only way to find out why afterwards.
func wifiDeaf(asked string, took time.Duration) {
	st := wpaStatus()
	log.Printf("wifi: SCAN HEARD NOTHING after %s (scan said %q, supplicant state %q, operstate %q)",
		took.Round(100*time.Millisecond), asked, st["wpa_state"], strings.TrimSpace(shQuick("cat /sys/class/net/"+wlan+"/operstate 2>&1")))
	log.Printf("wifi: processes: %s", strings.Join(strings.Fields(shQuick("pidof wpa_supplicant dhcpcd udhcpc wmt_launcher 2>&1; echo '|'; ls /dev/wmtWifi /sys/class/net 2>&1")), " "))
	for _, line := range strings.Split(strings.TrimSpace(shQuick("dmesg 2>/dev/null | grep -i -E 'wlan|wmt|wifi|gen4m' | tail -n 12")), "\n") {
		log.Printf("wifi: kernel: %s", line)
	}
}

func (wpaWifi) Join(n WifiNet, pass string) (string, error) {
	prev := -1
	if st := wpaStatus(); st["wpa_state"] == "COMPLETED" {
		prev, _ = strconv.Atoi(st["id"])
	}
	id, created := n.ID, false
	if !n.Saved {
		out, err := wpa("add_network")
		if err != nil {
			return "", err
		}
		if id, err = strconv.Atoi(out); err != nil {
			return "", fmt.Errorf("add_network: %s", out)
		}
		created = true
		sid := strconv.Itoa(id)
		if err := wpaOK("set_network", sid, "ssid", hex.EncodeToString([]byte(n.SSID))); err != nil {
			wpa("remove_network", sid)
			return "", err
		}
		switch {
		case !n.Secure:
			err = wpaOK("set_network", sid, "key_mgmt", "NONE")
		case n.SAE:
			if err = wpaOK("set_network", sid, "key_mgmt", "SAE"); err == nil {
				if err = wpaOK("set_network", sid, "sae_password", `"`+pass+`"`); err == nil {
					err = wpaOK("set_network", sid, "ieee80211w", "2")
				}
			}
		default:
			// The 256-bit key derived from the password, as wpa_passphrase
			// would: no quoting to get wrong, and the password itself is
			// not what ends up in the file.
			key, kerr := pbkdf2.Key(sha1.New, pass, []byte(n.SSID), 4096, 32)
			if kerr != nil {
				err = kerr
			} else if err = wpaOK("set_network", sid, "key_mgmt", "WPA-PSK"); err == nil {
				err = wpaOK("set_network", sid, "psk", hex.EncodeToString(key))
			}
		}
		if err != nil {
			wpa("remove_network", sid)
			return "", err
		}
	}
	sid := strconv.Itoa(id)
	log.Printf("wifi: joining %q (network %d, new=%v)", n.SSID, id, created)
	back := func(why string) (string, error) {
		if created {
			wpa("remove_network", sid)
		}
		wpa("enable_network", "all")
		if prev >= 0 && prev != id {
			wpa("select_network", strconv.Itoa(prev))
			wpa("enable_network", "all")
		}
		return "", errors.New(why)
	}
	if err := wpaOK("select_network", sid); err != nil {
		return back(err.Error())
	}
	joined := false
	for i := 0; i < 50 && !joined; i++ { // 25 s
		time.Sleep(500 * time.Millisecond)
		st := wpaStatus()
		if st["wpa_state"] == "COMPLETED" && st["id"] == sid {
			joined = true
			break
		}
		if i > 6 && i%4 == 0 { // a refused key shows up as TEMP-DISABLED
			ln, _ := wpa("list_networks")
			for _, line := range strings.Split(ln, "\n") {
				if strings.HasPrefix(line, sid+"\t") && strings.Contains(line, "TEMP-DISABLED") {
					return back("the network refused the password")
				}
			}
		}
	}
	if !joined {
		if n.Secure && created {
			return back("no answer — wrong password, or too far away")
		}
		return back("no answer from the network")
	}
	// select_network switched every other network off; turn them back on so
	// whichever known network is in range gets used next time, then save.
	wpa("enable_network", "all")
	if err := wpaOK("save_config"); err != nil {
		log.Printf("wifi: joined but not saved: %v", err)
	}
	ensureDHCP()              // a bring-up that found no known network may have left none
	for i := 0; i < 40; i++ { // 20 s for an address
		if ip := wpaStatus()["ip_address"]; ip != "" {
			log.Printf("wifi: joined %q", n.SSID)
			return ip, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "", errors.New("connected, but the network gave no address")
}

func (wpaWifi) Forget(n WifiNet) error {
	if !n.Saved {
		return nil
	}
	if err := wpaOK("remove_network", strconv.Itoa(n.ID)); err != nil {
		return err
	}
	wpa("enable_network", "all")
	return wpaOK("save_config")
}

// wifiSelfTest (`listenlater wifitest`): exercise the read side over ssh.
func wifiSelfTest() {
	w := wpaWifi{}
	fmt.Println("ready:", w.Ready())
	if len(os.Args) > 2 && os.Args[2] == "bogus" {
		// A join that must fail: checks the way back to the network in use.
		t := time.Now()
		_, err := w.Join(WifiNet{SSID: "reubenos-no-such-network", Secure: true, ID: -1}, "not-a-real-password")
		fmt.Println("join failed as it should:", err, "after", time.Since(t).Round(time.Second))
		for i := 0; i < 30 && !WifiUp(); i++ {
			time.Sleep(time.Second)
		}
		fmt.Println("back up:", WifiUp(), "after", time.Since(t).Round(time.Second))
		ln, _ := wpa("list_networks")
		fmt.Println(strings.Count(ln, "\n"), "saved networks,", strings.Count(ln, "DISABLED"), "disabled")
		return
	}
	nets, err := w.Networks(true)
	fmt.Println("err:", err)
	for _, n := range sortNets(nets) {
		fmt.Printf("%4d dBm  secure=%-5v sae=%-5v saved=%-5v id=%2d cur=%-5v %q %s\n",
			n.Signal, n.Secure, n.SAE, n.Saved, n.ID, n.Current, n.SSID, n.Unsupp)
	}
}

// shQuick: a diagnostic read that must not hang a scan behind a wedged driver.
func shQuick(cmd string) string {
	out, _ := shOutTimeout(cmd, 5*time.Second)
	return out
}
