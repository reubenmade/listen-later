//go:build !sim

package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// devMic drives the Bluetooth microphone through a helper process
// (experiments/btmic: micd.sh -> hfmic --serve) and Kobo's Bluetooth voice
// driver (btcvsd.ko, /dev/btcvsd).
//
//	helper stdin   listen | idle | quit
//	helper stdout  STATE starting | searching | connected | listening … |
//	               lost … | error … | bye
//
// The helper keeps the radio and the service connection; the audio link is
// only open while listening. After a dictation it is kept warm for a few
// minutes — the next one starts in well under a second — then shut down,
// and Bluetooth with it if this is what turned it on.
type devMic struct {
	dir string

	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	state    string
	onState  func(string) // posts to the UI thread; nil when nobody is watching
	want     bool         // the owner asked to listen
	cap      *micCapture
	btWasOff bool
	warm     *time.Timer
}

const (
	micDev      = "/dev/btcvsd"
	micWarmFor  = 5 * time.Minute
	micChunkGap = 1500 * time.Millisecond
)

// micClient: transcription can take longer than a sync request is allowed.
var micClient = &http.Client{Timeout: 150 * time.Second}

func initMic(base string) {
	Mic = &devMic{dir: filepath.Join(base, "btmic")}
}

func (m *devMic) Available() bool {
	if !Sync.Enabled() {
		return false
	}
	for _, f := range []string{"micd.sh", "hfmic", "libhfag.so", "btcvsd.ko"} {
		if _, err := os.Stat(filepath.Join(m.dir, f)); err != nil {
			return false
		}
	}
	return true
}

func (m *devMic) Start(a *App, state func(string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.warm != nil {
		m.warm.Stop()
		m.warm = nil
	}
	m.want = true
	m.onState = func(s string) { a.Async <- func() { state(s) } }
	// The words go to the server: the radio has to be up by the time the
	// first chunk is ready. It comes up alongside Bluetooth.
	wifiTouch()
	if !WifiUp() {
		wifiSet(a, true, nil)
	}
	if m.cmd == nil {
		if err := m.spawn(); err != nil {
			log.Printf("mic: helper: %v", err)
			m.onState("error can't start the microphone helper")
			return
		}
	} else if m.state != "" {
		m.onState(m.state)
	}
	m.send("listen")
}

// spawn starts the helper. Call with the lock held.
func (m *devMic) spawn() error {
	m.btWasOff = !btOn.Load()
	btOn.Store(true) // no dozing while the microphone is in use
	cmd := exec.Command("/bin/sh", filepath.Join(m.dir, "micd.sh"))
	cmd.Dir = m.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if f, err := os.Create("/tmp/micd.log"); err == nil {
		cmd.Stderr = f
		defer f.Close()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	m.cmd, m.stdin, m.state = cmd, stdin, "starting"
	log.Printf("mic: helper started (pid %d)", cmd.Process.Pid)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if s, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "STATE "); ok {
				m.helperState(s)
			}
		}
		err := cmd.Wait()
		log.Printf("mic: helper exited (%v)", err)
		m.mu.Lock()
		gone := m.cmd == cmd
		if gone {
			m.cmd, m.stdin, m.state = nil, nil, ""
		}
		wanted, on := m.want, m.onState
		m.mu.Unlock()
		if gone && wanted && on != nil {
			on("error the microphone helper stopped")
		}
	}()
	return nil
}

func (m *devMic) send(line string) {
	if m.stdin != nil {
		if _, err := io.WriteString(m.stdin, line+"\n"); err != nil {
			log.Printf("mic: helper write: %v", err)
		}
	}
}

// helperState handles one state line from the helper.
func (m *devMic) helperState(s string) {
	log.Printf("mic: %s", s)
	m.mu.Lock()
	m.state = s
	if s == "bye" { // the helper is leaving; do not wait on its pipe to learn that
		m.cmd, m.stdin, m.state = nil, nil, ""
		m.mu.Unlock()
		return
	}
	if strings.HasPrefix(s, "listening") && m.want && m.cap == nil {
		m.cap = startCapture(func(rough string) { // the server's preview, as chunks are answered
			m.mu.Lock()
			on := m.onState
			m.mu.Unlock()
			if on != nil {
				on("partial " + rough)
			}
		})
	}
	on := m.onState
	m.mu.Unlock()
	if on != nil {
		on(s)
	}
}

