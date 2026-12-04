package main

import (
	"image"
	"strings"
	"time"
	"unicode"
)

// Keys is the one keyboard of the system: a compact block of keys that any
// screen can dock at its bottom edge. It owns no text — it tells its host
// what was typed and the host says what part of the screen it redrew, so
// that a keystroke is still exactly one e-ink update.
//
// Tap a key, or drag across the letters of a word (swipe.go). After a swipe
// the strip above the keys offers the alternatives; a tap swaps the word,
// and del straight away takes the whole word back.
type Keys struct {
	Rect image.Rectangle

	// OnText inserts text; OnKey handles "bksp", "enter" and "mic". Both
	// return the area the host redrew (it is refreshed with the key).
	OnText func(s string) image.Rectangle
	OnKey  func(code string) image.Rectangle
	// OnSwap replaces the last n characters with s (a swipe alternative, or
	// "" when del takes a swiped word back).
	OnSwap func(n int, s string) image.Rectangle
	// NeedSpace says whether a word arriving now needs a space before it.
	NeedSpace func() bool
	// AutoCap says whether the next letter starts a sentence (nil = never:
	// passwords and the like).
	AutoCap func() bool
	// Tail is the text before the cursor (nil = no double-space period).
	Tail func() string

	ShowMic bool
	MicLive bool   // the mic key is drawn filled
	Enter   string // label of the enter key ("return", "DONE")

	keys     []*kbKey
	ctl      []keyCtl // size and side controls
	caps     bool
	layer    int // 0 letters, 1 and 2 symbols
	sugg     []string
	suggR    []image.Rectangle
	lastWord string // what the last swipe inserted (with its spaces)
	lead     string // the space put before it, if any

	down    *kbKey
	path    [][2]int
	travel  int
	swiping bool
	flushed time.Time
	spaceAt time.Time // the last space tap, for the double-space period
	dirty   image.Rectangle
}

// keyCtl is a control that belongs to the keyboard itself, not to typing.
type keyCtl struct {
	R     image.Rectangle
	Label string
	Code  string // "size" | "side"
}

const (
	keyH     = 84
	keyPad   = 6
	keyStrip = 54 // suggestions above the keys
)

// KeysHeight is how tall the block is.
func KeysHeight() int { return keyStrip + 4*(keyH+keyPad) + keyPad }

func NewKeys(a *App) *Keys {
	k := &Keys{Enter: "return", ShowMic: Mic != nil && Mic.Available()}
	k.Place(a, a.H-KeysHeight())
	return k
}

// Place puts the block with its top edge at y.
func (k *Keys) Place(a *App, y int) {
	k.Rect = image.Rect(0, y, a.W, y+KeysHeight())
	k.layout(a)
}

var keyLayers = [3][3]string{
	{"qwertyuiop", "asdfghjkl", "zxcvbnm"},
	{"1234567890", "!@#$%^&*()", "-_=+;:'\"/?"},
	{"[]{}\\|<>~`", ".,€£¥§°…", "•–—«»"},
}

// span is the part of the block's width the keys take: all of it, or half
// of it against one side (Dev.KeysSmall) — a keyboard one thumb can swipe
// across without stretching.
func (k *Keys) span(a *App) (x0, w int) {
	if !Dev.KeysSmall {
		return 0, a.W
	}
	w = a.W / 2
	if Dev.KeysLeft {
		return 0, w
	}
	return a.W - w, w
}

