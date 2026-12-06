package main

import (
	"fmt"
	"strings"
)

// What the app is doing, for the battery ledger's activity column (the
// Battery page ranks awake time by it). Noted after every touch, key and
// full render; the device build points activityHook at kit.SetActivity.
var activityHook = func(string) {}

func (a *App) noteActivity() { activityHook(a.activityName()) }

func (a *App) activityName() string {
	if a.modal != nil {
		switch m := a.modal.(type) {
		case *BatteryPage:
			return "battery"
		case *ControlCenter, *WifiPanel, *BTPanel, *LayoutPanel:
			return "settings"
		case *BuilderView:
			return "claude"
		case *NoteView:
			if m.pad {
				return "notes"
			}
			return "reading"
		case *Keyboard:
			return "typing"
		case *FootSheet, *LookupCard, *NoteSheet, *ImageView, *ListSheet, *PenPad:
			// a sheet over a page: still whatever is under it
		default:
			return typeKey(m)
		}
	}
	switch s := a.top().(type) {
	case nil:
		return ""
	case *Pager:
		if s.reflect != nil {
			return "reading"
		}
		t := s.top()
		switch t.Kind {
		case LvlArticle:
			return "reading"
		case LvlStats:
			return "stats"
		case LvlCategories:
			if t.Idx == 0 {
				return "today"
			}
		}
		return "library"
	case *Browser:
		return "browser"
	case *Paper:
		return "paper"
	default:
		return typeKey(s)
	}
}

func typeKey(v any) string {
	n := fmt.Sprintf("%T", v)
	return strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(n, "*"), "main."))
}
