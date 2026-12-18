package main

import (
	"image"
	"log"
	"time"
)

// RefreshMode maps to e-ink waveforms: Fast = DU (binary, low latency,
// for pen strokes and selection), Auto = controller picks (widget updates),
// Full = GC16 with a full flash (page turns, clears ghosting).
type RefreshMode int

const (
	RefreshFast RefreshMode = iota
	RefreshAuto
	RefreshFull
	RefreshPen // lowest latency: A2 pen waveform on MTK, DU elsewhere

	// RefreshGC16Part drives changed pixels through the full grey waveform
	// without flashing the whole screen (kit.RefreshGC16Part, same value).
	RefreshGC16Part RefreshMode = 6
	// RefreshColorFull is the colour waveform with a flash, with the driver's
	// colour enhancement on: for pictures (kit.RefreshColorFull, same value).
	RefreshColorFull RefreshMode = 9
)

type Display interface {
	Bounds() image.Rectangle
	Canvas() *image.RGBA
	Refresh(r image.Rectangle, mode RefreshMode)
	Close()
	Turn() int     // quarter-turns from upright
	SetTurn(k int) // replaces the canvas; its size swaps on odd turns
}

type TouchKind int

const (
	TouchDown TouchKind = iota
	TouchMove
	TouchUp
	TouchHover // pen in range but not touching (position only)
)

type Touch struct {
	Kind     TouchKind
	X, Y     int
	Pressure int   // 0..4096 normalized (0 when the device has no pressure axis)
	Eraser   bool  // pen tail eraser held
	Button   bool  // pen side button held
	Pen      bool  // the stylus, not a finger
	T        int64 // when the digitizer reported it, microseconds (0 = unknown)
	Cancel   bool  // on a TouchUp: called off (a resting hand), not a tap
}

// KeyEvent is a physical-button press or release. Both edges are delivered
// so screens can distinguish a short press from a long-press (ascend).
type KeyEvent struct {
	Code  int
	Press bool
}

type Screen interface {
	Render(a *App) // draw full screen onto the canvas (no refresh)
	Touch(a *App, t Touch)
}

// Modal is drawn over the current screen and receives all touches while open.
type Modal interface {
	Render(a *App)
	Touch(a *App, t Touch)
}

type App struct {
	D        Display
	W, H     int
	touching bool           // a finger or the pen is down
	OnGoto   func(page int) // jump the open document to a page
	// OnGotoBlock jumps the open document to the page holding a block.
	OnGotoBlock func(block int)
	// OnGotoNote jumps to a note at the back, remembering the page it left;
	// ReturnPage is that page's number while away from it (0 = not away);
	// OnReturn goes back to it.
	OnGotoNote func(block int)
	ReturnPage func() int
	OnReturn   func()
	// OnPeek opens the place a quoted passage comes from, in its own
	// document, without reading it (FEED-10); ReturnLabel is the footer's
	// way back while peeking ("" when not), and OnReturn takes it.
	OnPeek func(l docLink)
	// OnLink looks at the page a hyperlink in the text goes to (web.go).
	// l carries the address (and F, a book file's format); text is the link's words.
	OnLink      func(l libLink, text string)
	ReturnLabel func() string
	Touches     chan Touch
	Keys        chan KeyEvent // physical button press/release events
	Store       *Store
	stack       []Screen
	modal       Modal
	Quit        bool
	// Async carries results of off-thread work (Wi-Fi toggles) back to the UI
	// thread; the device loop and the sim drain it.
	Async chan func()
	// Left-edge brightness swipe in progress (see Dispatch).
	edge struct {
		armed, active  bool
		near           bool // down beside the strip: may yet turn into a swipe
		y0, x0, level0 int
		down           Touch
	}
	// barDown: a touch came down on the status bar over a modal page (see
	// modalBarTouch); the rest of that touch belongs to the bar.
	barDown bool
	// Sync state (see sync.go).
	syncing     bool
	LastSync    time.Time
	LastSyncErr error
	// OnDocMenu opens the menu for the document being read.
	OnDocMenu func()
	// OnLayoutChange re-flows open documents after a reader-settings change.
	OnLayoutChange func()
	// OpenDoc names the document being read ("" when none is);
	// OnRemotePosition moves it to a block reached on another device and
	// reports whether the page changed.
	OpenDoc          func() string
	OnRemotePosition func(block int) bool
	// Background is called when the user stops looking: before suspend and
	// before exit. Reading sessions close here.
	Background func()
	// selecting reports that the top screen is in the middle of a finger
	// selection (the edge swipe must not steal it).
	selecting func() bool
	// OnSleep suspends the device (set by the device backend; nil in the sim).
	OnSleep func()
	// Instants (instants.go). OnInstants opens the instants page and OnInstant
	// one instant, from anywhere (the pager sets both). held: the page buttons
	// down now and since when; chording: both were pressed together and the
	// rest of that press belongs to the chord. onSynced is told once when the
	// sync the chord started has finished.
	OnInstants func()
	OnInstant  func(id string)
	held       map[int]time.Time
	chording   bool
	wakeAt     time.Time    // a person's wake finished then (chord.go: the wake window)
	wakeSeeded map[int]bool // page buttons the kernel said were down at that wake
	onSynced   func(res SyncResult, err error)
}

