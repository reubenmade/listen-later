//go:build linux && !sim

package main

import (
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/reubenmade/kobo-pkm/kit"
)

// The Bluetooth backend: Kobo's mtkbtd over the system bus. The daemon is
// D-Bus activated (asking for it starts it) and exposes BlueZ's object model
// under the name com.kobo.mtk.bluedroid — see FIELD-NOTES.md.
const (
	btDest    = "com.kobo.mtk.bluedroid"
	btAdapter = dbus.ObjectPath("/org/bluez/hci0")
	btAgent   = dbus.ObjectPath("/reubenos/btagent")
)

type mtkBT struct {
	mu    sync.Mutex
	conn  *dbus.Conn
	agent bool
}

func init() { BT = &mtkBT{} }

func (b *mtkBT) bus() (*dbus.Conn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil && b.conn.Connected() {
		return b.conn, nil
	}
	c, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, err
	}
	b.conn, b.agent = c, false
	return c, nil
}

// running: the daemon is up. Asking it anything else would start it, and
// merely drawing a status must not do that.
func (b *mtkBT) running(c *dbus.Conn) bool {
	var has bool
	err := c.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, btDest).Store(&has)
	return err == nil && has
}

func (b *mtkBT) call(c *dbus.Conn, path dbus.ObjectPath, method string, timeout time.Duration, args ...any) error {
	done := make(chan *dbus.Call, 1)
	c.Object(btDest, path).Go(method, 0, done, args...)
	select {
	case call := <-done:
		return call.Err
	case <-time.After(timeout):
		return fmt.Errorf("%s timed out", method[strings.LastIndex(method, ".")+1:])
	}
}

func (b *mtkBT) Powered() bool {
	c, err := b.bus()
	if err != nil || !b.running(c) {
		return false
	}
	v, err := c.Object(btDest, btAdapter).GetProperty("org.bluez.Adapter1.Powered")
	on, _ := v.Value().(bool)
	return err == nil && on
}

func (b *mtkBT) SetPower(on bool) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	if !on {
		if !b.running(c) {
			btOn.Store(false)
			return nil
		}
		c.Object(btDest, btAdapter).SetProperty("org.bluez.Adapter1.Powered", dbus.MakeVariant(false))
		err := b.call(c, "/", "com.kobo.bluetooth.BluedroidManager1.Off", 15*time.Second)
		btOn.Store(false)
		// Stop the daemons too: Bluetooth shares its chip with Wi-Fi, and a
		// daemon left holding the Bluetooth side is one more thing that can
		// be in the way when the radio is next powered up. Asking for
		// Bluetooth again starts them afresh.
		time.Sleep(500 * time.Millisecond)
		exec.Command("killall", "mtkbtd", "btservice").Run()
		b.mu.Lock()
		b.agent = false
		b.mu.Unlock()
		return err
	}
	// The first call starts the daemon; give it time to come up.
	if err := b.call(c, "/", "com.kobo.bluetooth.BluedroidManager1.On", 25*time.Second); err != nil {
		return err
	}
	var last error
	for i := 0; i < 10; i++ { // the adapter object appears a moment after On
		last = c.Object(btDest, btAdapter).SetProperty("org.bluez.Adapter1.Powered", dbus.MakeVariant(true))
		if last == nil && b.Powered() {
			btOn.Store(true)
			b.registerAgent(c)
			return nil
		}
		time.Sleep(time.Second)
	}
	if last == nil {
		last = errors.New("the adapter did not power on")
	}
	return last
}

