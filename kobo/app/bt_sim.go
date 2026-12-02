//go:build sim

package main

// A pretend adapter so the panel can be drawn off-device.
type simBT struct {
	on   bool
	devs []BTDev
}

func init() {
	BT = &simBT{on: true, devs: []BTDev{
		{Path: "/k", Name: "Keychron K3", Addr: "DC:2C:26:00:00:01", Icon: "input-keyboard", Paired: true, Connected: true},
		{Path: "/h", Name: "WH-1000XM4", Addr: "F8:4E:17:00:00:02", Icon: "audio-headset", Paired: true},
		{Path: "/s", Name: "Kitchen speaker", Addr: "00:1B:66:00:00:03", Icon: "audio-card"},
		{Path: "/x", Name: "", Addr: "5A:11:22:00:00:04"},
	}}
}

func (b *simBT) Powered() bool             { return b.on }
func (b *simBT) SetPower(on bool) error    { b.on = on; return nil }
func (b *simBT) Devices() ([]BTDev, error) { return b.devs, nil }
func (b *simBT) Scan(on bool) error        { return nil }
func (b *simBT) Pair(string) error         { return nil }
func (b *simBT) Connect(string) error      { return nil }
func (b *simBT) Disconnect(string) error   { return nil }
func (b *simBT) Forget(string) error       { return nil }
func (b *simBT) PlayTest() error           { return nil }

func keyboardConnected() bool { return false }