func (m *devMic) Stop(a *App, done func(string, error)) {
	m.mu.Lock()
	c := m.cap
	m.cap, m.want, m.onState = nil, false, nil
	m.send("idle")
	m.keepWarm()
	m.mu.Unlock()
	go func() {
		text, err := "", errors.New("the microphone never started listening")
		if c != nil {
			text, err = c.finish()
		}
		wifiTouch()
		a.Async <- func() { done(text, err) }
	}()
}

func (m *devMic) Cancel() {
	m.mu.Lock()
	c := m.cap
	m.cap, m.want, m.onState = nil, false, nil
	m.send("idle")
	m.keepWarm()
	m.mu.Unlock()
	if c != nil {
		go c.abandon()
	}
}

// keepWarm arms the shutdown for when the microphone has gone unused. Call
// with the lock held.
func (m *devMic) keepWarm() {
	if m.warm != nil {
		m.warm.Stop()
	}
	m.warm = time.AfterFunc(micWarmFor, m.shutdown)
}

func (m *devMic) shutdown() {
	m.mu.Lock()
	if m.want || m.cmd == nil {
		m.mu.Unlock()
		return
	}
	cmd, off := m.cmd, m.btWasOff
	m.send("quit")
	m.mu.Unlock()
	log.Printf("mic: idle for %s — shutting the helper down", micWarmFor)
	exited := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			m.mu.Lock()
			gone := m.cmd != cmd
			m.mu.Unlock()
			if gone {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		close(exited)
	}()
	<-exited
	m.mu.Lock()
	if m.cmd == cmd { // did not go quietly
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	again := m.want
	m.mu.Unlock()
	if off && !again && BT != nil {
		if err := BT.SetPower(false); err != nil {
			log.Printf("mic: bluetooth off: %v", err)
		}
		btOn.Store(BT.Powered())
	}
}

// ---------------------------------------------------------------- capture

// micCapture reads the voice driver and sends what it reads to the server
// as it goes, so that little is left to upload when the owner stops.
type micCapture struct {
	sid   string
	stop  chan struct{}
	done  chan struct{}
	bytes int
	err   error // the first upload failure that retries did not cure
	rough func(string)
}

func startCapture(rough func(string)) *micCapture {
	id := make([]byte, 8)
	rand.Read(id)
	c := &micCapture{sid: hex.EncodeToString(id), stop: make(chan struct{}), done: make(chan struct{}), rough: rough}
	go c.run()
	return c
}

func (c *micCapture) run() {
	defer close(c.done)
	fd, err := syscall.Open(micDev, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		c.err = fmt.Errorf("open %s: %w", micDev, err)
		log.Printf("mic: %v", c.err)
		return
	}
	chunks := make(chan []byte, 64)
	sent := make(chan struct{})
	go func() { // uploads, in order
		defer close(sent)
		seq := 0
		for data := range chunks {
			if err := c.upload(seq, data); err != nil && c.err == nil {
				c.err = err
			}
			seq++
		}
	}()
	buf := make([]byte, 32*256)
	var pending []byte
	last := time.Now()
	flush := func() {
		if len(pending) > 0 {
			chunks <- pending
			pending = nil
		}
		last = time.Now()
	}
	for running := true; running; {
		n, err := syscall.Read(fd, buf)
		switch {
		case n > 0:
			pending = append(pending, buf[:n]...)
			c.bytes += n
		case err == syscall.EAGAIN || err == syscall.EINTR || (err == nil && n == 0):
			select {
			case <-c.stop:
				running = false
			case <-time.After(20 * time.Millisecond):
			}
		default:
			log.Printf("mic: read: %v", err)
			running = false
		}
		if time.Since(last) >= micChunkGap {
			flush()
		}
	}
	syscall.Close(fd) // before the audio link goes: the driver disarms here
	flush()
	close(chunks)
	<-sent
	log.Printf("mic: captured %d bytes (session %s)", c.bytes, c.sid)
}

func (c *micCapture) post(path, ctype string, body []byte, out any) error {
	req, err := http.NewRequest("POST", strings.TrimRight(Sync.Server, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+Sync.Token)
	req.Header.Set("User-Agent", "reubenos-kobo")
	req.Header.Set("Content-Type", ctype)
	resp, err := micClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d: %.120s", resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// upload sends one chunk, waiting out a radio that is still coming up.
func (c *micCapture) upload(seq int, data []byte) error {
	var err error
	for try := 0; try < 12; try++ {
		var reply struct {
			Partial string `json:"partial"`
		}
		if err = c.post(fmt.Sprintf("/api/kobo/voice/%s/chunk?seq=%d", c.sid, seq), "application/octet-stream", data, &reply); err == nil {
			if reply.Partial != "" && c.rough != nil {
				c.rough(strings.TrimSpace(reply.Partial))
			}
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	log.Printf("mic: chunk %d: %v", seq, err)
	return err
}

// finish stops the capture and asks the server for the words.
func (c *micCapture) finish() (string, error) {
	close(c.stop)
	<-c.done
	if c.err != nil {
		return "", c.err
	}
	if c.bytes == 0 {
		return "", errors.New("no audio arrived from the microphone")
	}
	var reply struct {
		Text    string  `json:"text"`
		Seconds float64 `json:"seconds"`
		Lost    int     `json:"lost_frames"`
		Took    float64 `json:"took"`
	}
	body, _ := json.Marshal(map[string]string{"format": "btcvsd"})
	if err := c.post("/api/kobo/voice/"+c.sid+"/finish", "application/json", body, &reply); err != nil {
		return "", err
	}
	log.Printf("mic: %.1fs of audio -> %d characters (server took %.1fs, %d frames lost)",
		reply.Seconds, len(reply.Text), reply.Took, reply.Lost)
	return strings.TrimSpace(reply.Text), nil
}

func (c *micCapture) abandon() {
	close(c.stop)
	<-c.done
}

// What Bluetooth was doing when the device went to sleep, so that waking
// puts it back: 0 nothing, 1 Bluetooth was on, 2 on with the microphone
// helper waiting for the mic.
var btBeforeSleep int

// bluetoothSleep runs as the device goes fully to sleep (cover, power button,
// the auto-sleep timer): the microphone helper is stopped and Bluetooth is
// switched off with its daemons, so nothing is left drawing power.
// bluetoothWake undoes it. Bounded: sleep must not wait on a radio that will
// not answer.
func bluetoothSleep() {
	btBeforeSleep = 0
	if m, ok := Mic.(*devMic); ok {
		m.mu.Lock()
		if m.warm != nil {
			m.warm.Stop()
			m.warm = nil
		}
		c, cmd := m.cap, m.cmd
		m.cap, m.want, m.onState = nil, false, nil
		m.send("quit")
		m.mu.Unlock()
		if c != nil {
			go c.abandon()
		}
		if cmd != nil {
			btBeforeSleep = 2
			for i := 0; i < 20; i++ { // up to 2 s to leave cleanly
				m.mu.Lock()
				gone := m.cmd != cmd
				m.mu.Unlock()
				if gone {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			m.mu.Lock()
			if m.cmd == cmd {
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
			m.mu.Unlock()
		}
	}
	if BT == nil || !(btOn.Load() || BT.Powered()) {
		btBeforeSleep = 0
		return
	}
	if btBeforeSleep == 0 {
		btBeforeSleep = 1
	}
	log.Printf("sleep: switching Bluetooth off (to come back on waking)")
	done := make(chan struct{})
	go func() {
		if err := BT.SetPower(false); err != nil {
			log.Printf("sleep: bluetooth off: %v", err)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		log.Printf("sleep: bluetooth did not answer — stopping its daemons")
		shOut("killall mtkbtd btservice")
	}
	btOn.Store(false)
}

// bluetoothWake puts Bluetooth back the way sleep found it: on, and — if the
// microphone helper was waiting for the mic — waiting again, so a paired
// device can connect straight after the cover opens. Runs off the UI thread.
func bluetoothWake() {
	was := btBeforeSleep
	btBeforeSleep = 0
	if was == 0 || BT == nil {
		return
	}
	log.Printf("wake: Bluetooth back on (state %d)", was)
	btOn.Store(true)
	go func() {
		if m, ok := Mic.(*devMic); ok && was == 2 && m.Available() {
			m.mu.Lock()
			if m.cmd == nil {
				if err := m.spawn(); err != nil {
					log.Printf("wake: mic helper: %v", err)
				}
				m.btWasOff = false // it was on before the sleep: leave it on
			}
			m.keepWarm()
			m.mu.Unlock()
			return
		}
		if err := BT.SetPower(true); err != nil {
			log.Printf("wake: bluetooth on: %v", err)
		}
		btOn.Store(BT.Powered())
	}()
}
