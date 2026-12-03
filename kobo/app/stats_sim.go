//go:build sim

package main

import "time"

// simHabit: a habit snapshot to draw, built around now.
func simHabit(now time.Time) *habitSnap {
	mins := []int{0, 22, 35, 0, 12, 41, 28, 18, 0, 0, 26, 30, 9, 24, 52, 33, 21, 7, 25, 38, 44, 0, 19, 23, 31, 27, 62, 4, 15, 20, 36, 3, 29, 40, 14}
	today := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	first := monday.AddDate(0, 0, -28)
	h := &habitSnap{AsOf: now.UTC().Format(time.RFC3339), GoalMinutes: 20, StreakMinutes: 5, Average: 22}
	mk := func(t time.Time, m int) statDay {
		d := statDay{Date: t.Format("2006-01-02"), Day: t.Format("Mon"), Minutes: m, Seconds: m * 60,
			Words: m * 238, Sessions: (m + 14) / 15}
		d.Today = d.Date == today.Format("2006-01-02")
		d.Future = t.After(today)
		if d.Future {
			d.Minutes, d.Seconds, d.Words, d.Sessions = 0, 0, 0, 0
		}
		d.GoalMet = d.Seconds >= 20*60
		return d
	}
	for k := 0; k < 35; k++ {
		t := first.AddDate(0, 0, k)
		d := mk(t, mins[k])
		h.Calendar = append(h.Calendar, d)
		if k >= 28 {
			h.Week = append(h.Week, d)
		}
		if d.Today {
			h.Today = d
		}
		if d.Date == today.AddDate(0, 0, -1).Format("2006-01-02") {
			h.Yesterday = d
		}
	}
	// today: a short sitting so far, so the ring is partly round
	h.Today.Minutes, h.Today.Seconds, h.Today.Words, h.Today.Sessions = 12, 12*60, 2900, 1
	for i := range h.Week {
		if h.Week[i].Today {
			h.Week[i] = h.Today
			h.Week[i].Today = true
		}
	}
	h.Yesterday.Words, h.Yesterday.Sessions = 9640, 3
	for i := range h.Week {
		if h.Week[i].Date == h.Yesterday.Date {
			h.Week[i] = h.Yesterday
		}
	}
	h.Streak.BeforeToday, h.Streak.Best = 6, 11
	h.LastWeek.Minutes = 97
	h.Bests.Day = &statBest{Date: "2026-11-14", Minutes: 74, Words: 17320}
	h.Bests.WordsDay = &statBest{Date: today.AddDate(0, 0, -1).Format("2006-01-02"), Words: 9640, Minutes: 36, New: true}
	h.Bests.Session = &statBest{Date: "2026-11-21", Minutes: 58, Title: "Goliath: The 5,000-Year War Between Power and Democracy"}
	h.Bests.Week = &statBest{Start: "2026-11-16", Minutes: 236}
	h.Bests.Streak = &statBest{Days: 11, End: "2026-11-12"}
	h.Lifetime.Words, h.Lifetime.Minutes, h.Lifetime.Sessions, h.Lifetime.Days = 241_350, 1012, 96, 61
	h.Lifetime.Since = "2026-09-04"
	return h
}

