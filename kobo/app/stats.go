package main

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/image/font/gofont/gobold"
)

// Reading stats as a habit (FEATURES.md STAT-01 … STAT-04): a band on the
// Today page — today's ring against the daily goal, the streak, yesterday,
// this week in seven bars — and a Stats screen behind it with the week, five
// weeks of days, personal bests and a lifetime total with its next milestone.
//
// The server works the numbers out from every client's sessions and sends
// them with each sync (`stats` on GET /api/kobo/sync, pkm/reading.py habit).
// A sitting that ends here is added at once from a small local log, so the
// ring and the streak move the moment you stop reading, not at the next sync;
// the log is dropped once a sync's numbers include it.

// ------------------------------------------------------------------ data

type statDay struct {
	Date     string `json:"date"`
	Day      string `json:"day"`
	Minutes  int    `json:"minutes"`
	Seconds  int    `json:"seconds"`
	Words    int    `json:"words"`
	Sessions int    `json:"sessions"`
	Today    bool   `json:"today"`
	Future   bool   `json:"future"`
	GoalMet  bool   `json:"goal_met"`
}

type statBest struct {
	Date    string `json:"date"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Minutes int    `json:"minutes"`
	Words   int    `json:"words"`
	Days    int    `json:"days"`
	Title   string `json:"title"`
	New     bool   `json:"new"`
}

type habitSnap struct {
	AsOf          string  `json:"as_of"`
	GoalMinutes   int     `json:"goal_minutes"`
	StreakMinutes int     `json:"streak_minutes"`
	Today         statDay `json:"today"`
	Yesterday     statDay `json:"yesterday"`
	Streak        struct {
		BeforeToday int `json:"before_today"`
		Best        int `json:"best"`
	} `json:"streak"`
	Week      []statDay `json:"week"`
	WeekTotal statDay   `json:"week_total"`
	LastWeek  statDay   `json:"last_week_same_days"`
	Average   int       `json:"daily_average_4w"`
	Calendar  []statDay `json:"calendar"`
	Bests     struct {
		Day      *statBest `json:"day"`
		WordsDay *statBest `json:"words_day"`
		Session  *statBest `json:"session"`
		Week     *statBest `json:"week"`
		Streak   *statBest `json:"streak"`
	} `json:"bests"`
	Lifetime struct {
		Words    int     `json:"words"`
		Minutes  int     `json:"minutes"`
		Sessions int     `json:"sessions"`
		Days     int     `json:"days"`
		Since    string  `json:"since"`
		Novels   float64 `json:"novels"`
	} `json:"lifetime"`
}

// localSitting is a session ended on this device, kept until a sync's
// numbers include it.
type localSitting struct {
	Ended   string `json:"ended"` // RFC 3339 UTC
	Day     string `json:"day"`
	Seconds int    `json:"seconds"`
	Words   int    `json:"words"`
}

var (
	habitDir   string
	habit      *habitSnap
	habitLocal []localSitting
)

const (
	defaultGoal   = 20
	defaultStreak = 5
)

var milestones = []int{10_000, 25_000, 50_000, 100_000, 250_000, 500_000, 750_000, 1_000_000,
	1_500_000, 2_000_000, 3_000_000, 5_000_000, 7_500_000, 10_000_000}

// loadHabit reads what the last sync left, and the sittings since.
func loadHabit(dataDir string) {
	habitDir = libDir(dataDir)
	habit, habitLocal = nil, nil
	if data, err := os.ReadFile(filepath.Join(habitDir, "stats.json")); err == nil {
		var h habitSnap
		if json.Unmarshal(data, &h) == nil && h.AsOf != "" {
			habit = &h
		}
	}
	if data, err := os.ReadFile(filepath.Join(habitDir, "stats-local.json")); err == nil {
		json.Unmarshal(data, &habitLocal)
	}
	pruneLocal()
}

// pruneLocal drops the sittings the server's numbers already hold.
func pruneLocal() {
	if habit == nil {
		return
	}
	asOf, err := time.Parse(time.RFC3339, habit.AsOf)
	if err != nil {
		return
	}
	var keep []localSitting
	for _, s := range habitLocal {
		if t, err := time.Parse(time.RFC3339, s.Ended); err == nil && t.After(asOf) {
			keep = append(keep, s)
		}
	}
	habitLocal = keep
}

func saveHabitLocal() {
	if habitDir == "" {
		return
	}
	os.MkdirAll(habitDir, 0755)
	if data, err := json.Marshal(habitLocal); err == nil {
		writeFileAtomic(filepath.Join(habitDir, "stats-local.json"), data)
	}
}

// habitSitting adds a sitting that just ended here (Pager.endSession).
func habitSitting(day string, secs, words int) {
	habitLocal = append(habitLocal, localSitting{Ended: time.Now().UTC().Format(time.RFC3339),
		Day: day, Seconds: secs, Words: words})
	saveHabitLocal()
}

// setGoal changes the daily goal here at once and tells the server (a `goal`
// event; the newest from any client wins).
func setGoal(a *App, minutes int) {
	minutes = clamp(minutes, 5, 240)
	if habit == nil {
		habit = &habitSnap{AsOf: time.Now().UTC().Format(time.RFC3339), StreakMinutes: defaultStreak}
	}
	habit.GoalMinutes = minutes
	if data, err := json.Marshal(habit); err == nil && habitDir != "" {
		writeFileAtomic(filepath.Join(habitDir, "stats.json"), data)
	}
	a.Store.Event("goal", "", map[string]any{"minutes": minutes})
}

// habitView is the snapshot brought up to now: today's sittings here added,
// and the days moved on if the device has not synced since midnight.
type habitView struct {
	Goal, StreakMin  int
	Today, Yesterday statDay
	Streak, Best     int
	TodayCounts      bool
	Week             [7]statDay
	WeekMin          int
	WeekWords        int
	WeekSessions     int
	WeekGoalDays     int
	LastWeekMin      int // last week up to the same weekday (0 when not known)
	Average          int
	Cal              [35]statDay // five weeks, Monday first, ending this Sunday
	Snap             *habitSnap
	Words            int // lifetime
	NextMilestone    int
	PrevMilestone    int
	NewBest          string // a best set today, worked out here
	Empty            bool
}

func currentHabit(now time.Time) habitView {
	v := habitView{Goal: defaultGoal, StreakMin: defaultStreak, Snap: habit}
	byDay := map[string]statDay{}
	put := func(d statDay) { // a full day (week, today, yesterday) over the calendar's minutes
		if d.Date != "" {
			byDay[d.Date] = d
		}
	}
	h := habit
	if h != nil {
		if h.GoalMinutes > 0 {
			v.Goal = h.GoalMinutes
		}
		if h.StreakMinutes > 0 {
			v.StreakMin = h.StreakMinutes
		}
		for _, d := range h.Calendar {
			d.Seconds = d.Minutes * 60
			put(d)
		}
		for _, d := range h.Week {
			put(d)
		}
		put(h.Yesterday)
		put(h.Today)
		v.Average = h.Average
		v.Words = h.Lifetime.Words
	}
	for _, s := range habitLocal {
		d := byDay[s.Day]
		d.Date = s.Day
		d.Seconds += s.Seconds
		d.Minutes = (d.Seconds + 30) / 60
		d.Words += s.Words
		d.Sessions++
		byDay[s.Day] = d
		v.Words += s.Words
	}
	day := func(t time.Time) statDay {
		iso := t.Format("2006-01-02")
		d := byDay[iso]
		d.Date, d.Day = iso, t.Format("Mon")
		d.GoalMet = d.Seconds >= v.Goal*60
		return d
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	v.Today = day(today)
	v.Today.Today = true
	v.Yesterday = day(today.AddDate(0, 0, -1))
	counts := func(d statDay) bool { return d.Seconds >= v.StreakMin*60 }
	v.TodayCounts = counts(v.Today)

	// the streak up to yesterday: the server's run, carried over a missed sync
	run := 0
	if h != nil {
		snapToday := h.Today.Date
		switch {
		case snapToday == v.Today.Date:
			run = h.Streak.BeforeToday
		case snapToday == v.Yesterday.Date && counts(byDay[snapToday]):
			run = h.Streak.BeforeToday + 1
		default: // older than that: count back over the days the snapshot knows
			for t := today.AddDate(0, 0, -1); counts(day(t)); t = t.AddDate(0, 0, -1) {
				run++
			}
		}
		v.Best = h.Streak.Best
	}
	v.Streak = run
	if v.TodayCounts {
		v.Streak++
	}
	v.Best = max(v.Best, v.Streak)

	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	for k := 0; k < 7; k++ {
		t := monday.AddDate(0, 0, k)
		d := day(t)
		d.Today = d.Date == v.Today.Date
		d.Future = t.After(today)
		v.Week[k] = d
		v.WeekMin += d.Minutes
		v.WeekWords += d.Words
		v.WeekSessions += d.Sessions
		if d.GoalMet {
			v.WeekGoalDays++
		}
	}
	if h != nil && h.Today.Date == v.Today.Date {
		v.LastWeekMin = h.LastWeek.Minutes
	}
	first := monday.AddDate(0, 0, -28)
	for k := 0; k < 35; k++ {
		t := first.AddDate(0, 0, k)
		d := day(t)
		d.Today = d.Date == v.Today.Date
		d.Future = t.After(today)
		v.Cal[k] = d
	}
	for _, m := range milestones {
		if m > v.Words {
			v.NextMilestone = m
			break
		}
		v.PrevMilestone = m
	}
	if h != nil {
		if b := h.Bests.Day; b != nil && b.Date != v.Today.Date && v.Today.Minutes > b.Minutes && b.Minutes > 0 {
			v.NewBest = "your longest day of reading"
		}
		if b := h.Bests.Streak; b != nil && v.Streak > b.Days && b.Days > 1 {
			v.NewBest = "your longest streak"
		}
	}
	v.Empty = h == nil && len(habitLocal) == 0
	return v
}

// nudge is the one line under the band: news first, then what keeps the
// streak, then what is left of the goal.
func (v habitView) nudge() string {
	need := func(min int) string { return plural(max(min, 1), "minute") }
	switch {
	case v.Snap == nil:
		return "Your numbers arrive with the next sync."
	case v.Empty:
		return fmt.Sprintf("Read for %s to start a streak.", need(v.StreakMin))
	case v.NewBest != "":
		return "New personal best: " + v.NewBest + "."
	case v.Snap != nil && v.Snap.Bests.Day != nil && v.Snap.Bests.Day.New && v.Snap.Bests.Day.Date == v.Yesterday.Date:
		return "Yesterday was your longest day of reading yet."
	case v.Today.GoalMet:
		if v.WeekGoalDays > 1 {
			return fmt.Sprintf("Goal done. %d days at goal this week.", v.WeekGoalDays)
		}
		return "Goal done for today."
	case !v.TodayCounts && v.Streak > 0:
		left := v.StreakMin - v.Today.Minutes
		return fmt.Sprintf("Read %s today to keep your %d-day streak.", need(left), v.Streak)
	case v.NextMilestone > 0 && v.NextMilestone-v.Words <= max(v.Yesterday.Words, 2000):
		return fmt.Sprintf("%s words to %s read.", commas(v.NextMilestone-v.Words), shortNum(v.NextMilestone))
	case v.TodayCounts:
		return fmt.Sprintf("%s to today's goal.", need(v.Goal-v.Today.Minutes))
	}
	return fmt.Sprintf("%s today starts a new streak.", need(v.StreakMin))
}

// ------------------------------------------------------------------ drawing

var statBig, statMid Face

func statFaces() {
	if statBig.F == nil {
		statBig = mustFace(gobold.TTF, 112)
		statMid = mustFace(gobold.TTF, 64)
	}
}

// commas: 21300 -> "21,300".
func commas(n int) string {
	s := strconv.Itoa(abs(n))
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if n < 0 {
		return "-" + s
	}
	return s
}

// shortNum: 250000 -> "250,000"; 1500000 -> "1.5 million".
func shortNum(n int) string {
	if n >= 1_000_000 {
		f := strconv.FormatFloat(float64(n)/1e6, 'f', -1, 64)
		return f + " million"
	}
	return commas(n)
}

// hm: 161 -> "2 h 41 min".
func hm(min int) string {
	if min < 60 {
		return fmt.Sprintf("%d min", min)
	}
	if min%60 == 0 {
		return fmt.Sprintf("%d h", min/60)
	}
	return fmt.Sprintf("%d h %d min", min/60, min%60)
}

// ring draws a progress ring: a pale track and a black arc from twelve
// o'clock clockwise for frac of the way round, with round ends.
func ring(c *image.RGBA, cx, cy, r, w int, frac float64) {
	frac = math.Max(0, math.Min(1, frac))
	ro, ri := float64(r), float64(r-w)
	b := c.Bounds()
	for y := cy - r - 1; y <= cy+r+1; y++ {
		for x := cx - r - 1; x <= cx+r+1; x++ {
			if !image.Pt(x, y).In(b) {
				continue
			}
			dx, dy := float64(x)+0.5-float64(cx), float64(y)+0.5-float64(cy)
			d := math.Hypot(dx, dy)
			if d > ro || d < ri {
				continue
			}
			ang := math.Atan2(dx, -dy) // 0 at twelve, clockwise
			if ang < 0 {
				ang += 2 * math.Pi
			}
			g := uint8(215)
			if ang <= frac*2*math.Pi {
				g = 0
			}
			i := c.PixOffset(x, y)
			c.Pix[i], c.Pix[i+1], c.Pix[i+2], c.Pix[i+3] = g, g, g, 255
		}
	}
	if frac > 0 && frac < 1 { // round caps at both ends of the arc
		mid := (ro + ri) / 2
		wxDisc(c, float64(cx), float64(cy)-mid, float64(w)/2, 0)
		a := frac * 2 * math.Pi
		wxDisc(c, float64(cx)+mid*math.Sin(a), float64(cy)-mid*math.Cos(a), float64(w)/2, 0)
	}
}

// dashH draws a dashed horizontal line.
func dashH(c *image.RGBA, x0, x1, y, w int, g uint8) {
	for x := x0; x < x1; x += 18 {
		FillRect(c, image.Rect(x, y, min(x+10, x1), y+w), g)
	}
}

// hatch fills r with diagonal lines (a day read, but short of the goal).
func hatch(c *image.RGBA, r image.Rectangle, g uint8) {
	r = r.Intersect(c.Bounds()) // writes pixels directly: never past the canvas
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if (x+y)%10 < 3 {
				i := c.PixOffset(x, y)
				c.Pix[i], c.Pix[i+1], c.Pix[i+2] = g, g, g
			}
		}
	}
}

// weekBars draws the seven days of this week as bars in r, the goal as a
// dashed line across them. A day at goal is solid, a day read short of it
// hatched, today outlined heavier, days to come a dotted stub. With labels,
// each bar carries its minutes above and its day below.
func weekBars(c *image.RGBA, v habitView, r image.Rectangle, labels bool) {
	top := 0
	for _, d := range v.Week {
		top = max(top, d.Minutes)
	}
	top = max(max(top, v.Goal*5/4), 10)
	lab := 0
	if labels {
		lab = Small.Line + 6
	}
	base := r.Max.Y - lab
	h := base - r.Min.Y - lab
	slot := r.Dx() / 7
	bw := slot * 3 / 5
	if !labels {
		bw = slot * 2 / 3
	}
	for k, d := range v.Week {
		x := r.Min.X + slot*k + (slot-bw)/2
		bh := 0
		if d.Minutes > 0 {
			bh = max(d.Minutes*h/top, 6)
		}
		bar := image.Rect(x, base-bh, x+bw, base)
		switch {
		case d.Future:
			for xx := x; xx < x+bw; xx += 8 {
				FillRect(c, image.Rect(xx, base-3, xx+4, base), 150)
			}
		case d.Minutes == 0:
			FillRect(c, image.Rect(x, base-3, x+bw, base), 120)
		case d.GoalMet:
			FillRect(c, bar, 0)
		default:
			hatch(c, bar, 0)
			StrokeRect(c, bar, 2, 0)
		}
		if d.Today {
			StrokeRect(c, image.Rect(x-5, min(bar.Min.Y, base-14)-5, x+bw+5, base+3), 3, 0)
		}
		if labels {
			if d.Minutes > 0 {
				s := strconv.Itoa(d.Minutes)
				sx, sy := x+bw/2-Measure(Small, s)/2, bar.Min.Y-Small.Line-4
				FillRect(c, image.Rect(sx-6, sy, sx+Measure(Small, s)+6, sy+Small.Line), 255) // over the goal line
				DrawStringTop(c, Small, s, sx, sy, 40)
			}
			s := d.Day
			g := uint8(90)
			if d.Today {
				g = 0
				s = "Today"
			}
			f := Small
			DrawStringTop(c, f, s, x+bw/2-Measure(f, s)/2, base+8, g)
		}
	}
	gy := base - v.Goal*h/top
	dashH(c, r.Min.X, r.Max.X, gy, 2, 60)
	if labels {
		s := fmt.Sprintf("goal %d", v.Goal)
		FillRect(c, image.Rect(r.Max.X-Measure(Small, s)-10, gy-Small.Line-4, r.Max.X, gy-2), 255)
		DrawStringTop(c, Small, s, r.Max.X-Measure(Small, s), gy-Small.Line-2, 60)
	}
	HLine(c, r.Min.X, r.Max.X, base, 2, 0)
}

const bandH = 214

// drawHabitBand draws the Today page's band from y: the ring, the streak,
// yesterday, the week, and a line of news or nudge. Returns its rectangle.
func drawHabitBand(c *image.RGBA, x0, x1, y int, now time.Time) image.Rectangle {
	statFaces()
	v := currentHabit(now)
	r := 78
	cx, cy := x0+r, y+r+2
	ring(c, cx, cy, r, 16, float64(v.Today.Minutes)/float64(max(v.Goal, 1)))
	n := strconv.Itoa(v.Today.Minutes)
	DrawStringTop(c, statMid, n, cx-Measure(statMid, n)/2, cy-statMid.Asc/2-16, 0)
	sub := fmt.Sprintf("of %d", v.Goal)
	DrawStringTop(c, Small, sub, cx-Measure(Small, sub)/2, cy+16, 60)

	// the streak
	sx := x0 + 2*r + 44
	DrawTracked(c, Small, "STREAK", sx, y+2, 60, 3)
	s := strconv.Itoa(v.Streak)
	w := DrawString(c, statMid, s, sx, y+Small.Line+8+statMid.Asc, 0)
	unit := "days"
	if v.Streak == 1 {
		unit = "day"
	}
	DrawStringTop(c, Body, unit, sx+w+10, y+Small.Line+8+statMid.Asc-Body.Asc, 0)
	DrawStringTop(c, Small, fmt.Sprintf("best %d", v.Best), sx, y+Small.Line+statMid.Line+10, 90)

	// yesterday
	yx := sx + 250
	DrawTracked(c, Small, "YESTERDAY", yx, y+2, 60, 3)
	yy := y + Small.Line + 14
	if v.Yesterday.Sessions == 0 {
		DrawStringTop(c, Body, "No reading", yx, yy, 90)
	} else {
		DrawStringTop(c, Bold, commas(v.Yesterday.Words)+" words", yx, yy, 0)
		DrawStringTop(c, Small, fmt.Sprintf("%s  ·  %s", hm(v.Yesterday.Minutes), plural(v.Yesterday.Sessions, "sitting")),
			yx, yy+Bold.Line+4, 60)
	}

	// the week, small
	wk := image.Rect(x1-300, y+4, x1, y+2*r-8)
	DrawTracked(c, Small, "THIS WEEK", wk.Min.X, y+2, 60, 3)
	wk.Min.Y = y + Small.Line + 14
	weekBars(c, v, wk, false)
	DrawStringTop(c, Small, hm(v.WeekMin), wk.Max.X-Measure(Small, hm(v.WeekMin)), y+2, 0)

	msg := v.nudge()
	DrawStringTop(c, BodyIt, fitText(BodyIt, msg, x1-x0-60)+"", x0, y+2*r+24, 0)
	DrawStringTop(c, Small, "›", x1-Measure(Small, "›"), y+2*r+30, 60)
	return image.Rect(x0, y, x1, y+bandH)
}

// statsPages: the Stats screen is two pages, today and this week, then the
// longer view (five weeks, personal bests, all time).
const statsPages = 2

// RenderStats draws page pg of the Stats screen into r; returns its tap targets.
func RenderStats(a *App, p *Pager, pg int, r image.Rectangle) []coverHit {
	statFaces()
	c := a.D.Canvas()
	v := currentHabit(time.Now())
	x0, x1 := r.Min.X+qM, r.Max.X-qM
	title := "Your reading"
	if pg == 1 {
		title = "Your reading: the long view"
	}
	y := queueHeader(c, r, title, time.Now().Format("Mon 2 Jan"), true)
	HLine(c, x0, x1, y, 2, 0)
	y += 34
	section := func(title, right string) {
		HLine(c, x0, x1, y, 1, 190)
		y += 22
		DrawTracked(c, Small, title, x0, y, 60, 3)
		if right != "" {
			DrawStringTop(c, Small, right, x1-Measure(Small, right), y, 60)
		}
		y += Small.Line + 14
	}
	if pg == 1 {
		statsLongView(c, v, x0, x1, y, r.Dy() < r.Dx(), section, &y)
		return nil
	}
	var hits []coverHit

	// ---- today: the ring, the streak, the goal
	rr := 150
	cx, cy := x0+rr, y+rr
	ring(c, cx, cy, rr, 30, float64(v.Today.Minutes)/float64(max(v.Goal, 1)))
	n := strconv.Itoa(v.Today.Minutes)
	DrawStringTop(c, statBig, n, cx-Measure(statBig, n)/2, cy-statBig.Asc/2-30, 0)
	sub := fmt.Sprintf("of %d min today", v.Goal)
	DrawStringTop(c, Small, sub, cx-Measure(Small, sub)/2, cy+38, 60)
	if v.Today.GoalMet {
		s := "goal done"
		DrawStringTop(c, Bold, s, cx-Measure(Bold, s)/2, cy+38+Small.Line+4, 0)
	}

	rx := x0 + 2*rr + 70
	DrawTracked(c, Small, "STREAK", rx, y, 60, 3)
	sy := y + Small.Line + 6
	s := strconv.Itoa(v.Streak)
	w := DrawString(c, statBig, s, rx, sy+statBig.Asc, 0)
	unit := "days in a row"
	if v.Streak == 1 {
		unit = "day"
	}
	DrawStringTop(c, Bold, unit, rx+w+16, sy+statBig.Asc-Bold.Asc, 0)
	sy += statBig.Line
	DrawStringTop(c, Small, fmt.Sprintf("Best %d.  A day counts at %d min.", v.Best, v.StreakMin), rx, sy, 60)
	sy += Small.Line + 14
	sy = WrapDrawMax(c, BodyIt, v.nudge(), rx, sy, x1-rx, 0, 2) + 16

	// the goal: − 20 min +
	DrawStringTop(c, Small, "Daily goal", rx, sy+22, 60)
	bx := rx + Measure(Small, "Daily goal") + 24
	minus := image.Rect(bx, sy, bx+72, sy+72)
	label := fmt.Sprintf("%d min", v.Goal)
	lw := max(Measure(Bold, label), Measure(Bold, "240 min"))
	plus := image.Rect(minus.Max.X+lw+40, sy, minus.Max.X+lw+40+72, sy+72)
	for _, b := range []image.Rectangle{minus, plus} {
		StrokeRect(c, b, 2, 0)
		m := b.Min.Y + 36
		Line(c, b.Min.X+22, m, b.Max.X-22, m, 4, 0)
	}
	Line(c, plus.Min.X+36, plus.Min.Y+22, plus.Min.X+36, plus.Max.Y-22, 4, 0)
	DrawStringTop(c, Bold, label, minus.Max.X+20+(lw-Measure(Bold, label))/2, sy+(72-Bold.Line)/2+2, 0)
	step := func(d int) func() {
		return func() {
			g := v.Goal + d
			if g > 60 && d > 0 || g >= 60 && d < 0 {
				g = v.Goal + 3*d // past an hour, quarter hours
			}
			setGoal(a, g)
			a.Render(RefreshAuto)
		}
	}
	hits = append(hits, coverHit{R: minus.Inset(-10), Act: step(-5)}, coverHit{R: plus.Inset(-10), Act: step(5)})
	y = max(cy+rr, sy+72) + 44

	// ---- yesterday
	cmp := ""
	if v.Average > 0 && v.Yesterday.Minutes > 0 {
		switch d := v.Yesterday.Minutes - v.Average; {
		case d > 0:
			cmp = fmt.Sprintf("%d min over your usual %d a day", d, v.Average)
		case d < 0:
			cmp = fmt.Sprintf("your usual is %d min a day", v.Average)
		default:
			cmp = "right on your usual"
		}
	}
	section("YESTERDAY", cmp)
	colW := (x1 - x0) / 3
	for i, f := range []struct{ n, label string }{
		{commas(v.Yesterday.Words), "words"},
		{strconv.Itoa(v.Yesterday.Minutes), "minutes"},
		{strconv.Itoa(v.Yesterday.Sessions), map[bool]string{true: "sitting", false: "sittings"}[v.Yesterday.Sessions == 1]},
	} {
		x := x0 + colW*i
		g := uint8(0)
		if v.Yesterday.Sessions == 0 {
			g = 150
		}
		w := DrawString(c, statMid, f.n, x, y+statMid.Asc, g)
		DrawStringTop(c, Body, f.label, x+w+12, y+statMid.Asc-Body.Asc, 60)
	}
	y += statMid.Line + 30

	// ---- this week
	right := ""
	if v.LastWeekMin > 0 {
		pct := (v.WeekMin - v.LastWeekMin) * 100 / v.LastWeekMin
		if pct >= 0 {
			right = fmt.Sprintf("up %d%% on last week so far", pct)
		} else {
			right = fmt.Sprintf("%d%% behind last week so far", -pct)
		}
	}
	section("THIS WEEK", right)
	// the chart takes what the page has left over the totals, the legend
	// and the link to the long view: 400 upright, less on its side
	below := 16 + Bold.Line + 18 + 34 + Small.Line + 40
	chart := image.Rect(x0, y, x1, y+max(160, min(400, r.Max.Y-16-below-y)))
	weekBars(c, v, chart, true)
	y = chart.Max.Y + 16
	DrawStringTop(c, Bold, hm(v.WeekMin), x0, y, 0)
	rest := fmt.Sprintf("  ·  %s words  ·  %s  ·  %d of 7 days at goal", commas(v.WeekWords),
		plural(v.WeekSessions, "sitting"), v.WeekGoalDays)
	DrawStringTop(c, Small, fitText(Small, rest, x1-x0-Measure(Bold, hm(v.WeekMin))), x0+Measure(Bold, hm(v.WeekMin)), y+Bold.Asc-Small.Asc, 60)
	// a legend for the bars
	y += Bold.Line + 18
	lx := x0
	for _, l := range []struct {
		kind int
		text string
	}{{0, "at goal"}, {1, "read, short of it"}, {2, "today"}} {
		box := image.Rect(lx, y+4, lx+26, y+30)
		switch l.kind {
		case 0:
			FillRect(c, box, 0)
		case 1:
			hatch(c, box, 0)
			StrokeRect(c, box, 2, 0)
		case 2:
			StrokeRect(c, box, 3, 0)
		}
		DrawStringTop(c, Small, l.text, lx+36, y, 90)
		lx += 36 + Measure(Small, l.text) + 34
	}
	end := r.Max.Y - 16
	more := "Five weeks, personal bests, all time  ›"
	DrawStringTop(c, Small, more, x1-Measure(Small, more), end-Small.Line, 60)
	return hits
}

// statsLongView is the Stats screen's second page.
func statsLongView(c *image.RGBA, v habitView, x0, x1, y int, wide bool, section func(string, string), yp *int) {
	firstSec := true
	sec := func(t, r string) {
		if firstSec { // right under the header's rule: no rule of its own
			firstSec = false
			DrawTracked(c, Small, t, x0, y, 60, 3)
			if r != "" {
				DrawStringTop(c, Small, r, x1-Measure(Small, r), y, 60)
			}
			y += Small.Line + 14
			return
		}
		*yp = y
		section(t, r)
		y = *yp
	}
	date := func(iso string) string {
		t, err := time.Parse("2006-01-02", iso)
		if err != nil {
			return ""
		}
		return t.Format("Mon 2 Jan")
	}

	// ---- five weeks: one square a day, its date in the corner, its minutes in it
	days := 0
	for _, d := range v.Cal {
		if d.Minutes > 0 {
			days++
		}
	}
	sec("FIVE WEEKS", fmt.Sprintf("read on %d of the last %d days", days, 35-countFuture(v)))
	gap := 12
	cell := (x1 - x0 - 6*gap) / 7
	ch := 70
	if wide { // turned on its side: shorter squares, so the bests fit above the footer
		ch, gap = 52, 8
	}
	for k, d := range []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} {
		DrawStringTop(c, Small, d, x0+k*(cell+gap), y, 110)
	}
	y += Small.Line + 8
	for k, d := range v.Cal {
		x := x0 + (k%7)*(cell+gap)
		yy := y + (k/7)*(ch+gap)
		box := image.Rect(x, yy, x+cell, yy+ch)
		num, fg := "", uint8(0)
		switch {
		case d.Future:
			StrokeRect(c, box, 1, 200)
			fg = 170
		case d.Minutes == 0:
			StrokeRect(c, box, 1, 150)
			fg = 120
		case d.Seconds >= v.Goal*60:
			FillRect(c, box, 0)
			fg, num = 255, strconv.Itoa(d.Minutes)
		case d.Seconds >= v.StreakMin*60:
			hatch(c, box, 0)
			StrokeRect(c, box, 2, 0)
			num = strconv.Itoa(d.Minutes)
		default:
			StrokeRect(c, box, 2, 0)
			num = strconv.Itoa(d.Minutes)
		}
		plate := num != "" && fg != 255 && d.Seconds >= v.StreakMin*60 // white under the figures on a hatched square
		if t, err := time.Parse("2006-01-02", d.Date); err == nil {
			s := strconv.Itoa(t.Day())
			if plate {
				FillRect(c, image.Rect(x+4, yy+4, x+16+Measure(Small, s), yy+8+Small.Line), 255)
			}
			DrawStringTop(c, Small, s, x+10, yy+5, fg)
		}
		if num != "" {
			if plate {
				FillRect(c, image.Rect(x+cell-Measure(Bold, num)-20, yy+ch-Bold.Line-6, x+cell-4, yy+ch-4), 255)
			}
			DrawStringTop(c, Bold, num, x+cell-Measure(Bold, num)-12, yy+ch-Bold.Line-3, fg)
		}
		if d.Today {
			StrokeRect(c, box.Inset(-6), 4, 0)
		}
	}
	y += 5*(ch+gap) + 4
	lx := x0
	for _, l := range []struct {
		kind int
		text string
	}{{0, "at goal"}, {1, fmt.Sprintf("%d min or more", v.StreakMin)}, {2, "a little"}} {
		box := image.Rect(lx, y+4, lx+26, y+30)
		switch l.kind {
		case 0:
			FillRect(c, box, 0)
		case 1:
			hatch(c, box, 0)
			StrokeRect(c, box, 2, 0)
		case 2:
			StrokeRect(c, box, 2, 0)
		}
		DrawStringTop(c, Small, l.text, lx+36, y, 90)
		lx += 36 + Measure(Small, l.text) + 34
	}
	y += Small.Line + 40

	// ---- personal bests, three to a row
	allTimeDone := false
	sec("PERSONAL BESTS", "")
	colW := (x1 - x0) / 3
	k := 0
	rowH := Small.Line + statMid.Line + Small.Line + 24
	best := func(label, value, when string, isNew bool) {
		x := x0 + (k%3)*colW
		yy := y + (k/3)*rowH
		k++
		DrawStringTop(c, Small, label, x, yy, 90)
		w := DrawString(c, statMid, value, x, yy+Small.Line+statMid.Asc, 0)
		if isNew {
			tag := "NEW"
			tw := MeasureTracked(Small, tag, 2) + 16
			box := image.Rect(x+w+12, yy+Small.Line+statMid.Asc-Small.Line-4, x+w+12+tw, yy+Small.Line+statMid.Asc+2)
			if box.Max.X > x+colW-8 { // no room beside the figure: above it, after the label
				lx := x + Measure(Small, label) + 12
				box = image.Rect(lx, yy-2, lx+tw, yy+Small.Line+2)
			}
			FillRect(c, box, 0)
			DrawTracked(c, Small, tag, box.Min.X+8, box.Min.Y+3, 255, 2)
		}
		if when != "" {
			DrawStringTop(c, Small, fitText(Small, when, colW-30), x, yy+Small.Line+statMid.Line, 110)
		}
	}
	if sn := v.Snap; sn != nil && sn.Bests.Day != nil {
		b := sn.Bests
		best("Longest day", hm(b.Day.Minutes), date(b.Day.Date), b.Day.New)
		if b.WordsDay != nil {
			best("Most words in a day", commas(b.WordsDay.Words), date(b.WordsDay.Date), b.WordsDay.New)
		}
		if b.Session != nil {
			best("Longest sitting", hm(b.Session.Minutes), date(b.Session.Date)+"  ·  "+b.Session.Title, b.Session.New)
		}
		if b.Week != nil {
			best("Best week", hm(b.Week.Minutes), "week of "+date(b.Week.Start), b.Week.New)
		}
		streakNew := b.Streak != nil && b.Streak.New || v.Streak > 1 && v.Streak >= v.Best
		when := ""
		if v.Streak >= v.Best && v.Streak > 0 {
			when = "going now"
		} else if b.Streak != nil {
			when = "to " + date(b.Streak.End)
		}
		best("Longest streak", plural(v.Best, "day"), when, streakNew)
		if wide && k%3 != 0 { // on its side there is no room below: all time takes the free cell
			when := ""
			if sn.Lifetime.Sessions > 0 {
				when = fmt.Sprintf("%s  ·  %s", hm(sn.Lifetime.Minutes), plural(sn.Lifetime.Sessions, "sitting"))
			}
			best("All time", commas(v.Words)+" words", when, false)
			allTimeDone = true
		}
		y += ((k+2)/3)*rowH + 6
	} else {
		y = WrapDrawMax(c, Body, "Your records appear here after your first sittings.", x0, y, x1-x0, 110, 2) + 20
	}

	// ---- all time, and the next milestone
	if allTimeDone {
		*yp = y
		return
	}
	sec("ALL TIME", "")
	life := commas(v.Words) + " words"
	w := DrawStringTop(c, statMid, life, x0, y, 0)
	if sn := v.Snap; sn != nil {
		extra := fmt.Sprintf("   %s  ·  %s", hm(sn.Lifetime.Minutes), plural(sn.Lifetime.Sessions, "sitting"))
		DrawStringTop(c, Small, fitText(Small, extra, x1-x0-w), x0+w, y+statMid.Asc-Small.Asc, 60)
	}
	y += statMid.Line + 4
	if v.Words >= 45_000 {
		DrawStringTop(c, Small, fmt.Sprintf("About %s novels' worth.", strconv.FormatFloat(math.Round(float64(v.Words)/90_000*10)/10, 'f', -1, 64)), x0, y, 60)
		y += Small.Line + 10
	}
	if v.NextMilestone > 0 {
		frac := float64(v.Words-v.PrevMilestone) / float64(v.NextMilestone-v.PrevMilestone)
		lab := fmt.Sprintf("%s to go to %s", commas(v.NextMilestone-v.Words), shortNum(v.NextMilestone))
		bw := x1 - x0 - Measure(Small, lab) - 30
		StrokeRect(c, image.Rect(x0, y+8, x0+bw, y+28), 2, 0)
		FillRect(c, image.Rect(x0, y+8, x0+int(float64(bw)*frac), y+28), 0)
		DrawStringTop(c, Small, lab, x1-Measure(Small, lab), y+2, 0)
	}
	*yp = y
}

func countFuture(v habitView) int {
	n := 0
	for _, d := range v.Cal {
		if d.Future {
			n++
		}
	}
	return n
}
