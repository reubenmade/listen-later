package main

import (
	"fmt"
	"image"
	"log"
	"sort"
	"sync/atomic"
	"time"
)

// Bluetooth. The radio is run by Kobo's own daemon (mtkbtd), which speaks a
// BlueZ-shaped D-Bus API; the backend (bt_device.go) drives it. This file is
// the panel: on/off, paired devices, scanning, pairing.

// BTDev is one device the adapter knows about.
type BTDev struct {
	Path      string
	Name      string
	Addr      string
	Icon      string // BlueZ icon name: "input-keyboard", "audio-card", …
	Paired    bool
	Connected bool
}

type btBackend interface {
	Powered() bool
	SetPower(on bool) error
	Devices() ([]BTDev, error)
	Scan(on bool) error
	Pair(path string) error // pair, trust and connect; blocks until done
	Connect(path string) error
	Disconnect(path string) error
	Forget(path string) error
	PlayTest() error // a short chime through the connected headphones / speaker
}

var (
	BT btBackend
	// btOn mirrors the adapter's power state without a D-Bus round trip: the
	// light-sleep check reads it many times a second. A suspend would drop
	// every connection, so the device does not doze while Bluetooth is on.
	btOn atomic.Bool
	// btNotice carries pairing prompts from the daemon (a PIN to type on the
	// keyboard, a code to confirm) to whatever panel is open.
	btNotice func(msg string)
)

func btKind(icon string) string {
	switch icon {
	case "input-keyboard":
		return "keyboard"
	case "input-mouse", "input-tablet", "input-gaming":
		return "input device"
	case "audio-card", "audio-headset", "audio-headphones":
		return "headphones / speaker"
	case "phone":
		return "phone"
	case "computer":
		return "computer"
	}
	return ""
}

type BTPanel struct {
	rect    image.Rectangle
	powered bool
	devs    []BTDev
	status  string
	busy    bool // an operation is in flight: taps wait
	scanEnd time.Time
	btns    []*Button
	rows    []btRow
	gen     int // bumps on close so late callbacks are dropped
}

type btRow struct {
	r      image.Rectangle
	forget image.Rectangle
	dev    BTDev
}

func NewBTPanel(a *App) *BTPanel {
	p := &BTPanel{rect: image.Rect(0, 0, a.W, min(a.H-80, 1400))}
	btNotice = func(msg string) {
		a.Async <- func() {
			p.status = msg
			p.repaint(a)
		}
	}
	p.refresh(a)
	return p
}

func (p *BTPanel) Rect() image.Rectangle { return p.rect }

// Reshape keeps the devices and any operation in flight; only the footprint
// changes (rows and buttons are laid out again on every render).
func (p *BTPanel) Reshape(a *App) Modal {
	p.rect = image.Rect(0, 0, a.W, min(a.H-80, 1400))
	return p
}

// run does a blocking backend call off the main loop, then reports back.
func (p *BTPanel) run(a *App, doing string, f func() error, done string) {
	if p.busy || BT == nil {
		return
	}
	p.busy, p.status = true, doing
	p.repaint(a)
	gen := p.gen
	go func() {
		err := f()
		a.Async <- func() {
			if gen != p.gen {
				return
			}
			p.busy = false
			p.status = done
			if err != nil {
				log.Printf("bt: %s failed: %v", doing, err)
				p.status = "Didn't work: " + shortErr(err)
			}
			p.refresh(a)
			p.repaint(a)
		}
	}()
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 70 {
		s = s[:70] + "…"
	}
	return s
}

// refresh re-reads the adapter. Cheap; called on the main loop.
func (p *BTPanel) refresh(a *App) {
	if BT == nil {
		p.status = "Bluetooth isn't available in this build."
		return
	}
	p.powered = BT.Powered()
	btOn.Store(p.powered)
	p.devs = nil
	if p.powered {
		devs, err := BT.Devices()
		if err != nil {
			p.status = "Can't read devices: " + shortErr(err)
		}
		// paired first, then by name; unnamed strangers are noise
		for _, d := range devs {
			if d.Paired || d.Name != "" {
				p.devs = append(p.devs, d)
			}
		}
		sort.SliceStable(p.devs, func(i, j int) bool {
			if p.devs[i].Paired != p.devs[j].Paired {
				return p.devs[i].Paired
			}
			return p.devs[i].Name < p.devs[j].Name
		})
	}
}

func (p *BTPanel) repaint(a *App) {
	if a.modal != Modal(p) {
		return
	}
	p.Render(a)
	a.D.Refresh(p.rect, RefreshAuto)
}

// anyAudio: something that can play sound is connected.
func (p *BTPanel) anyAudio() bool {
	for _, d := range p.devs {
		if d.Connected && (d.Icon == "audio-card" || d.Icon == "audio-headset" || d.Icon == "audio-headphones") {
			return true
		}
	}
	return false
}

func (p *BTPanel) scanning() bool { return time.Now().Before(p.scanEnd) }

func (p *BTPanel) startScan(a *App) {
	if p.busy || BT == nil || !p.powered {
		return
	}
	if err := BT.Scan(true); err != nil {
		p.status = "Scan didn't start: " + shortErr(err)
		p.repaint(a)
		return
	}
	p.scanEnd = time.Now().Add(20 * time.Second)
	p.status = "Looking for devices… put yours in pairing mode."
	p.repaint(a)
	gen := p.gen
	go func() { // the list fills in as devices answer
		for i := 0; i < 5; i++ {
			time.Sleep(4 * time.Second)
			last := i == 4
			a.Async <- func() {
				if gen != p.gen {
					return
				}
				if last {
					BT.Scan(false)
					p.scanEnd = time.Time{}
					p.status = "Tap a device to pair with it."
				}
				if !p.busy {
					p.refresh(a)
					p.repaint(a)
				}
			}
		}
	}()
}

