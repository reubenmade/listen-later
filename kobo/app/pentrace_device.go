//go:build !sim

package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

// The pen trace: every pen event as the digitizer gave it (time, position,
// pressure, hover included), one per line, for tuning how ink is drawn
// against real handwriting (tools/inkbench). Off unless the file
// pen-trace.on exists beside the binary; stops by itself at 4 MB.
//
//	kind t_us x y pressure button eraser     kind: d down, m move, u up, h hover
var (
	penTrace     *bufio.Writer
	penTraceFile *os.File
	penTraceLeft = 4 << 20
)

func penTraceInit(base string) {
	if _, err := os.Stat(filepath.Join(base, "pen-trace.on")); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(base, "pen-trace.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("pen trace: %v", err)
		return
	}
	if st, err := f.Stat(); err == nil {
		penTraceLeft -= int(st.Size())
	}
	penTraceFile, penTrace = f, bufio.NewWriterSize(f, 64<<10)
	log.Printf("pen trace: recording to pen-trace.txt (%d KB left)", penTraceLeft>>10)
}

func penTraceNote(t kit.Touch) {
	if penTrace == nil || !t.Pen || penTraceLeft <= 0 {
		return
	}
	b := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	n, _ := fmt.Fprintf(penTrace, "%c %d %d %d %d %d %d\n", "dmuh"[t.Kind], t.T, t.X, t.Y, t.Pressure, b(t.Button), b(t.Eraser))
	penTraceLeft -= n
	if t.Kind == kit.TouchUp {
		penTrace.Flush()
	}
}

// Pen lag, measured: for each pen stroke, how long its samples waited
// between the digitizer reporting them and the app taking them up (the
// queue: it grows while a screen update is being sent), and how long the
// app then spent on each. One log line per stroke, the first 300 strokes of
// a session.
var penLag struct {
	wait, work []float64 // ms
	strokes    int
}

func penLagNote(t kit.Touch, taken time.Time) {
	if !t.Pen || t.T == 0 || t.Kind == kit.TouchHover || penLag.strokes >= 300 {
		return
	}
	penLag.wait = append(penLag.wait, float64(taken.UnixMicro()-t.T)/1000)
	penLag.work = append(penLag.work, float64(time.Since(taken).Microseconds())/1000)
	if t.Kind != kit.TouchUp {
		return
	}
	penLag.strokes++
	stat := func(v []float64) (med, p95, mx, sum float64) {
		s := append([]float64(nil), v...)
		sort.Float64s(s)
		for _, x := range s {
			sum += x
		}
		return s[len(s)/2], s[len(s)*95/100], s[len(s)-1], sum
	}
	wm, w95, wx, _ := stat(penLag.wait)
	km, k95, kx, ks := stat(penLag.work)
	log.Printf("pen lag: %d samples · waited med %.0f p95 %.0f max %.0f ms · handled med %.2f p95 %.1f max %.0f ms, %.0f ms in all",
		len(penLag.wait), wm, w95, wx, km, k95, kx, ks)
	penLag.wait, penLag.work = penLag.wait[:0], penLag.work[:0]
}
