//go:build sim

package main

import (
	"sync/atomic"
	"time"
)

func BatteryStatus() (int, bool)     { return 82, true }
func FrontlightPercent() (int, bool) { return 40, true }
func SetFrontlight(pct int)          {}

func WifiUp() bool      { return true }
func WifiPowered() bool { return true }
func NetReady() bool    { return true }

func waitNetReady(d time.Duration) bool { return true }
func WarmthPercent() (int, bool)        { return 30, true }
func SetWarmth(pct int)                 {}
func SetWifi(on bool)                   {}
func wifiRecover(why string)            {}
func SystemReboot()                     {}
func SystemPowerOff()                   {}
func ReadSysInfo() SysInfo {
	return SysInfo{WifiOn: true, SSID: "HRM", IP: "192.168.86.37", RSSI: -61, BattPct: 82,
		CurrentMA: -84, ChargeMAh: 1550, TempC: 31, FreeGB: 26.4, Build: "sim", PenSeen: time.Now().Add(-40 * time.Second), PenRaw: "k236 14/14 a41=0 a42=3"}
}

var deepSleepBroke atomic.Bool

func setDeepSleepAfter(d time.Duration) {}