func (k *Keys) layout(a *App) {
	k.keys = nil
	x0, w := k.span(a)
	kw := (w - keyPad*11) / 10
	y := k.Rect.Min.Y + keyStrip
	// the size controls: at the end of the strip, or, at half width, large in
	// the empty half
	k.ctl = k.ctl[:0]
	if Dev.KeysSmall {
		cx := a.W - w + 60 // the empty half starts here when the keys are on the left
		if !Dev.KeysLeft {
			cx = 60
		}
		cy := k.Rect.Min.Y + keyStrip + keyH
		side := "keys to the left"
		if Dev.KeysLeft {
			side = "keys to the right"
		}
		k.ctl = append(k.ctl,
			keyCtl{image.Rect(cx, cy, cx+w-120, cy+keyH), side, "side"},
			keyCtl{image.Rect(cx, cy+keyH+2*keyPad, cx+w-120, cy+2*keyH+2*keyPad), "full-width keys", "size"})
	} else {
		k.ctl = append(k.ctl, keyCtl{image.Rect(a.W-150, k.Rect.Min.Y+6, a.W-14, k.Rect.Min.Y+keyStrip-4), "small", "size"})
	}
	for _, row := range keyLayers[k.layer] {
		r := []rune(row)
		x := x0 + (w-(kw+keyPad)*len(r)+keyPad)/2
		for _, ch := range r {
			k.keys = append(k.keys, &kbKey{R: image.Rect(x, y, x+kw, y+keyH), Label: string(ch), Code: string(ch)})
			x += kw + keyPad
		}
		y += keyH + keyPad
	}
	shift, sym := "aA", "123"
	if k.layer > 0 {
		shift, sym = "more", "abc"
	}
	type bk struct {
		label, code string
		units       int
	}
	bottom := []bk{{shift, "shift", 3}, {sym, "sym", 3}}
	if k.ShowMic {
		bottom = append(bottom, bk{"mic", "mic", 3})
	}
	bottom = append(bottom, bk{"space", "space", 6}, bk{",", ",", 2}, bk{".", ".", 2}, bk{"del", "bksp", 3}, bk{k.Enter, "enter", 4})
	units := 0
	for _, b := range bottom {
		units += b.units
	}
	x := x0 + keyPad
	avail := w - keyPad*(len(bottom)+1)
	for i, b := range bottom {
		bw := avail * b.units / units
		if i == len(bottom)-1 {
			bw = x0 + w - keyPad - x
		}
		k.keys = append(k.keys, &kbKey{R: image.Rect(x, y, x+bw, y+keyH), Label: b.label, Code: b.code})
		x += bw + keyPad
	}
}

func (k *Keys) Render(a *App) {
	c := a.D.Canvas()
	FillRect(c, k.Rect, 255)
	HLine(c, 0, a.W, k.Rect.Min.Y, 2, 0)
	// suggestions
	k.suggR = k.suggR[:0]
	x0, _ := k.span(a)
	for _, ct := range k.ctl {
		StrokeRect(c, ct.R, 1, 120)
		DrawStringTop(c, Small, ct.Label, ct.R.Min.X+(ct.R.Dx()-Measure(Small, ct.Label))/2, ct.R.Min.Y+(ct.R.Dy()-Small.Line)/2, 60)
	}
	x := x0 + 30
	for i, s := range k.sugg {
		f := Small
		if i == 0 {
			f = Bold
		}
		w := Measure(f, s)
		DrawStringTop(c, f, s, x, k.Rect.Min.Y+10, 0)
		k.suggR = append(k.suggR, image.Rect(x-16, k.Rect.Min.Y, x+w+16, k.Rect.Min.Y+keyStrip))
		x += w + 44
	}
	for _, key := range k.keys {
		lbl := key.Label
		if k.caps && len(key.Code) == 1 {
			lbl = strings.ToUpper(lbl)
		}
		g := uint8(0)
		if key.Code == "mic" && k.MicLive {
			FillRect(c, key.R, 0)
			g = 255
		} else {
			StrokeRect(c, key.R, 1, 0)
		}
		f := Key
		if len([]rune(lbl)) > 1 {
			f = Small
		}
		DrawString(c, f, lbl, key.R.Min.X+(key.R.Dx()-Measure(f, lbl))/2, key.R.Min.Y+(key.R.Dy()+f.Asc)/2-4, g)
	}
}

func (k *Keys) keyAt(pt image.Point) *kbKey {
	for _, key := range k.keys {
		if pt.In(key.R.Inset(-keyPad / 2)) {
			return key
		}
	}
	return nil
}

func (k *Keys) centres() (map[byte]fpt, float64) {
	m := map[byte]fpt{}
	w := 0.0
	for _, key := range k.keys {
		if len(key.Code) == 1 && key.Code[0] >= 'a' && key.Code[0] <= 'z' {
			m[key.Code[0]] = fpt{float64(key.R.Min.X+key.R.Max.X) / 2, float64(key.R.Min.Y+key.R.Max.Y) / 2}
			w = float64(key.R.Dx() + keyPad)
		}
	}
	return m, w
}

