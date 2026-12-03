package main

import (
	"encoding/json"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Paper books (LIST-16). A book read on paper with the reading companion
// (experiments/companion, its own binary) shows in the desk's OPEN like any
// book in progress. A tap hands the device over: the session supervisor
// (os/session.sh) launches whatever /tmp/reubenos/next names when this app
// exits, and the companion names this app the same way on its own exit. So
// the two read as one place, with nothing else in this app changed.

// paperSummary is what the companion writes to state/summary.json on every
// save — a few fields, so the desk never parses the book.
type paperSummary struct {
	App     string  `json:"app"` // the binary to hand over to
	Title   string  `json:"title"`
	Author  string  `json:"author"`
	Page    string  `json:"page"`    // the page the owner is on, as their copy numbers it
	Last    string  `json:"last"`    // the book's last page
	Pct     float64 `json:"pct"`     // 0..1
	TS      string  `json:"ts"`      // RFC3339: last read (or now, mid-session)
	Door    string  `json:"door"`    // the companion's last-used way of working
	Session bool    `json:"session"` // a reading session is running
}

// paperDirs is where companion installs live (set from the app's base).
var paperDirs []string

// handOffTo is the app named at exit; "" = an ordinary exit to Nickel.
var handOffTo, handOffTitle string

func initPaper(base string) {
	paperDirs = []string{filepath.Join(filepath.Dir(base), "companion")}
}

// paperBooks: only under reubenOS, whose supervisor makes the hand-over work.
func paperBooks() []paperSummary {
	if os.Getenv("REUBENOS") != "1" && !paperSim {
		return nil
	}
	var out []paperSummary
	for _, d := range paperDirs {
		raw, err := os.ReadFile(filepath.Join(d, "state", "summary.json"))
		if err != nil {
			continue
		}
		var s paperSummary
		if json.Unmarshal(raw, &s) != nil || s.Title == "" {
			continue
		}
		if s.App == "" {
			s.App = filepath.Base(d)
		}
		if _, err := os.Stat(filepath.Join(d, s.App)); err != nil && !paperSim {
			continue // the binary isn't there to hand over to
		}
		out = append(out, s)
	}
	return out
}

// paperSim lets the simulator show a paper book without reubenOS.
var paperSim bool

// paperRow draws a paper book the way docRow draws a book in progress: spine,
// title, a quiet line, and at the right the page you're on with a bar.
func paperRow(c *image.RGBA, row image.Rectangle, s paperSummary) {
	x := row.Min.X
	FillRect(c, image.Rect(x, row.Min.Y+16, x+5, row.Max.Y-22), 0)
	x += 20
	fig := "p." + s.Page
	if s.Last != "" {
		fig += " of " + s.Last
	}
	if s.Session {
		fig = "reading now · " + fig
	}
	fw := Measure(Small, fig)
	DrawStringTop(c, Bold, fitText(Bold, s.Title, row.Max.X-x-fw-40), x, row.Min.Y+14, 0)
	DrawStringTop(c, Small, fig, row.Max.X-fw, row.Min.Y+22, 0)
	sub := "on paper"
	if s.Author != "" {
		sub = s.Author + "  ·  on paper"
	}
	if s.Door != "" {
		sub += "  ·  " + strings.ToUpper(s.Door[:1]) + s.Door[1:]
	}
	subY, subW := row.Min.Y+14+Bold.Line+2, row.Max.X-x
	const bw = 132
	bar := image.Rect(row.Max.X-bw, subY+16, row.Max.X, subY+24)
	StrokeRect(c, bar, 1, 0)
	FillRect(c, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+max(int(float64(bw)*s.Pct), 3), bar.Max.Y), 0)
	subW -= bw + 36
	DrawStringTop(c, Small, fitText(Small, sub, subW), x, subY, 60)
	HLine(c, row.Min.X, row.Max.X, row.Max.Y-10, 1, 190)
}

// openPaper hands the device to the companion: name it as the next app and
// leave; the supervisor starts it (about a second).
func openPaper(a *App, s paperSummary) {
	if paperSim {
		log.Printf("paper: would hand over to %s", s.App)
		return
	}
	if err := os.WriteFile("/tmp/reubenos/next", []byte(s.App+"\n"), 0o644); err != nil {
		log.Printf("paper: hand-over to %s: %v", s.App, err)
		return
	}
	handOffTo, handOffTitle = s.App, s.Title
	log.Printf("paper: handing over to %s", s.App)
	a.Quit = true
}

// paperTS orders a paper book among the documents in progress.
func paperTS(s paperSummary) string {
	if s.Session {
		return time.Now().UTC().Format(time.RFC3339)
	}
	return s.TS
}

// drawHandOff is the exit screen when handing over rather than leaving.
func drawHandOff(c *image.RGBA) {
	b := c.Bounds()
	FillRect(c, b, 255)
	DrawStringTop(c, H1, fitText(H1, handOffTitle, b.Dx()-160), 80, b.Dy()/2-80, 0)
	DrawStringTop(c, Body, fmt.Sprintf("opening the companion for your paper copy…"), 80, b.Dy()/2+20, 60)
}
