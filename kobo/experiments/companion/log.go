package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Events is one append-only JSONL log, the same events for every variant so
// they can be compared afterwards: session_start, leaf, knock, fix, ink, mark,
// ruling, answer, session_end, …
type Events struct{ path string }

func OpenEvents(dir string) *Events { return &Events{path: filepath.Join(dir, "events.jsonl")} }

func (e *Events) Log(variant, kind string, fields map[string]any) {
	if e == nil {
		return
	}
	ev := map[string]any{"t": now().Format("2006-01-02T15:04:05"), "v": variant, "e": kind}
	for k, v := range fields {
		ev[k] = v
	}
	raw, _ := json.Marshal(ev)
	f, err := os.OpenFile(e.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.Write(append(raw, '\n'))
	f.Sync()
	f.Close()
}
