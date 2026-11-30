//go:build sim

package main

// A pretend supplicant so the panel can be drawn off-device.
type simWifi struct{}

func init() { Wifi = simWifi{} }

func (simWifi) Ready() bool { return true }
func (simWifi) Networks(bool) ([]WifiNet, error) {
	return []WifiNet{
		{SSID: "HRM", Signal: -52, Secure: true, Saved: true, ID: 2, Current: true},
		{SSID: "Reuben’s iPhone", Signal: -61, Secure: true, Saved: true, ID: 1},
		{SSID: "Cafe Guest", Signal: -70, ID: -1},
		{SSID: "Neighbours 5G", Signal: -83, Secure: true, ID: -1},
		{SSID: "eduroam", Signal: -74, Secure: true, Unsupp: "needs a username login, not supported here", ID: -1},
		{SSID: "TP-LINK_B244CA", Secure: true, Saved: true, ID: 0},
	}, nil
}
func (simWifi) Join(n WifiNet, pass string) (string, error) { return "192.168.1.20", nil }
func (simWifi) Forget(WifiNet) error                        { return nil }
