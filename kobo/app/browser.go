package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"log"
	"strings"
	"time"
)

// The web browser (LINK-03). The page is rendered by a real Chromium on the
// server (browser_daemon.py) and sent here as a picture in the 16 greys the
// panel shows; a tap on it is a click there, typing goes to the field that
// has the focus, the page buttons and a swipe scroll a screen at a time. So a
// site's search, its forms and its scripts work as they do on a phone. A
// download (an EPUB, a PDF, a Kindle file…) is not saved: it is offered, and
// "Add to library" hands the file to the library, where it becomes a book.

// browserState is what the server answers to every call.
type browserState struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	CanBack bool   `json:"can_back"`
	Focus   *struct {
		Value string `json:"value"`
		Type  string `json:"type"`
		Label string `json:"label"`
	} `json:"focus"`
	Offer *struct {
		URL      string `json:"url"`
		Filename string `json:"filename"`
		Format   string `json:"format"`
		Readable bool   `json:"readable"`
		Why      string `json:"why"`
	} `json:"offer"`
	Scroll *struct {
		Y   int `json:"y"`
		Max int `json:"max"`
	} `json:"scroll"`
	PNG   string `json:"png"`
	Error string `json:"error"`
}

// browseCall and browseAdd are the server calls; tests replace them.
var browseCall = func(action string, body map[string]any) (browserState, error) {
	var st browserState
	err := Sync.do("POST", "/api/kobo/browse/"+action, body, &st)
	return st, err
}

var browseAdd = func() (webSaved, error) {
	var out webSaved
	err := Sync.do("POST", "/api/kobo/browse-add", map[string]any{}, &out)
	return out, err
}

const browserBarH = 96

type Browser struct {
	st      browserState
	img     image.Image
	busy    bool
	note    string // what it is doing, in the bar while busy
	offered string // the offer already shown, so it is shown once
	btns    []*Button
	addr    image.Rectangle
	downAt  image.Point
	downOK  bool
	down    map[int]time.Time
}

// openBrowser shows the browser at an address.
func openBrowser(a *App, u string) {
	if !Sync.Enabled() {
		Toast(a, "No server set up to browse with")
		return
	}
	b := &Browser{down: map[int]time.Time{}}
	b.st.URL = u
	a.Push(b)
	b.call(a, "open", map[string]any{"url": u}, "Opening "+shortURL(u)+"…")
}

// view is where the page is drawn, and the size the server renders it at.
func (b *Browser) view(a *App) image.Rectangle {
	return image.Rect(0, StatusBarH+browserBarH, a.W, a.H)
}

func (b *Browser) call(a *App, action string, body map[string]any, note string) {
	if b.busy {
		return
	}
	v := b.view(a)
	if body == nil {
		body = map[string]any{}
	}
	body["w"], body["h"] = v.Dx(), v.Dy()
	b.busy, b.note = true, note
	b.drawBar(a)
	a.D.Refresh(image.Rect(0, StatusBarH, a.W, StatusBarH+browserBarH), RefreshAuto)
	wifiTouch()
	go func() {
		if !WifiUp() {
			wifiRaise()
			a.Async <- wifiTouch
		}
		st, err := browseCall(action, body)
		var img image.Image
		if err == nil && st.PNG != "" {
			if raw, e := base64.StdEncoding.DecodeString(st.PNG); e == nil {
				img, _ = png.Decode(bytes.NewReader(raw))
			}
		}
		a.Async <- func() {
			wifiTouch()
			b.busy, b.note = false, ""
			if a.top() != Screen(b) {
				return
			}
			if err != nil {
				log.Printf("browser: %s: %v", action, err)
				a.Render(RefreshAuto)
				Toast(a, "Couldn't reach the page: "+fitText(Small, shortErr(err), 700))
				return
			}
			moved := st.URL != b.st.URL
			b.st = st
			st.PNG = ""
			if img != nil {
				b.img = img
			}
			mode := RefreshAuto
			if moved || action == "scroll" {
				mode = RefreshFull // a new page, or a screen's worth moved: flash the ghosts away
			}
			a.Render(mode)
			if st.Error != "" {
				Toast(a, fitText(Body, st.Error, a.W-120))
			}
			b.afterState(a, action)
		}
	}()
}

