package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Rotation. The canvas can be turned in quarter-turns from upright; the whole
// app re-lays out for the new shape. With auto-rotate on it follows how the
// device is held; locked, it stays as it is (reading lying down).
var (
	rotatePath  string
	AutoRotate  = true
	pendingTurn = -1 // a turn waiting for a quiet moment to be applied
	lastPose    = -1 // the last orientation the accelerometer reported
)

type rotateState struct {
	Turn int  `json:"turn"`
	Auto bool `json:"auto"`
}

// LoadRotation reads the saved orientation and returns the turn to start in.
func LoadRotation(dataDir string) int {
	rotatePath = filepath.Join(dataDir, "rotation.json")
	st := rotateState{Auto: true}
	if data, err := os.ReadFile(rotatePath); err == nil {
		json.Unmarshal(data, &st)
	}
	AutoRotate = st.Auto
	return ((st.Turn % 4) + 4) % 4
}

func saveRotation(a *App) {
	if rotatePath == "" {
		return
	}
	data, _ := json.Marshal(rotateState{Turn: a.D.Turn(), Auto: AutoRotate})
	os.WriteFile(rotatePath, data, 0644)
}

// SetTurn rotates the app: new canvas, every layout rebuilt, full repaint.
func (a *App) SetTurn(k int) {
	k = ((k % 4) + 4) % 4
	if k == a.D.Turn() {
		return
	}
	a.D.SetTurn(k)
	b := a.D.Bounds()
	a.W, a.H = b.Dx(), b.Dy()
	a.shapeChanged()
	log.Printf("rotate: turn %d, %dx%d", k, a.W, a.H)
	if a.OnLayoutChange != nil {
		a.OnLayoutChange()
	}
	// A panel laid out for the old shape is rebuilt for the new one if it
	// can be (the control centre and the sheets it opens); anything else
	// (a keyboard mid-word, a pen pad) is closed.
	if rm, ok := a.modal.(reshaper); ok {
		a.modal = rm.Reshape(a)
	} else {
		a.modal = nil
	}
	a.Render(RefreshFull)
	saveRotation(a)
}

// reshaper is a modal that can follow a rotation: Reshape returns it laid
// out for the new canvas (a.W, a.H already updated), or nil to close it.
type reshaper interface{ Reshape(a *App) Modal }

// rotationWaits: a modal that cannot follow a rotation holds it back until
// it closes, so typing or drawing in one is never torn away.
func rotationWaits(m Modal) bool {
	if m == nil {
		return false
	}
	_, ok := m.(reshaper)
	return !ok
}

// shapeChanged adjusts whatever depends on the canvas being tall or wide.
func (a *App) shapeChanged() {
	per := max((contentRect(a).Dy()-qHeadH)/qRowH, 3) // list rows that fit this shape
	if per != indexPerPage {
		indexPerPage = per
		rebuildIndex(a.Store)
	}
}

// Orient: the device is now being held this way up.
func (a *App) Orient(k int) {
	lastPose = k
	if paperLandscape && k%2 == 0 {
		return // reading on paper stays on its side (paper.go)
	}
	if AutoRotate {
		pendingTurn = k
	}
}

// SetAutoRotate switches following the device on or off. Turning it on
// catches up with however the device is held right now.
func (a *App) SetAutoRotate(on bool) {
	AutoRotate = on
	pendingTurn = -1
	if on && lastPose >= 0 {
		pendingTurn = lastPose
	}
	saveRotation(a)
}

// rotateTick applies a waiting turn once nothing is in the way: no finger
// or pen down, and no panel open that cannot re-lay itself out.
func (a *App) rotateTick() {
	if pendingTurn < 0 || rotationWaits(a.modal) || a.touching {
		return
	}
	k := pendingTurn
	pendingTurn = -1
	a.SetTurn(k)
}

// buttonsFlipped: the page buttons sit on the device's right edge. Turned
// upside down, or with that edge at the bottom, the button that was "back"
// is now the lower / right-hand one, so the two swap.
func buttonsFlipped(turn int) bool { return turn == 2 || turn == 3 }

// wallNow is the time without its monotonic reading, so that differences
// count time the device spent dozing or asleep (the monotonic clock stops).
func wallNow() time.Time { return time.Now().Round(0) }
