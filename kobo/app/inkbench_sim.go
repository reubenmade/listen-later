//go:build sim

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"sort"
	"strings"
)

// The ink bench: draw a recorded pen trace (pentrace_device.go) with the nib
// as it stands, off the device, and say what the hand actually did.
//
//	ll-sim inkbench pen-trace.txt out.png
//
// writes out.png (the page as it settles, in grey) and out-1bit.png (what
// the fast waveform shows while the pen is down), and prints how hard and
// how fast the strokes were — the numbers the nib's constants are set from.
func inkBench(args []string) {
	if len(args) < 2 {
		fmt.Println("usage: ll-sim inkbench TRACE OUT.png")
		os.Exit(2)
	}
	f, err := os.Open(args[0])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	defer f.Close()
	type sample struct {
		kind       byte
		t          int64
		x, y, p    int
		btn, erase int
	}
	var all []sample
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var s sample
		if n, _ := fmt.Sscanf(sc.Text(), "%c %d %d %d %d %d %d", &s.kind, &s.t, &s.x, &s.y, &s.p, &s.btn, &s.erase); n == 7 {
			all = append(all, s)
		}
	}
	c := image.NewRGBA(image.Rect(0, 0, 1680, 1680))
	draw.Draw(c, c.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)

	var press, speed, gaps, widths []float64
	strokes, dots := 0, 0
	var nib Nib
	var pen inkPen
	var last sample
	n := 0
	for _, s := range all {
		if s.btn == 1 || s.erase == 1 {
			continue
		}
		switch s.kind {
		case 'd':
			nib, pen, n = Nib{}, inkPen{}, 0
			fallthrough
		case 'm':
			if s.kind == 'm' && n > 0 && abs(s.x-last.x)+abs(s.y-last.y) < 2 {
				continue // the app's jitter filter
			}
			if n > 0 {
				dt := float64(s.t-last.t) / 1000
				if dt > 0 {
					gaps = append(gaps, dt)
					speed = append(speed, math.Hypot(float64(s.x-last.x), float64(s.y-last.y))/dt)
				}
			}
			p := nib.Point(s.x, s.y, s.p, s.t)
			pen.add(c, float64(s.x), float64(s.y), inkW(p[2]), c.Bounds())
			press = append(press, float64(s.p))
			widths = append(widths, inkW(p[2]))
			last, n = s, n+1
		case 'u':
			pen.end(c, c.Bounds())
			strokes++
			if n <= 2 {
				dots++
			}
			n = 0
		}
	}
	save := func(path string, img image.Image) {
		o, err := os.Create(path)
		if err != nil {
			fmt.Println(err)
			return
		}
		png.Encode(o, img)
		o.Close()
	}
	save(args[1], c)
	bit := image.NewGray(c.Bounds())
	for i := 0; i < len(bit.Pix); i++ {
		if c.Pix[i*4] >= 128 {
			bit.Pix[i] = 255
		}
	}
	save(args[1][:len(args[1])-4]+"-1bit.png", bit)

	pct := func(v []float64, q float64) float64 {
		if len(v) == 0 {
			return 0
		}
		s := append([]float64(nil), v...)
		sort.Float64s(s)
		return s[int(q*float64(len(s)-1))]
	}
	row := func(name string, v []float64, unit string) {
		fmt.Printf("%-10s 5%% %7.1f   25%% %7.1f   50%% %7.1f   75%% %7.1f   95%% %7.1f   max %7.1f  %s\n",
			name, pct(v, .05), pct(v, .25), pct(v, .5), pct(v, .75), pct(v, .95), pct(v, 1), unit)
	}
	fmt.Printf("%d samples, %d strokes (%d of 1-2 points)\n", len(all), strokes, dots)
	row("pressure", press, "raw 0..4096")
	row("speed", speed, "px/ms")
	row("gap", gaps, "ms between samples kept")
	row("width", widths, "px drawn")
}

// renderNoteFile draws a saved note (the scratchpad's file) from top to
// bottom as one picture, however long it is: typed text and handwriting in
// the order they were made. It is how a note sent from the device is read
// on the Mac (dev listen).
func renderNoteFile(args []string) {
	if len(args) < 2 {
		fmt.Println("usage: ll-sim note NOTE.json OUT.png")
		os.Exit(2)
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	var f scratchFile
	if err := json.Unmarshal(data, &f); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	InitFonts()
	applyReader() // the reading face the note's text is set in
	const W, m = 1264, noteM
	bodyW := W - 2*m
	type part struct {
		lines []string
		ink   *NoteBlock
		h     int
	}
	var parts []part
	total := m
	for i := range f.Blocks {
		b := &f.Blocks[i]
		if b.T == "ink" {
			sc := 1.0
			if b.W > 0 {
				sc = float64(bodyW) / float64(b.W)
			}
			parts = append(parts, part{ink: b, h: int(float64(b.H)*sc) + rdBody.Line/2})
		} else {
			var lines []string
			for _, p := range strings.Split(b.Text, "\n") {
				w := wrapLines(rdBody, p, bodyW)
				if len(w) == 0 {
					w = []string{""}
				}
				lines = append(lines, w...)
			}
			parts = append(parts, part{lines: lines, h: len(lines)*rdBody.Line + rdBody.Line/2})
		}
		total += parts[len(parts)-1].h
	}
	c := image.NewRGBA(image.Rect(0, 0, W, max(total+m, 200)))
	draw.Draw(c, c.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	y := m
	for _, p := range parts {
		if p.ink != nil {
			sc := 1.0
			if p.ink.W > 0 {
				sc = float64(bodyW) / float64(p.ink.W)
			}
			top := y
			for _, st := range p.ink.Strokes {
				InkStroke(c, st, func(q [3]int) (float64, float64) {
					return float64(m) + float64(q[0])*sc, float64(top) + float64(q[1])*sc
				}, sc, c.Bounds())
			}
		} else {
			for i, l := range p.lines {
				DrawStringTop(c, rdBody, l, m, y+i*rdBody.Line, 0)
			}
		}
		y += p.h
	}
	o, err := os.Create(args[1])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	png.Encode(o, c)
	o.Close()
}