// RequestSleep asks the backend to suspend, if it can.
func (a *App) RequestSleep() {
	if a.OnSleep != nil {
		a.OnSleep()
	}
}

// Tick gives the top screen a turn between touches (the device loop calls
// it every step): what depends on time passing, such as a held finger.
func (a *App) Tick() {
	if a.modal != nil {
		if t, ok := a.modal.(interface{ Tick(a *App) }); ok {
			t.Tick(a)
		}
		return
	}
	if t, ok := a.top().(interface{ Tick(a *App) }); ok {
		t.Tick(a)
	}
}

// DrainAsync runs any posted UI-thread callbacks.
func (a *App) DrainAsync() {
	for {
		select {
		case f := <-a.Async:
			f()
		default:
			return
		}
	}
}

// KeyScreen is implemented by screens that react to physical buttons.
type KeyScreen interface {
	Key(a *App, e KeyEvent)
}

func NewApp(d Display, store *Store) *App {
	b := d.Bounds()
	a := newApp(d, store, b)
	a.shapeChanged()
	return a
}

func newApp(d Display, store *Store, b image.Rectangle) *App {
	return &App{
		D:       d,
		W:       b.Dx(),
		H:       b.Dy(),
		Touches: make(chan Touch, 64),
		Keys:    make(chan KeyEvent, 16),
		Async:   make(chan func(), 8),
		Store:   store,
	}
}

func (a *App) top() Screen {
	if len(a.stack) == 0 {
		return nil
	}
	return a.stack[len(a.stack)-1]
}

func (a *App) Push(s Screen) {
	log.Printf("ui: push %T", s)
	a.stack = append(a.stack, s)
	a.Render(RefreshFull)
}

func (a *App) Pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
	log.Printf("ui: pop -> %T", a.top())
	a.Render(RefreshFull)
}

// Render redraws the top screen (and modal, if any) and refreshes the display.
func (a *App) Render(mode RefreshMode) {
	defer a.noteActivity()
	FillRect(a.D.Canvas(), a.D.Bounds(), 255)
	if s := a.top(); s != nil {
		s.Render(a)
	}
	a.drawInstantTab() // the ribbon on the right edge (instants.go); under any modal
	if a.modal != nil {
		a.modal.Render(a)
	}
	a.D.Refresh(a.D.Bounds(), mode)
}

// sizedModal lets a modal declare its footprint so opening it can flash
// just that region with the full waveform — kills e-ink ghosting under it.
type sizedModal interface{ Rect() image.Rectangle }

func (a *App) ShowModal(m Modal) {
	a.modal = m
	a.Render(RefreshAuto)
	if sm, ok := m.(sizedModal); ok {
		a.D.Refresh(sm.Rect().Inset(-10), RefreshFull)
	}
}

func (a *App) CloseModal() {
	a.modal = nil
	a.Render(RefreshAuto)
}

// DispatchKey routes one physical-button event. Shared by the device event
// loop and the simulator (which injects events directly).
func (a *App) DispatchKey(e KeyEvent) {
	defer a.noteActivity()
	// Power button and sleep cover never get here on device: the kit runtime
	// owns them (they suspend). Ignore the cover's other edge too.
	if e.Code == 116 || e.Code == 35 || e.Code == 59 {
		return
	}
	// Both page buttons together are a chord (instants.go), not two presses.
	if a.chordKey(e) {
		return
	}
	if a.modal == nil {
		if h, ok := a.top().(KeyScreen); ok {
			h.Key(a, e)
		}
	}
}

// Dispatch routes one touch to the modal (if open) or the top screen.
// edgeW is the strip along the left edge that belongs to the frontlight.
const edgeW = 64

// edgeNear: a finger that comes down this close to the left edge and then
// moves vertically also works the frontlight (see edgeSwipe).
const edgeNear = 200

