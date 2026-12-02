package main

// Dictation. The reader has no microphone; a Bluetooth one (the "default
// mic": the bonded hands-free device) is brought up on demand, its audio is
// relayed untouched to the server in chunks while the owner speaks, and the
// server sends the words back (listen-later's voice.py). The backend
// (mic_device.go) owns the radio and the capture; this file is what the
// keyboard needs to know.

type micBackend interface {
	// Available: the helper and driver are installed and sync is set up.
	Available() bool
	// Start brings the microphone up and begins listening. state is called
	// on the UI thread as things progress: "starting", "searching",
	// "connected", "listening", "lost …", "error …".
	Start(a *App, state func(s string))
	// Stop ends listening; done gets the transcript, on the UI thread.
	Stop(a *App, done func(text string, err error))
	// Cancel abandons whatever is in flight, with no transcript.
	Cancel()
}

// Mic is nil in builds without one.
var Mic micBackend

// micStatus turns a backend state into the line shown above the keyboard.
func micStatus(s string) string {
	word, rest := s, ""
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			word, rest = s[:i], s[i+1:]
			break
		}
	}
	switch word {
	case "starting":
		return "Mic: turning Bluetooth on…"
	case "searching":
		return "Mic: looking for the microphone…"
	case "connected":
		return "Mic: connected, opening audio…"
	case "listening":
		return "Listening — tap mic to finish"
	case "lost":
		return "Mic: connection lost, retrying…"
	case "error":
		return "Mic: " + rest
	}
	return "Mic: " + s
}
