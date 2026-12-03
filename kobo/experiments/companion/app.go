package main

import (
	"fmt"
	"image"
	"sort"
	"time"

	"github.com/reubenmade/kobo-pkm/kit"
)

const (
	ScreenW = 1264
	ScreenH = 1680

	keyPageBack    = 193
	keyPageForward = 194
)

// Screen is one full-screen state. A variant is a stack of screens.
type Screen interface {
	Render(c *image.RGBA)   // paint the whole screen
	Touch(t kit.Touch) bool // true = handled
	Key(code int)           // page-turn buttons
	Step()                  // per tick
}

// Variant is one rival implementation of the companion.
type Variant struct {
	ID      string
	Name    string
	Tagline string
	Pitch   string
	Open    func(a *App) Screen
	Sim     func(h *Harness) // simulator scenario
}

var variants []Variant

var doorOrder = map[string]int{"glance": 0, "clicker": 1, "pad": 2}

func register(v Variant) {
	variants = append(variants, v)
	sort.SliceStable(variants, func(i, j int) bool { return doorOrder[variants[i].ID] < doorOrder[variants[j].ID] })
}

type App struct {
	C       *image.RGBA
	refresh func(image.Rectangle, kit.RefreshMode)
	Book    *Book
	St      *Store
	stack   []Screen
	Variant string // the variant in use (for attribution)

	// Pen ink in flight: drawn into the canvas per event, flushed to the panel
	// from Step at a bounded rate (never a refresh per input event).
	inkDirty kit.BBox
	inkLast  time.Time
	lastTick time.Time
	Exit     func()
	Ev       *Events
}

func (a *App) Log(kind string, f map[string]any) { a.Ev.Log(a.Variant, kind, f) }

func NewApp(c *image.RGBA, refresh func(image.Rectangle, kit.RefreshMode), book *Book, st *Store) *App {
	a := &App{C: c, refresh: refresh, Book: book, St: st, inkDirty: kit.EmptyBBox()}
	a.stack = []Screen{&Launcher{a: a}}
	return a
}

func (a *App) top() Screen { return a.stack[len(a.stack)-1] }

func (a *App) Push(s Screen) { a.stack = append(a.stack, s); a.Redraw(kit.RefreshFull) }
func (a *App) Replace(s Screen) {
	a.stack[len(a.stack)-1] = s
	a.Redraw(kit.RefreshFull)
}
func (a *App) Pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
	a.Redraw(kit.RefreshFull)
}

// Reset makes s the only screen above the launcher.
func (a *App) Reset(s Screen) {
	a.stack = append(a.stack[:1], s)
	a.Redraw(kit.RefreshFull)
}

func (a *App) Home() {
	a.stack = a.stack[:1]
	a.Redraw(kit.RefreshFull)
}

// Redraw repaints the top screen. Full flashes (GC16) are for screen changes;
// Auto for in-place updates.
func (a *App) Redraw(mode kit.RefreshMode) {
	kit.FillRect(a.C, a.C.Bounds(), 255)
	a.top().Render(a.C)
	a.refresh(a.C.Bounds(), mode)
}

func (a *App) RefreshRect(r image.Rectangle, mode kit.RefreshMode) { a.refresh(r, mode) }

func (a *App) Touch(t kit.Touch) { a.top().Touch(t) }
func (a *App) Key(code int)      { a.top().Key(code) }

func (a *App) Step() {
	if !a.inkDirty.IsEmpty() && time.Since(a.inkLast) > 60*time.Millisecond {
		a.refresh(a.inkDirty.Rect(a.C.Bounds()), kit.RefreshPen)
		a.inkDirty = kit.EmptyBBox()
		a.inkLast = time.Now()
	}
	a.top().Step()
}

// CanDoze: nothing in flight (no ink waiting, no screen asking to stay up).
func (a *App) CanDoze() bool {
	if !a.inkDirty.IsEmpty() {
		return false
	}
	if d, ok := a.top().(interface{ Busy() bool }); ok && d.Busy() {
		return false
	}
	return true
}

// InkDirty queues a region of fresh pen ink for the next flush.
func (a *App) InkDirty(b kit.BBox) { a.inkDirty.Union(b) }

// ---- widgets ----------------------------------------------------------------

type Btn struct {
	R     image.Rectangle
	Label string
	Act   func()
	Style int // 0 outline, 1 filled, 2 bare text
	Face  *kit.Face
}

const (
	BtnOutline = iota
	BtnFilled
	BtnBare
)

func (b Btn) Draw(c *image.RGBA) {
	f := T.UIBold
	if b.Face != nil {
		f = *b.Face
	}
	fg := uint8(0)
	switch b.Style {
	case BtnFilled:
		kit.FillRect(c, b.R, 0)
		fg = 255
	case BtnOutline:
		kit.FillRect(c, b.R, 255)
		kit.Frame(c, b.R.Min.X, b.R.Min.Y, b.R.Dx(), b.R.Dy(), 3, 0)
	}
	y := b.R.Min.Y + (b.R.Dy()-f.Line)/2 + f.Asc + 2
	kit.DrawCentered(c, f, b.Label, b.R.Min.X, b.R.Dx(), y, fg)
}

// Buttons is a screen's tappable set.
type Buttons []Btn

func (bs Buttons) Draw(c *image.RGBA) {
	for _, b := range bs {
		b.Draw(c)
	}
}