func (b *mtkBT) Devices() ([]BTDev, error) {
	c, err := b.bus()
	if err != nil {
		return nil, err
	}
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := c.Object(btDest, "/").Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs); err != nil {
		return nil, err
	}
	var out []BTDev
	for path, ifs := range objs {
		if !strings.HasPrefix(string(path), string(btAdapter)+"/dev_") {
			continue
		}
		props, ok := ifs["org.bluez.Device1"]
		if !ok {
			continue
		}
		d := BTDev{Path: string(path)}
		str := func(k string) string { s, _ := props[k].Value().(string); return s }
		flag := func(k string) bool { v, _ := props[k].Value().(bool); return v }
		d.Name, d.Addr, d.Icon = str("Name"), str("Address"), str("Icon")
		if d.Name == "" {
			d.Name = str("Alias")
		}
		if d.Name == d.Addr || strings.ReplaceAll(d.Name, "-", ":") == d.Addr {
			d.Name = "" // BlueZ's stand-in alias for a device with no name
		}
		if d.Icon == "" { // mtkbtd gives no icon; the class of device says what it is
			class, _ := props["Class"].Value().(uint32)
			switch (class >> 8) & 0x1f {
			case 4:
				d.Icon = "audio-card"
			case 5:
				d.Icon = "input-mouse"
				if (class>>6)&1 == 1 {
					d.Icon = "input-keyboard"
				}
			case 2:
				d.Icon = "phone"
			case 1:
				d.Icon = "computer"
			}
		}
		d.Paired, d.Connected = flag("Paired"), flag("Connected")
		out = append(out, d)
	}
	return out, nil
}

func (b *mtkBT) Scan(on bool) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	m := "org.bluez.Adapter1.StopDiscovery"
	if on {
		m = "org.bluez.Adapter1.StartDiscovery"
	}
	return b.call(c, btAdapter, m, 10*time.Second)
}

func (b *mtkBT) Pair(path string) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	b.registerAgent(c)
	p := dbus.ObjectPath(path)
	b.call(c, btAdapter, "org.bluez.Adapter1.StopDiscovery", 5*time.Second) // pairing while scanning is flaky
	// Kobo's daemon refuses to pair with a device that isn't trusted yet
	// ("device must be trusted before pairing") — the reverse of BlueZ.
	dev := c.Object(btDest, p)
	if err := dev.SetProperty("org.bluez.Device1.Trusted", dbus.MakeVariant(true)); err != nil {
		log.Printf("bt: set trusted: %v", err)
	}
	if err := b.call(c, p, "org.bluez.Device1.Pair", 45*time.Second); err != nil &&
		!strings.Contains(err.Error(), "AlreadyExists") {
		return err
	}
	// Report what the device offers: says which profiles a connect can use.
	if v, err := dev.GetProperty("org.bluez.Device1.UUIDs"); err == nil {
		log.Printf("bt: paired; services %v", v.Value())
	}
	return b.call(c, p, "org.bluez.Device1.Connect", 30*time.Second)
}

func (b *mtkBT) Connect(path string) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	return b.call(c, dbus.ObjectPath(path), "org.bluez.Device1.Connect", 30*time.Second)
}

func (b *mtkBT) Disconnect(path string) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	return b.call(c, dbus.ObjectPath(path), "org.bluez.Device1.Disconnect", 15*time.Second)
}

func (b *mtkBT) Forget(path string) error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	return b.call(c, btAdapter, "org.bluez.Adapter1.RemoveDevice", 15*time.Second, dbus.ObjectPath(path))
}

// ---- pairing agent: the daemon asks us how to answer a pairing request.

type btAgentObj struct{}

func notice(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("bt agent: %s", msg)
	if f := btNotice; f != nil {
		f(msg)
	}
}

func (btAgentObj) Release() *dbus.Error { return nil }
func (btAgentObj) Cancel() *dbus.Error  { return nil }
func (btAgentObj) RequestPinCode(dev dbus.ObjectPath) (string, *dbus.Error) {
	notice("If the device asks for a PIN, enter 0000.")
	return "0000", nil
}
func (btAgentObj) DisplayPinCode(dev dbus.ObjectPath, pin string) *dbus.Error {
	notice("Type %s on the keyboard, then press Enter.", pin)
	return nil
}
func (btAgentObj) RequestPasskey(dev dbus.ObjectPath) (uint32, *dbus.Error) {
	notice("If the device asks for a passkey, enter 000000.")
	return 0, nil
}
func (btAgentObj) DisplayPasskey(dev dbus.ObjectPath, passkey uint32, entered uint16) *dbus.Error {
	notice("Type %06d on the keyboard, then press Enter.", passkey)
	return nil
}
func (btAgentObj) RequestConfirmation(dev dbus.ObjectPath, passkey uint32) *dbus.Error {
	notice("Pairing code %06d — accepted here; confirm it on the other device if it asks.", passkey)
	return nil
}
func (btAgentObj) RequestAuthorization(dev dbus.ObjectPath) *dbus.Error { return nil }
func (btAgentObj) AuthorizeService(dev dbus.ObjectPath, uuid string) *dbus.Error {
	return nil
}