// afterState opens what the page asks for: the keyboard for a field that
// took the focus, or the offer of a download.
func (b *Browser) afterState(a *App, action string) {
	if o := b.st.Offer; o != nil && o.URL != b.offered {
		b.offered = o.URL
		b.showOffer(a)
		return
	}
	if f := b.st.Focus; f != nil && action == "tap" {
		title := "Type"
		if f.Label != "" {
			title = f.Label
		}
		k := NewKeyboard(a, fitText(Body, title, a.W-300), func(text string) {
			if text == "" && f.Value == "" {
				return
			}
			b.call(a, "type", map[string]any{"text": text, "submit": true}, "Sending…")
		})
		k.Text = f.Value
		a.ShowModal(k)
	}
}

func (b *Browser) showOffer(a *App) {
	o := b.st.Offer
	if o == nil {
		return
	}
	name := o.Filename
	if name == "" {
		name = shortURL(o.URL)
	}
	sub := []string{formatName(o.Format)}
	if h := hostOf(o.URL); h != "" {
		sub = append(sub, h)
	}
	var items []sheetItem
	if o.Readable {
		items = append(items, sheetItem{Label: "Add to library", Sub: strings.Join(sub, "  ·  "), OnTap: func() { b.add(a) }})
	} else {
		why := o.Why
		if why == "" {
			why = "the library doesn't read this kind of file"
		}
		items = append(items, sheetItem{Label: "Can't be read here", Sub: why})
	}
	items = append(items, sheetItem{Label: "Not now", Sub: "it stays offered in the bar", OnTap: func() { a.CloseModal() }})
	a.ShowModal(NewListSheet(a, fitText(Body, name, a.W-200), items))
}

func (b *Browser) add(a *App) {
	a.modal = nil
	a.Render(RefreshAuto)
	Toast(a, "Adding it to your library…")
	b.busy, b.note = true, "Adding to your library…"
	go func() {
		out, err := browseAdd()
		if err != nil {
			log.Printf("browser: add: %v", err)
		}
		a.Async <- func() {
			b.busy, b.note = false, ""
			if err == nil {
				b.st.Offer, b.offered = nil, ""
			}
			if a.top() == Screen(b) {
				a.Render(RefreshAuto)
			}
			Toast(a, savedText(out, err, true))
			if err == nil && out.Duplicate == "" && out.Status != "working" {
				a.StartSync(false)
			}
		}
	}()
}

// ------------------------------------------------------------ drawing

func (b *Browser) Render(a *App) {
	c := a.D.Canvas()
	DrawStatusBar(a)
	v := b.view(a)
	if b.img != nil {
		r := b.img.Bounds()
		draw.Draw(c, image.Rect(v.Min.X, v.Min.Y, v.Min.X+min(r.Dx(), v.Dx()), v.Min.Y+min(r.Dy(), v.Dy())), b.img, r.Min, draw.Src)
	} else {
		DrawStringTop(c, Body, "Fetching the page…", 40, v.Min.Y+40, 90)
	}
	b.drawBar(a)
}