// Tap fires the button under (x, y), with a little slop.
func (bs Buttons) Tap(x, y int) bool {
	pt := image.Pt(x, y)
	for i := len(bs) - 1; i >= 0; i-- {
		if pt.In(bs[i].R.Inset(-12)) && bs[i].Act != nil {
			bs[i].Act()
			return true
		}
	}
	return false
}

// Tapper turns raw touches into taps (down+up close together, not a drag).
type Tapper struct {
	down   bool
	x0, y0 int
	moved  bool
}

// Feed returns true with the tap point when t completes a tap.
func (tp *Tapper) Feed(t kit.Touch) (int, int, bool) {
	switch t.Kind {
	case kit.TouchDown:
		tp.down, tp.x0, tp.y0, tp.moved = true, t.X, t.Y, false
	case kit.TouchMove:
		if tp.down && (abs(t.X-tp.x0) > 30 || abs(t.Y-tp.y0) > 30) {
			tp.moved = true
		}
	case kit.TouchUp:
		was := tp.down && !tp.moved && !t.Cancel
		tp.down = false
		if was {
			return tp.x0, tp.y0, true
		}
	}
	return 0, 0, false
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Header draws a thin top bar: title left, right text right; returns y below.
func Header(c *image.RGBA, left, right string) int {
	kit.DrawString(c, T.Tag, left, 60, 70, 0)
	if right != "" {
		w := kit.Measure(T.Tag, right)
		kit.DrawString(c, T.Tag, right, ScreenW-60-w, 70, 0)
	}
	kit.HLine(c, 60, ScreenW-60, 92, 2, 0)
	return 110
}

// Clock formats minutes as "1h 05" / "23 min".
func Clock(min float64) string {
	m := int(min + 0.5)
	if m >= 60 {
		return fmt.Sprintf("%dh %02d", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

// ---- the launcher ---------------------------------------------------------------

// Launcher picks which rival companion to use. The book state is shared, so
// switching costs nothing.
type Launcher struct {
	a    *App
	btns Buttons
	tap  Tapper
}

func (l *Launcher) Render(c *image.RGBA) {
	a := l.a
	b := a.Book
	y := 150
	kit.DrawString(c, T.Tag, "READING COMPANION · EXPERIMENT", 80, y, 0)
	y += 90
	y = Wrap(c, T.Title, b.Title, 80, y, ScreenW-160, 0)
	kit.DrawString(c, T.UI, b.Author, 80, y+20, 60)
	y += 90
	// where the book stands
	p := a.St.S.Pos
	ch := b.ChapterOf(p.B)
	pct := 100 * b.WordAt(p) / max(1, b.TotalWords())
	status := fmt.Sprintf("p.%s · %s · %d%% · %s read", a.St.PaperPage(b.PageAt(p)), ch.Label(), pct, Clock(a.St.ReadTotal()))
	if a.St.S.Open != nil {
		status = "Session running · " + status
	}
	kit.DrawString(c, T.UISmall, Clip(T.UISmall, status, ScreenW-160), 80, y, 0)
	y += 30
	kit.FillRect(c, image.Rect(80, y, ScreenW-80, y+10), 220)
	kit.FillRect(c, image.Rect(80, y, 80+(ScreenW-160)*pct/100, y+10), 0)
	y += 60

	l.btns = nil
	cardH := (ScreenH - y - 120) / max(1, len(variants))
	for i, v := range variants {
		v := v
		r := image.Rect(80, y, ScreenW-80, y+cardH-30)
		kit.Frame(c, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), 3, 0)
		kit.FillRect(c, image.Rect(r.Min.X, r.Min.Y, r.Min.X+110, r.Max.Y), 0)
		kit.DrawCentered(c, T.Big, fmt.Sprint(i+1), r.Min.X, 110, r.Min.Y+100, 255)
		tx := r.Min.X + 150
		tw := r.Max.X - tx - 40
		ty := r.Min.Y + 70
		kit.DrawString(c, T.Head, v.Name, tx, ty, 0)
		ty += 30
		ty = Wrap(c, T.UIBold, v.Tagline, tx, ty, tw, 0)
		Wrap(c, T.UISmall, v.Pitch, tx, ty+8, tw, 70)
		l.btns = append(l.btns, Btn{R: r, Style: BtnBare, Act: func() {
			a.Variant = v.ID
			a.St.S.LastDoor = v.ID
			a.St.Save()
			if !a.St.S.Calibrated {
				a.Push(Calibrate(a, func() { a.Replace(v.Open(a)) }))
				return
			}
			a.Push(v.Open(a))
		}})
		y += cardH
	}
	kit.DrawString(c, T.UISmall, "One book, one record: progress, marks and notes carry across all of them.", 80, ScreenH-70, 90)
	if a.Exit != nil {
		b := Btn{R: image.Rect(ScreenW-330, 120, ScreenW-80, 190), Label: exitLabel(), Face: &T.UISmall, Act: a.Exit}
		b.Draw(c)
		l.btns = append(l.btns, b)
	}
}

func (l *Launcher) Touch(t kit.Touch) bool {
	if x, y, ok := l.tap.Feed(t); ok {
		return l.btns.Tap(x, y)
	}
	return false
}
func (l *Launcher) Key(code int) {}
func (l *Launcher) Step()        {}
