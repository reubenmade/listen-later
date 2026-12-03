package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// reubenOS: the companion is reached from the Reading desk (LIST-16 in the
// main app), not NickelMenu. The desk reads state/summary.json to show this
// book in OPEN; a tap there names this binary in /tmp/reubenos/next and exits.
// On the way in, this app names the desk the same way, so every exit — the
// back button, a crash, five corner taps — lands back in reading.

const nextFile = "/tmp/reubenos/next"

// summary mirrors app/paper.go's paperSummary.
type summary struct {
	App     string  `json:"app"`
	Title   string  `json:"title"`
	Author  string  `json:"author"`
	Page    string  `json:"page"`
	Last    string  `json:"last"`
	Pct     float64 `json:"pct"`
	TS      string  `json:"ts"`
	Door    string  `json:"door"`
	Session bool    `json:"session"`
}

// underReubenOS is true when the session supervisor launched us.
func underReubenOS() bool { return os.Getenv("REUBENOS") == "1" }

// writeSummary is called after every Save.
func (a *App) writeSummary(dir string) {
	b, s := a.Book, a.St.S
	ts := s.PosAt
	if ts.IsZero() {
		ts = now()
	}
	last := ""
	for i := len(b.Pages) - 1; i >= 0; i-- {
		if PageNumber(b.Pages[i]) > 0 {
			last = a.St.PaperPage(b.Pages[i])
			break
		}
	}
	sum := summary{
		App: "companion", Title: b.Title, Author: b.Author,
		Page: a.St.PaperPage(b.PageAt(s.Pos)), Last: last,
		Pct: float64(b.WordAt(s.Pos)) / float64(max(1, b.TotalWords())),
		TS:  ts.UTC().Format(time.RFC3339), Door: s.LastDoor, Session: s.Open != nil,
	}
	raw, _ := json.Marshal(sum)
	path := filepath.Join(dir, "summary.json")
	if err := os.WriteFile(path+".tmp", raw, 0o644); err != nil {
		log.Printf("summary: %v", err)
		return
	}
	os.Rename(path+".tmp", path)
}

// returnToReading names the desk as the app after this one.
func returnToReading() {
	name := "listenlater"
	if raw, err := os.ReadFile("/usr/local/reubenos/app"); err == nil {
		if n := strings.TrimSpace(string(raw)); n != "" && n != "nickel" {
			name = n
		}
	}
	os.MkdirAll(filepath.Dir(nextFile), 0o755)
	if err := os.WriteFile(nextFile, []byte(name+"\n"), 0o644); err != nil {
		log.Printf("reubenos: %v", err)
	}
}

// OpenLastDoor starts in the way of working used last time (the launcher
// stays one back away), so a tap on the desk lands where you left off.
func (a *App) OpenLastDoor() {
	if o := a.St.S.Open; o != nil { // a session left running: straight back in
		var face Screen
		switch o.Variant {
		case "glance":
			face = &GlanceFace{a: a}
		case "clicker":
			face = &Floor{a: a}
		case "pad":
			face = &Bench{a: a}
		}
		if face != nil {
			a.Variant = o.Variant
			a.stack = []Screen{&Launcher{a: a}, face}
			return
		}
	}
	if !a.St.S.Calibrated {
		return
	}
	for _, v := range variants {
		if v.ID == a.St.S.LastDoor {
			a.Variant = v.ID
			a.stack = []Screen{&Launcher{a: a}, v.Open(a)}
			return
		}
	}
}

func exitLabel() string {
	if underReubenOS() {
		return "‹ Reading"
	}
	return "Exit to Kobo"
}
