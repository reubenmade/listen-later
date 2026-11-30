//go:build sim

package main

// A pretend microphone: goes straight to listening, and "hears" one sentence.
type simMic struct{}

func init() { Mic = simMic{} }

func (simMic) Available() bool { return true }
func (simMic) Start(a *App, state func(string)) {
	state("listening")
}
func (simMic) Stop(a *App, done func(string, error)) {
	done("This came in by voice.", nil)
}
func (simMic) Cancel() {}
