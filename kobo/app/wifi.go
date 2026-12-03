package main

import (
	"fmt"
	"image"
	"log"
	"sort"
	"time"
)

// Wi-Fi networks. The radio is run by wpa_supplicant with Nickel's own
// wpa_supplicant.conf, so a network joined here is known to Kobo mode too
// (and the other way round). The backend (wifi_device.go) talks to it through
// wpa_cli; this file is the panel: what's in range, join, forget.

// WifiNet is one network: in range, saved, or both.
type WifiNet struct {
	SSID    string
	Signal  int    // dBm; 0 = not in range
	Secure  bool   // needs a password
	SAE     bool   // WPA3 only
	Unsupp  string // why it can't be joined here ("" = it can)
	Saved   bool
	ID      int // wpa_supplicant network id when saved, else -1
	Current bool
}

type wifiBackend interface {
	Ready() bool                                 // the supplicant is answering
	Networks(scan bool) ([]WifiNet, error)       // scan blocks for a few seconds
	Join(n WifiNet, pass string) (string, error) // returns the address got
	Forget(n WifiNet) error
}

var (
	Wifi wifiBackend
	// wifiPanelOpen holds the radio up while the panel (or its password
	// keyboard) is on screen: the policy must not drop it mid-join.
	wifiPanelOpen bool
)

type WifiPanel struct {
	rect   image.Rectangle
	nets   []WifiNet
	status string
	busy   bool
	loaded bool
	btns   []*Button
	rows   []wifiRow
	gen    int
}

type wifiRow struct {
	r      image.Rectangle
	forget image.Rectangle
	net    WifiNet
}

func NewWifiPanel(a *App) *WifiPanel {
	p := &WifiPanel{rect: image.Rect(0, 0, a.W, min(a.H-80, 1400))}
	wifiPanelOpen = true
	if Wifi == nil {
		p.status = "Wi-Fi settings aren't available in this build."
		return p
	}
	// "On" means the radio is up, not that the supplicant answers: it stays
	// alive when the policy powers the chip down after a sync, and a scan
	// asked of it then finds nothing — every saved network reads "not in
	// range" with the radio simply off.
	if WifiUp() && Wifi.Ready() {
		p.load(a, true, "Looking for networks…")
		return p
	}
	// Radio off: raise it, and list once it is up (or the bring-up has given
	// up waiting for a known network) and the supplicant answers.
	p.busy, p.status = true, "Turning Wi-Fi on…"
	wifiSet(a, true, nil)
	gen := p.gen
	go func() {
		ok := false
		for i := 0; i < 40 && !ok; i++ {
			time.Sleep(2 * time.Second)
			ok = Wifi.Ready() && (WifiUp() || !wifiBusy.Load())
		}
		a.Async <- func() {
			if gen != p.gen {
				return
			}
			p.busy = false
			if !ok {
				p.status = "Wi-Fi didn't come on. Close this and try again."
				p.repaint(a)
				return
			}
			p.load(a, true, "Looking for networks…")
		}
	}()
	return p
}

func (p *WifiPanel) Rect() image.Rectangle { return p.rect }

// Reshape keeps the scan and its state; only the panel's footprint changes
// (rows and buttons are laid out again on every render).
func (p *WifiPanel) Reshape(a *App) Modal {
	p.rect = image.Rect(0, 0, a.W, min(a.H-80, 1400))
	return p
}

func (p *WifiPanel) repaint(a *App) {
	if a.modal != Modal(p) {
		return
	}
	p.Render(a)
	a.D.Refresh(p.rect, RefreshAuto)
}

// load re-reads the network list off the main loop.
func (p *WifiPanel) load(a *App, scan bool, doing string) {
	if p.busy {
		return
	}
	p.busy = true
	if doing != "" {
		p.status = doing
	}
	p.repaint(a)
	gen := p.gen
	go func() {
		nets, err := Wifi.Networks(scan)
		a.Async <- func() {
			if gen != p.gen {
				return
			}
			p.busy, p.loaded = false, true
			if err != nil {
				log.Printf("wifi: list failed: %v", err)
				p.status = "Can't read networks: " + shortErr(err)
			} else {
				p.nets = sortNets(nets)
				if doing != "" {
					p.status = ""
				}
			}
			p.repaint(a)
		}
	}()
}