// drawBar: back, the address (tap to type another), Add when a download is
// offered, close. A hairline under it, like a ruled notebook's header.
func (b *Browser) drawBar(a *App) {
	c := a.D.Canvas()
	bar := image.Rect(0, StatusBarH, a.W, StatusBarH+browserBarH)
	FillRect(c, bar, 255)
	y0, y1 := bar.Min.Y+12, bar.Max.Y-14
	b.btns = nil
	back := &Button{R: image.Rect(16, y0, 146, y1), Label: "‹ back", OnTap: func() {
		if b.st.CanBack {
			b.call(a, "back", nil, "Going back…")
		} else {
			a.Pop()
		}
	}}
	close := &Button{R: image.Rect(a.W-136, y0, a.W-16, y1), Label: "close", OnTap: func() { a.Pop() }}
	right := close.R.Min.X - 12
	b.btns = append(b.btns, back, close)
	if o := b.st.Offer; o != nil {
		add := &Button{R: image.Rect(right-170, y0, right, y1), Label: "Add book", Bold: true, Fill: true, OnTap: func() { b.showOffer(a) }}
		b.btns = append(b.btns, add)
		right = add.R.Min.X - 12
	}
	b.addr = image.Rect(back.R.Max.X+12, y0, right, y1)
	for _, bt := range b.btns {
		bt.Draw(c)
	}
	StrokeRect(c, b.addr, 2, 0)
	text := shortURL(b.st.URL)
	if b.note != "" {
		text = b.note
	} else if b.st.Title != "" {
		text = b.st.Title + "  ·  " + hostOf(b.st.URL)
	}
	DrawStringTop(c, Small, fitText(Small, text, b.addr.Dx()-32), b.addr.Min.X+16, b.addr.Min.Y+(b.addr.Dy()-Small.Line)/2, 0)
	if s := b.st.Scroll; s != nil && s.Max > 0 {
		// how far down the page: a short rule along the bar's foot
		w := a.W * min(s.Y, s.Max) / s.Max
		FillRect(c, image.Rect(0, bar.Max.Y-4, w, bar.Max.Y-1), 0)
	}
	FillRect(c, image.Rect(0, bar.Max.Y-1, a.W, bar.Max.Y), 0)
}

// ------------------------------------------------------------ input

func (b *Browser) Touch(a *App, t Touch) {
	pt := image.Pt(t.X, t.Y)
	switch t.Kind {
	case TouchDown:
		b.downAt, b.downOK = pt, true
	case TouchMove:
	case TouchUp:
		if !b.downOK || t.Cancel {
			return
		}
		b.downOK = false
		dx, dy := pt.X-b.downAt.X, pt.Y-b.downAt.Y
		v := b.view(a)
		if abs(dy) > 120 && abs(dy) > 2*abs(dx) && b.downAt.In(v) { // a swipe: a screen up or down
			pages := 1
			if dy > 0 {
				pages = -1
			}
			b.call(a, "scroll", map[string]any{"pages": pages}, "Scrolling…")
			return
		}
		if abs(dx)+abs(dy) > 40 {
			return
		}
		for _, bt := range b.btns {
			if pt.In(bt.R) {
				bt.OnTap()
				return
			}
		}
		if pt.In(b.addr) {
			b.typeAddress(a)
			return
		}
		if pt.In(v) && !b.busy {
			b.call(a, "tap", map[string]any{"x": pt.X - v.Min.X, "y": pt.Y - v.Min.Y}, "Loading…")
		}
	}
}

func (b *Browser) typeAddress(a *App) {
	k := NewKeyboard(a, "Web address", func(s string) {
		if s == "" {
			return
		}
		u := typedAddress(s)
		if u == "" {
			Toast(a, "That isn't an address: type one like gutenberg.org")
			return
		}
		rememberAddress(u)
		b.call(a, "open", map[string]any{"url": u}, "Opening "+shortURL(u)+"…")
	})
	k.Text = b.st.URL
	a.ShowModal(k)
}

// Key: the page buttons scroll a screen; held, they go back a page.
func (b *Browser) Key(a *App, e KeyEvent) {
	prev := e.Code == 193 || e.Code == 104
	next := e.Code == 194 || e.Code == 109
	if BtnSwap != buttonsFlipped(a.D.Turn()) {
		prev, next = next, prev
	}
	if !prev && !next {
		return
	}
	if e.Press {
		b.down[e.Code] = wallNow()
		return
	}
	at, ok := b.down[e.Code]
	if !ok {
		return
	}
	delete(b.down, e.Code)
	if time.Since(at) >= longPress {
		if b.st.CanBack {
			b.call(a, "back", nil, "Going back…")
		} else {
			a.Pop()
		}
		return
	}
	pages := 1
	if prev {
		pages = -1
	}
	b.call(a, "scroll", map[string]any{"pages": pages}, fmt.Sprintf("Scrolling…"))
}