// Touch handles a touch inside the block. It reports whether it used it.
func (k *Keys) Touch(a *App, t Touch) bool {
	pt := image.Pt(t.X, t.Y)
	c := a.D.Canvas()
	switch t.Kind {
	case TouchDown:
		if !pt.In(k.Rect) {
			return false
		}
		for _, ct := range k.ctl { // the keyboard's own size and side
			if pt.In(ct.R) {
				if ct.Code == "size" {
					Dev.KeysSmall = !Dev.KeysSmall
				} else {
					Dev.KeysLeft = !Dev.KeysLeft
				}
				saveDeviceSettings()
				k.sugg, k.lastWord = nil, ""
				k.layout(a)
				k.Render(a)
				a.D.Refresh(k.Rect, RefreshAuto)
				k.path = nil
				return true
			}
		}
		for i, r := range k.suggR { // an alternative for the word just swiped
			if pt.In(r) && i < len(k.sugg) && k.OnSwap != nil && k.lastWord != "" {
				word := k.lead + k.sugg[i] + " "
				dirty := k.OnSwap(len([]rune(k.lastWord)), word)
				k.lastWord = word
				k.sugg[0], k.sugg[i] = k.sugg[i], k.sugg[0]
				k.Render(a)
				a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
				return true
			}
		}
		k.down = k.keyAt(pt)
		k.path = [][2]int{{t.X, t.Y}}
		k.travel, k.swiping = 0, false
		k.dirty = image.Rectangle{}
		if k.down != nil { // the key answers at once, whatever this turns into
			InvertRect(c, k.down.R)
			a.D.Refresh(k.down.R, RefreshPen)
			InvertRect(c, k.down.R)
		}
		return true
	case TouchMove:
		if k.down == nil {
			return k.path != nil
		}
		last := k.path[len(k.path)-1]
		dx, dy := t.X-last[0], t.Y-last[1]
		if dx*dx+dy*dy < 36 {
			return true
		}
		k.travel += abs(dx) + abs(dy)
		k.path = append(k.path, [2]int{t.X, t.Y})
		letter := len(k.down.Code) == 1 && k.layer == 0
		if letter && k.travel > k.down.R.Dx()*3/4 {
			k.swiping = true
		}
		if k.swiping { // the trail, drawn like ink
			Line(c, last[0], last[1], t.X, t.Y, 4, 0)
			k.dirty = k.dirty.Union(image.Rect(min(last[0], t.X)-4, min(last[1], t.Y)-4, max(last[0], t.X)+4, max(last[1], t.Y)+4))
			if time.Since(k.flushed) > 70*time.Millisecond {
				a.D.Refresh(k.dirty.Intersect(a.D.Bounds()), RefreshPen)
				k.dirty = image.Rectangle{}
				k.flushed = time.Now()
			}
		}
		return true
	case TouchUp:
		if k.path == nil {
			return false
		}
		down, path, swiping := k.down, k.path, k.swiping
		k.down, k.path, k.swiping = nil, nil, false
		if down == nil {
			return true
		}
		if swiping {
			cen, kw := k.centres()
			words := swipeDecode(path, cen, kw)
			dirty := image.Rectangle{}
			if len(words) > 0 && k.OnText != nil {
				if k.caps || (k.AutoCap != nil && k.AutoCap()) {
					for i, w := range words {
						words[i] = strings.ToUpper(w[:1]) + w[1:]
					}
					k.caps = false
				}
				w := words[0]
				k.lead = ""
				if k.NeedSpace != nil && k.NeedSpace() {
					k.lead = " "
				}
				k.lastWord = k.lead + w + " "
				k.sugg = words
				dirty = k.OnText(k.lastWord)
			} else {
				k.sugg, k.lastWord = nil, ""
			}
			k.Render(a) // wipes the trail
			a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
			return true
		}
		k.tap(a, down)
		return true
	}
	return false
}

// Cancel drops a touch in progress (a resting hand): no key, no word.
func (k *Keys) Cancel(a *App) {
	swiped, down := k.swiping, k.down
	k.down, k.path, k.swiping = nil, nil, false
	switch {
	case swiped: // wipe the trail it drew
		k.Render(a)
		a.D.Refresh(k.Rect, RefreshFast)
	case down != nil: // the key was shown pressed
		a.D.Refresh(down.R, RefreshFast)
	}
}