// sortNets: the one in use, then saved ones in range, then the rest by
// strength; saved networks that are out of range go last.
func sortNets(nets []WifiNet) []WifiNet {
	rank := func(n WifiNet) int {
		switch {
		case n.Current:
			return 0
		case n.Signal == 0:
			return 3
		case n.Saved:
			return 1
		}
		return 2
	}
	sort.SliceStable(nets, func(i, j int) bool {
		ri, rj := rank(nets[i]), rank(nets[j])
		if ri != rj {
			return ri < rj
		}
		if nets[i].Signal != nets[j].Signal {
			return nets[i].Signal > nets[j].Signal
		}
		return nets[i].SSID < nets[j].SSID
	})
	return nets
}

// join runs a connection attempt, then re-reads the list.
func (p *WifiPanel) join(a *App, n WifiNet, pass string) {
	if p.busy {
		return
	}
	p.busy, p.status = true, "Joining "+n.SSID+"… this can take half a minute."
	p.repaint(a)
	gen := p.gen
	go func() {
		ip, err := Wifi.Join(n, pass)
		nets, lerr := Wifi.Networks(false)
		a.Async <- func() {
			wifiTouch()
			if gen != p.gen {
				return
			}
			p.busy = false
			if lerr == nil {
				p.nets = sortNets(nets)
			}
			switch {
			case err != nil:
				log.Printf("wifi: join %q failed: %v", n.SSID, err)
				p.status = "Couldn't join " + n.SSID + ": " + shortErr(err)
				if p.deaf() {
					p.status += ". The radio hears no networks at all: it is probably stuck, and Restart (in the control centre) clears it."
				}
			case ip != "":
				p.status = "Connected to " + n.SSID + " · " + ip
			default:
				p.status = "Connected to " + n.SSID + "."
			}
			p.repaint(a)
		}
	}()
}

func (p *WifiPanel) askPassword(a *App, n WifiNet) {
	a.ShowModal(NewKeyboard(a, "Password for "+fitText(H2, n.SSID, a.W-400), func(text string) {
		a.ShowModal(p)
		switch {
		case text == "":
		case len(text) < 8 || len(text) > 63:
			p.status = "A Wi-Fi password is 8 to 63 characters; that one was " + fmt.Sprint(len(text)) + "."
			p.repaint(a)
		default:
			p.join(a, n, text)
		}
	}))
}

func (p *WifiPanel) Render(a *App) {
	c := a.D.Canvas()
	r := p.rect
	FillRect(c, r, 255)
	FillRect(c, image.Rect(0, r.Max.Y-5, a.W, r.Max.Y), 0)
	m := ccM
	DrawStringTop(c, H1, "Wi-Fi", m, 22, 0)

	keep := "Keep on 4 h"
	if WifiKept() {
		keep = "Stop keeping on"
	}
	p.btns = []*Button{
		{R: image.Rect(a.W-m-170, 26, a.W-m, 96), Label: "close", OnTap: func() { p.close(a) }},
		{R: image.Rect(m, 130, m+300, 220), Label: "Scan", Bold: true, OnTap: func() {
			if Wifi != nil && !p.busy {
				p.load(a, true, "Looking for networks…")
			}
		}},
		{R: image.Rect(m+324, 130, m+704, 220), Label: keep, Fill: WifiKept(), OnTap: func() {
			setWifiKeep(!WifiKept())
			wifiTouch()
			p.repaint(a)
		}},
	}
	for _, b := range p.btns {
		b.Draw(c)
	}

	y := 250
	note := p.status
	if note == "" && p.deaf() {
		// Not one network heard, not even a neighbour's: that is the radio,
		// not the place. Saying "not in range" here sends people looking for
		// a router that is fine.
		note = "The radio heard no networks at all, so it is probably stuck rather than out of range. Scan once more; if that finds nothing either, Restart (in the control centre) clears it."
	}
	if note == "" {
		note = "Off by itself after a sync unless kept on. Networks joined here are known in Kobo mode too."
		if WifiKept() {
			note = "Kept on until " + wifiKeepUntil.Format("15:04") + " — this drains the battery."
		}
	}
	y = WrapDraw(c, Body, note, m, y, a.W-2*m, 0) + 14
	HLine(c, m, a.W-m, y, 2, 140)
	y += 18

	p.rows = nil
	const rowH = 112
	section := ""
	for _, n := range p.nets {
		want := "IN RANGE"
		if n.Signal == 0 && !n.Current {
			want = "SAVED, NOT IN RANGE"
			if p.deaf() {
				want = "SAVED"
			}
		}
		if want != section {
			section = want
			DrawTracked(c, Small, section, m, y+6, 90, 3)
			y += Small.Line + 16
		}
		if y+rowH > r.Max.Y-20 {
			DrawStringTop(c, Small, "…more networks than fit; the strongest are shown", m, y, 110)
			break
		}
		row := wifiRow{r: image.Rect(m, y, a.W-m, y+rowH-12), net: n}
		if n.Current {
			FillRect(c, image.Rect(m, y, m+10, y+rowH-12), 0)
		}
		StrokeRect(c, row.r, 2, 0)
		drawSignalBars(c, m+28, y+68, n.Signal)
		DrawStringTop(c, Bold, fitText(Bold, n.SSID, a.W-2*m-360), m+100, y+10, 0)
		DrawStringTop(c, Small, wifiRowState(n), m+100, y+56, 90)
		if n.Saved {
			row.forget = image.Rect(a.W-m-200, y+14, a.W-m-16, y+rowH-26)
			StrokeRect(c, row.forget, 2, 0)
			DrawStringTop(c, Small, "forget", row.forget.Min.X+(row.forget.Dx()-Measure(Small, "forget"))/2, row.forget.Min.Y+18, 0)
		}
		p.rows = append(p.rows, row)
		y += rowH
	}
	if len(p.nets) == 0 && p.loaded && !p.busy {
		DrawStringTop(c, Body, "No networks found. Tap Scan to look again.", m, y, 90)
	}
}

