package main

import (
	"testing"
	"time"
)

// The device wakes for the sooner of the night sync and the morning sync.
func TestNextWakeNightAndMorning(t *testing.T) {
	saved := Dev
	defer func() { Dev = saved }()
	at := func(h, m int) time.Time { return time.Date(2026, 12, 3, h, m, 0, 0, time.Local) }
	Dev.WakeAt, Dev.NightAt = "06:10", "01:00"
	for _, c := range []struct{ now, want time.Time }{
		{at(22, 20), at(1, 0).AddDate(0, 0, 1)}, // an evening: the night sync comes first
		{at(1, 0), at(6, 10)},                   // just after it: the morning one
		{at(6, 30), at(1, 0).AddDate(0, 0, 1)},
	} {
		if got := nextWake(c.now); !got.Equal(c.want) {
			t.Errorf("nextWake(%v) = %v, want %v", c.now, got, c.want)
		}
	}
	Dev.NightAt = ""
	if got := nextWake(at(22, 20)); !got.Equal(at(6, 10).AddDate(0, 0, 1)) {
		t.Errorf("night off: got %v", got)
	}
	Dev.WakeAt = ""
	if !nextWake(at(22, 20)).IsZero() {
		t.Errorf("both off should never wake")
	}
}