func (b *mtkBT) registerAgent(c *dbus.Conn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.agent {
		return
	}
	if err := c.Export(btAgentObj{}, btAgent, "org.bluez.Agent1"); err != nil {
		log.Printf("bt: export agent: %v", err)
		return
	}
	mgr := c.Object(btDest, "/org/bluez")
	if err := mgr.Call("org.bluez.AgentManager1.RegisterAgent", 0, btAgent, "KeyboardDisplay").Err; err != nil {
		log.Printf("bt: register agent: %v", err)
		return
	}
	if err := mgr.Call("org.bluez.AgentManager1.RequestDefaultAgent", 0, btAgent).Err; err != nil {
		log.Printf("bt: default agent: %v", err)
	}
	b.agent = true
	log.Printf("bt: pairing agent registered")
}

// ---- audio: mtkbtd exposes BlueALSA's PCM interface for a connected A2DP
// device. Opening a PCM gives a pipe to write raw samples into; the daemon
// does the encoding.

func (b *mtkBT) PlayTest() error {
	c, err := b.bus()
	if err != nil {
		return err
	}
	var pcms map[dbus.ObjectPath]map[string]dbus.Variant
	if err := c.Object(btDest, "/org/bluealsa").Call("org.bluealsa.Manager1.GetPCMs", 0).Store(&pcms); err != nil {
		return err
	}
	if len(pcms) == 0 {
		return errors.New("no audio stream: connect headphones or a speaker first")
	}
	var path dbus.ObjectPath
	var props map[string]dbus.Variant
	for p, pr := range pcms {
		path, props = p, pr
		break
	}
	rate, _ := props["Sampling"].Value().(uint32)
	chans, _ := props["Channels"].Value().(byte)
	format, _ := props["Format"].Value().(uint16)
	if rate == 0 {
		rate = 44100
	}
	if chans == 0 {
		chans = 2
	}
	log.Printf("bt audio: pcm %s rate=%d channels=%d format=%#x codec=%v", path, rate, chans, format, props["Codec"].Value())
	var pcmFD, ctlFD dbus.UnixFD
	if err := c.Object(btDest, path).Call("org.bluealsa.PCM1.Open", 0).Store(&pcmFD, &ctlFD); err != nil {
		return fmt.Errorf("open stream: %w", err)
	}
	pcm := os.NewFile(uintptr(pcmFD), "bt-pcm")
	ctl := os.NewFile(uintptr(ctlFD), "bt-pcm-ctl")
	defer pcm.Close()
	defer ctl.Close()

	// three rising notes, 16-bit little-endian, a short fade on each
	notes := []float64{523.25, 659.25, 783.99}
	per := int(rate) * 35 / 100
	buf := make([]byte, 0, per*len(notes)*int(chans)*2)
	for _, hz := range notes {
		for i := 0; i < per; i++ {
			env := 1.0
			if fade := per / 8; i < fade {
				env = float64(i) / float64(fade)
			} else if i > per-fade {
				env = float64(per-i) / float64(fade)
			}
			v := int16(9000 * env * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
			for ch := 0; ch < int(chans); ch++ {
				buf = append(buf, byte(v), byte(v>>8))
			}
		}
	}
	buf = append(buf, make([]byte, int(rate)/4*int(chans)*2)...) // a tail of silence so the end is not clipped
	for off := 0; off < len(buf); {
		n, err := pcm.Write(buf[off:min(off+4096, len(buf))])
		if err != nil {
			return fmt.Errorf("write audio: %w", err)
		}
		off += n
	}
	ctl.Write([]byte("Drain")) // wait for what was written to be played
	ctl.SetReadDeadline(time.Now().Add(5 * time.Second))
	ctl.Read(make([]byte, 32))
	return nil
}

// ---- keyboards

func keyboardConnected() bool { return kit.Keyboards.Load() > 0 }

// startKeyboards forwards key presses from external keyboards to the app.
func startKeyboards(a *App) {
	ch := make(chan kit.KeyStroke, 64)
	go kit.WatchKeyboards(func() bool { return btOn.Load() }, ch)
	go func() {
		for ks := range ch {
			ks := ks
			a.Async <- func() { a.TypeKey(ks.Text, ks.Key) }
		}
	}()
}