// tap acts on one key press.
func (k *Keys) tap(a *App, key *kbKey) {
	hadSugg := len(k.sugg) > 0
	swiped := k.lastWord // the word a swipe just put in, if nothing has happened since
	k.sugg, k.lastWord = nil, ""
	if key.Code != "space" {
		k.spaceAt = time.Time{}
	}
	redraw := func() {
		k.layout(a)
		k.Render(a)
		a.D.Refresh(k.Rect, RefreshFast)
	}
	dirty := image.Rectangle{}
	switch key.Code {
	case "shift":
		if k.layer > 0 {
			k.layer = 3 - k.layer // the other symbols page
		} else {
			k.caps = !k.caps
		}
		redraw()
		return
	case "sym":
		if k.layer == 0 {
			k.layer = 1
		} else {
			k.layer = 0
		}
		redraw()
		return
	case "space":
		now := time.Now()
		tail := ""
		if k.Tail != nil {
			tail = k.Tail()
		}
		double := !k.spaceAt.IsZero() && now.Sub(k.spaceAt) < 700*time.Millisecond
		k.spaceAt = now
		switch {
		case double && k.OnSwap != nil && sentenceEnd(tail):
			// two spaces: a full stop and a new sentence, as on iOS
			dirty = k.OnSwap(1, ". ")
			k.spaceAt = time.Time{}
		case swiped != "" && strings.HasSuffix(tail, " "):
			// a swiped word already brought its space
		case k.OnText != nil:
			dirty = k.OnText(" ")
		}
		if k.layer > 0 { // after a symbol, back to the letters
			k.layer = 0
			k.layout(a)
			k.Render(a)
			a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
			return
		}
		if hadSugg {
			k.Render(a)
			a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
			return
		}
		if !dirty.Empty() {
			a.D.Refresh(dirty, RefreshPen)
		}
		return
	case "bksp", "enter", "mic":
		if key.Code == "bksp" && swiped != "" && k.OnSwap != nil {
			// straight after a swipe, del takes the whole word back (and
			// the spaces that came with it), as undo would
			dirty = k.OnSwap(len([]rune(swiped)), "")
		} else if k.OnKey != nil {
			dirty = k.OnKey(key.Code)
		}
	default:
		ch := key.Code
		if k.caps || (k.layer == 0 && k.AutoCap != nil && k.AutoCap()) {
			ch = strings.ToUpper(ch)
		}
		if k.OnText != nil {
			dirty = k.OnText(ch)
		}
		if k.layer > 0 && strings.Contains(",.!?;:')\"/", key.Code) { // punctuation done: back to the letters
			k.layer = 0
			k.layout(a)
			k.Render(a)
			a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
			return
		}
		if k.caps && k.layer == 0 { // shift is for one letter
			k.caps = false
			k.Render(a)
			a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
			return
		}
	}
	if hadSugg {
		k.Render(a)
		a.D.Refresh(k.Rect.Union(dirty), RefreshFast)
		return
	}
	if !dirty.Empty() {
		a.D.Refresh(dirty, RefreshPen)
	}
}

// ---------------------------------------------------------------- dictation

// dictation is the mic key's state, shared by every screen that has one:
// 0 idle, 1 the microphone is coming up, 2 listening, 3 waiting for words.
type dictation struct {
	phase   int
	status  string
	partial string // the server's rough text so far, while still speaking
}

// tap starts a dictation, finishes one, or calls one off while the
// microphone is still coming up. changed runs whenever phase or status
// moves; text delivers the words.
func (d *dictation) tap(a *App, changed func(), text func(string)) {
	if Mic == nil {
		return
	}
	set := func(phase int, status string) {
		d.phase, d.status = phase, status
		changed()
	}
	switch d.phase {
	case 0:
		d.partial = ""
		set(1, micStatus("starting"))
		Mic.Start(a, func(s string) {
			if rough, ok := strings.CutPrefix(s, "partial "); ok {
				if (d.phase == 2 || d.phase == 3) && rough != d.partial {
					d.partial = rough
					changed()
				}
				return
			}
			if d.phase != 1 && d.phase != 2 {
				return // called off, or already finishing
			}
			phase := 1
			if strings.HasPrefix(s, "listening") {
				phase = 2
			}
			if strings.HasPrefix(s, "error") {
				Mic.Cancel()
				phase = 0
			}
			set(phase, micStatus(s))
		})
	case 1:
		Mic.Cancel()
		set(0, "")
	case 2:
		set(3, "Transcribing…")
		Mic.Stop(a, func(words string, err error) {
			switch {
			case err != nil:
				set(0, "Mic: "+shortErr(err))
			case words == "":
				set(0, "Mic: heard nothing")
			default:
				d.phase, d.status, d.partial = 0, "", ""
				text(words)
			}
		})
	}
}

// end calls off any dictation when its screen goes away.
func (d *dictation) end() {
	if d.phase != 0 && Mic != nil {
		Mic.Cancel()
	}
	d.phase, d.status, d.partial = 0, "", ""
}

// sentenceEnd: tail is a word and its space, so a second space may turn the
// space into ". " (not after punctuation, and not on an empty field).
func sentenceEnd(tail string) bool {
	r := []rune(tail)
	if len(r) < 2 || r[len(r)-1] != ' ' {
		return false
	}
	c := r[len(r)-2]
	return unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune(")\"'", c)
}