// deaf: the list has been read and holds no network that was actually heard.
func (p *WifiPanel) deaf() bool {
	if !p.loaded || p.busy {
		return false
	}
	for _, n := range p.nets {
		if n.Signal != 0 || n.Current {
			return false
		}
	}
	return true
}

func wifiRowState(n WifiNet) string {
	switch {
	case n.Current:
		return "connected"
	case n.Unsupp != "":
		return n.Unsupp
	case n.Saved && n.Signal == 0:
		return "saved · not seen in the last scan · tap to try"
	case n.Saved:
		return "saved · tap to connect"
	case n.Secure:
		return "password needed · tap to join"
	}
	return "open network · tap to join"
}

// drawSignalBars: four rising bars with their feet at (x, base); the ones the
// signal earns are black, the rest grey outlines.
func drawSignalBars(c *image.RGBA, x, base, dbm int) {
	n := 0
	switch {
	case dbm == 0:
	case dbm >= -55:
		n = 4
	case dbm >= -67:
		n = 3
	case dbm >= -78:
		n = 2
	default:
		n = 1
	}
	for i := 0; i < 4; i++ {
		r := image.Rect(x+i*13, base-12-i*10, x+i*13+9, base)
		if i < n {
			FillRect(c, r, 0)
		} else {
			StrokeRect(c, r, 2, 170)
		}
	}
}

func (p *WifiPanel) close(a *App) {
	p.gen++
	wifiPanelOpen = false
	wifiTouch() // the radio lingers the usual grace, then the policy drops it
	a.CloseModal()
}

func (p *WifiPanel) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	if !pt.In(p.rect) {
		p.close(a)
		return
	}
	if hitButtons(a, t, p.btns) || p.busy || Wifi == nil {
		return
	}
	for _, row := range p.rows {
		n := row.net
		switch {
		case n.Saved && pt.In(row.forget):
			p.busy, p.status = true, "Forgetting "+n.SSID+"…"
			p.repaint(a)
			gen := p.gen
			go func() {
				err := Wifi.Forget(n)
				a.Async <- func() {
					if gen != p.gen {
						return
					}
					p.busy = false
					if err != nil {
						p.status = "Couldn't forget it: " + shortErr(err)
						p.repaint(a)
						return
					}
					p.load(a, false, "")
					p.status = n.SSID + " forgotten."
					p.repaint(a)
				}
			}()
		case !pt.In(row.r):
			continue
		case n.Current:
			p.status = "Already connected to " + n.SSID + "."
			p.repaint(a)
		case n.Unsupp != "":
			p.status = n.SSID + ": " + n.Unsupp + "."
			p.repaint(a)
		case n.Saved || !n.Secure:
			// A saved network the last scan missed is still worth trying:
			// the list may be stale, and joining makes the radio look for it.
			p.join(a, n, "")
		default:
			p.askPassword(a, n)
		}
		return
	}
}