func (p *BTPanel) Render(a *App) {
	c := a.D.Canvas()
	r := p.rect
	FillRect(c, r, 255)
	FillRect(c, image.Rect(0, r.Max.Y-5, a.W, r.Max.Y), 0)
	m := ccM
	DrawStringTop(c, H1, "Bluetooth", m, 22, 0)

	toggle := "Turn on"
	if p.powered {
		toggle = "Turn off"
	}
	p.btns = []*Button{
		{R: image.Rect(a.W-m-170, 26, a.W-m, 96), Label: "close", OnTap: func() { p.close(a) }},
		{R: image.Rect(m, 130, m+300, 220), Label: toggle, Bold: true, Fill: !p.powered, OnTap: func() {
			on := !p.powered
			word := map[bool]string{true: "Turning Bluetooth on…", false: "Turning Bluetooth off…"}[on]
			p.run(a, word, func() error { return BT.SetPower(on) }, "")
		}},
	}
	if p.powered {
		label := "Scan"
		if p.scanning() {
			label = "Scanning…"
		}
		p.btns = append(p.btns, &Button{R: image.Rect(m+324, 130, m+624, 220), Label: label, OnTap: func() { p.startScan(a) }})
	}
	if p.powered && p.anyAudio() {
		p.btns = append(p.btns, &Button{R: image.Rect(m+648, 130, m+948, 220), Label: "Test sound", OnTap: func() {
			p.run(a, "Playing a test sound…", func() error { return BT.PlayTest() }, "Test sound played.")
		}})
	}
	for _, b := range p.btns {
		b.Draw(c)
	}

	y := 250
	if p.status != "" {
		y = WrapDraw(c, Body, p.status, m, y, a.W-2*m, 0) + 14
	}
	HLine(c, m, a.W-m, y, 2, 140)
	y += 18

	p.rows = nil
	if !p.powered {
		DrawStringTop(c, Body, "Off. While Bluetooth is on the Kobo stays fully awake,", m, y, 90)
		DrawStringTop(c, Body, "which uses more battery.", m, y+Body.Line, 90)
		return
	}
	const rowH = 112
	section := ""
	for _, d := range p.devs {
		want := "NEARBY"
		if d.Paired {
			want = "PAIRED"
		}
		if want != section {
			section = want
			DrawTracked(c, Small, section, m, y+6, 90, 3)
			y += Small.Line + 16
		}
		if y+rowH > r.Max.Y-20 {
			DrawStringTop(c, Small, "…more devices than fit; scan again nearer the one you want", m, y, 110)
			break
		}
		row := btRow{r: image.Rect(m, y, a.W-m, y+rowH-12), dev: d}
		name := d.Name
		if name == "" {
			name = d.Addr
		}
		StrokeRect(c, row.r, 2, 0)
		DrawStringTop(c, Bold, fitText(Bold, name, a.W-2*m-260), m+20, y+10, 0)
		state := "tap to pair"
		switch {
		case d.Connected:
			state = "connected · tap to disconnect"
		case d.Paired:
			state = "paired · tap to connect"
		}
		if k := btKind(d.Icon); k != "" {
			state = k + " · " + state
		}
		DrawStringTop(c, Small, state, m+20, y+56, 90)
		if d.Paired {
			row.forget = image.Rect(a.W-m-200, y+14, a.W-m-16, y+rowH-26)
			StrokeRect(c, row.forget, 2, 0)
			DrawStringTop(c, Small, "forget", row.forget.Min.X+(row.forget.Dx()-Measure(Small, "forget"))/2, row.forget.Min.Y+18, 0)
		}
		p.rows = append(p.rows, row)
		y += rowH
	}
	if len(p.devs) == 0 {
		DrawStringTop(c, Body, "Nothing paired yet. Tap Scan, then put your keyboard or", m, y, 90)
		DrawStringTop(c, Body, "headphones in pairing mode.", m, y+Body.Line, 90)
	}
}

func (p *BTPanel) close(a *App) {
	p.gen++
	btNotice = nil
	if BT != nil && p.scanning() {
		BT.Scan(false)
	}
	a.CloseModal()
}

func (p *BTPanel) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	pt := image.Pt(t.X, t.Y)
	if !pt.In(p.rect) {
		p.close(a)
		return
	}
	if hitButtons(a, t, p.btns) || p.busy {
		return
	}
	for _, row := range p.rows {
		d := row.dev
		name := d.Name
		if name == "" {
			name = d.Addr
		}
		switch {
		case d.Paired && pt.In(row.forget):
			p.run(a, "Forgetting "+name+"…", func() error { return BT.Forget(d.Path) }, name+" forgotten.")
		case !pt.In(row.r):
			continue
		case d.Connected:
			p.run(a, "Disconnecting "+name+"…", func() error { return BT.Disconnect(d.Path) }, name+" disconnected.")
		case d.Paired:
			p.run(a, "Connecting to "+name+"…", func() error { return BT.Connect(d.Path) }, "Connected to "+name+".")
		default:
			p.run(a, fmt.Sprintf("Pairing with %s… this can take half a minute.", name),
				func() error { return BT.Pair(d.Path) }, "Paired with "+name+".")
		}
		return
	}
}