// edgeSwipe: drag up or down along the left edge to raise or lower the
// frontlight. There is no ambient light sensor, so the light has to be
// reachable without being able to see the screen — walk into a dark room,
// swipe up the left edge, and it comes on. 4px per percent, in steps of 5.
// A touch that doesn't travel is handed back to the screen as a normal tap.
// Returns true when it consumed the event.
func (a *App) edgeSwipe(t Touch) bool {
	e := &a.edge
	switch t.Kind {
	case TouchDown:
		e.armed, e.active, e.near = false, false, false
		// the pen writes, right up to the edge of the page: it never works the light
		if a.modal != nil || t.Pen || t.Y < StatusBarH+statusTapSlop {
			return false
		}
		if t.X >= edgeW {
			// Beside the strip, a finger's touch still goes to the screen (it
			// may be a tap, or a hold on a word) — but if it then travels
			// straight up or down it was meant for the light: a thumb does
			// not land inside five millimetres every time.
			if lvl, ok := FrontlightPercent(); ok && !t.Pen && t.X < edgeNear {
				e.near, e.y0, e.x0, e.level0 = true, t.Y, t.X, lvl
			}
			return false
		}
		lvl, ok := FrontlightPercent()
		if !ok {
			return false
		}
		e.armed, e.y0, e.level0, e.down = true, t.Y, lvl, t
		return true
	case TouchMove:
		if e.near {
			dx, dy := abs(t.X-e.x0), abs(t.Y-e.y0)
			switch {
			case a.selecting != nil && a.selecting(): // a held finger is dragging out a highlight
				e.near = false
			case dx > 50 && dx*2 > dy: // going sideways: a page swipe
				e.near = false
			case dy >= 60 && dy > dx*5/2:
				e.near, e.armed, e.active = false, true, true
			}
			if !e.armed {
				return false
			}
		}
		if !e.armed {
			return false
		}
		if !e.active && abs(t.Y-e.y0) < 36 {
			return true
		}
		e.active = true
		lvl := clamp((e.level0+(e.y0-t.Y)/4)/5*5, 0, 100)
		if cur, _ := FrontlightPercent(); lvl != cur {
			SetFrontlight(lvl)
		}
		return true
	case TouchUp:
		e.near = false
		if !e.armed {
			return false
		}
		was := e.active
		e.armed, e.active = false, false
		if !was { // it was a tap on something near the edge: replay it
			a.dispatch(e.down)
			a.dispatch(t)
		}
		return true
	}
	return false
}

func (a *App) Dispatch(t Touch) {
	defer a.noteActivity()
	if t.Cancel { // the touch in progress was a resting hand: drop it, act on nothing
		a.touching = false
		a.edge.armed, a.edge.active, a.edge.near = false, false, false
		a.barDown = false
		var target any = a.top()
		if a.modal != nil {
			target = a.modal
		}
		if c, ok := target.(interface{ TouchCancel(a *App) }); ok {
			c.TouchCancel(a)
		}
		return
	}
	switch t.Kind {
	case TouchDown:
		a.touching = true
	case TouchUp:
		a.touching = false
	}
	if a.edgeSwipe(t) {
		return
	}
	a.dispatch(t)
}

// typer is a modal that takes typed text from an external keyboard.
type typer interface {
	Type(a *App, text, key string)
}

// TypeKey delivers one key press from an external keyboard: into the open
// text editor if there is one; otherwise the arrow and page keys (and space)
// turn pages, and Esc closes whatever is open.
func (a *App) TypeKey(text, key string) {
	if t, ok := a.modal.(typer); ok {
		t.Type(a, text, key)
		return
	}
	if a.modal != nil {
		if key == "esc" {
			a.CloseModal()
		}
		return
	}
	code := 0
	switch {
	case key == "right" || key == "down" || key == "pagedown" || text == " " || key == "enter":
		code = 194
	case key == "left" || key == "up" || key == "pageup" || key == "backspace":
		code = 193
	}
	if code != 0 {
		a.DispatchKey(KeyEvent{Code: code, Press: true})
		a.DispatchKey(KeyEvent{Code: code, Press: false})
	}
}

// topTapper lets a screen claim taps along the top edge (the reader hides
// the status bar and uses that tap to bring it back).
type topTapper interface {
	TopTap(a *App, t Touch) bool
	immersive() bool
}

// immersive: the top screen is hiding the status bar right now.
func (a *App) immersive() bool {
	tt, ok := a.top().(topTapper)
	return ok && tt.immersive()
}

func (a *App) dispatch(t Touch) {
	if a.instantTabTap(t) { // the ribbon on the right edge
		return
	}
	if a.modal == nil && t.Kind == TouchUp {
		if tt, ok := a.top().(topTapper); ok && tt.TopTap(a, t) {
			return
		}
	}
	if a.modal == nil && t.Kind == TouchUp && HandleStatusBarTap(a, t) {
		return
	}
	if a.modalBarTouch(t) {
		return
	}
	if a.modal != nil {
		a.modal.Touch(a, t)
	} else if s := a.top(); s != nil {
		s.Touch(a, t)
	}
}

func (a *App) Run() {
	a.Render(RefreshFull)
	a.RunNoInitialRender()
}

// RunNoInitialRender is Run for callers that already painted the first screen.
func (a *App) RunNoInitialRender() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for !a.Quit {
		select {
		case t, ok := <-a.Touches:
			if !ok {
				return
			}
			a.Dispatch(t)
		case e := <-a.Keys:
			a.DispatchKey(e)
		case <-tick.C:
			// Keep the status bar clock/battery fresh without disturbing
			// whatever the user is doing.
			if a.modal == nil && a.top() != nil {
				a.top().Render(a)
				a.drawInstantTab()
				a.D.Refresh(image.Rect(0, 0, a.W, StatusBarH), RefreshAuto)
			}
		}
	}
	log.Printf("app: quit requested")
}
