package main

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Notes written by agents (and replies in those threads). They arrive with
// the annotations at sync, anchored to a word range, a block, or the whole
// document, and are kept apart from the owner's own highlights: an agent's
// note is drawn in a different hand (a dashed underline and a diamond in the
// margin) and is never mixed into the owner's.

type AgentNote struct {
	ID      string `json:"id"`
	Article string `json:"article"`
	Author  string `json:"author"`
	Parent  string `json:"parent"`
	Start   *int   `json:"start"`
	End     *int   `json:"end"`
	Para    *int   `json:"para"`
	Text    string `json:"text"` // the passage it is about
	Note    struct {
		Text string `json:"text"`
	} `json:"note"`
	Anchor    string `json:"anchor"`
	CreatedAt string `json:"created_at"`
}

var agentNotes map[string][]AgentNote // by document id

func loadAgentNotes(dataDir string) {
	agentNotes = map[string][]AgentNote{}
	var all []AgentNote
	if data, err := os.ReadFile(filepath.Join(libDir(dataDir), "agent-notes.json")); err == nil {
		json.Unmarshal(data, &all)
	}
	for _, n := range all {
		agentNotes[n.Article] = append(agentNotes[n.Article], n)
	}
}

// threadsFor returns the agent notes that start a thread on a document,
// oldest first: an agent's own note, and an agent's reply to one of the
// owner's highlights or inks (AGENT-04), whose parent is not an agent note.
func threadsFor(article string) []AgentNote {
	ids := map[string]bool{}
	for _, n := range agentNotes[article] {
		ids[n.ID] = true
	}
	var out []AgentNote
	for _, n := range agentNotes[article] {
		if n.Author != "user" && (n.Parent == "" || !ids[n.Parent]) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// repliesTo returns everything said under a note, however deep, oldest
// first: a thread reads as one conversation.
func repliesTo(article, id string) []AgentNote {
	var out []AgentNote
	for _, n := range agentNotes[article] {
		if n.Parent != "" && n.ID != id && inThread(article, id, n.ID) {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

// inThread: is note id under root (or root itself)?
func inThread(article, root, id string) bool {
	parent := map[string]string{}
	for _, n := range agentNotes[article] {
		parent[n.ID] = n.Parent
	}
	for i := 0; id != "" && i < 50; i++ {
		if id == root {
			return true
		}
		id = parent[id]
	}
	return false
}

func authorName(id string) string {
	if id == "user" || id == "" {
		return "You"
	}
	for _, c := range feed {
		if c.Agent == id && c.AgentName != "" {
			return c.AgentName
		}
	}
	return strings.ToUpper(id[:1]) + id[1:]
}

// Reply queues the owner's answer to a note for the server, and shows it
// here straight away.
func (s *Store) Reply(article, parent, text string) {
	id := fmt.Sprintf("r%d", time.Now().UnixNano())
	now := time.Now().UTC().Format(time.RFC3339)
	s.enqueueAny("reply", id, map[string]any{"id": id, "parent": parent, "text": text, "created_at": now})
	n := AgentNote{ID: id, Article: article, Author: "user", Parent: parent, CreatedAt: now}
	n.Note.Text = text
	agentNotes[article] = append(agentNotes[article], n)
}

// NoteSheet shows one agent note with its replies, and lets the owner answer.
type NoteSheet struct {
	note AgentNote
	rect image.Rectangle
	btns []*Button
}

func showAgentNote(a *App, n AgentNote) {
	a.ShowModal(&NoteSheet{note: n, rect: image.Rect(0, a.H*40/100, a.W, a.H)})
}

func (ns *NoteSheet) Rect() image.Rectangle { return ns.rect }

func (ns *NoteSheet) Render(a *App) {
	c := a.D.Canvas()
	r := ns.rect
	FillRect(c, r, 255)
	HLine(c, 0, a.W, r.Min.Y, 5, 0)
	m := ccM
	y := r.Min.Y + 22
	head := "Note from "
	if ns.note.Parent != "" {
		head = "Reply from " // to one of the owner's highlights (AGENT-04)
	}
	DrawStringTop(c, H2, head+authorName(ns.note.Author), m, y, 0)
	ns.btns = []*Button{
		{R: image.Rect(a.W-m-170, r.Min.Y+16, a.W-m, r.Min.Y+86), Label: "close", OnTap: func() { a.CloseModal() }},
		{R: image.Rect(a.W-m-170-190, r.Min.Y+16, a.W-m-190, r.Min.Y+86), Label: "reply", OnTap: func() {
			n := ns.note
			kb := NewKeyboard(a, "Reply to "+authorName(n.Author), func(text string) {
				if text != "" {
					a.Store.Reply(n.Article, n.ID, text)
				}
				a.ShowModal(ns)
			})
			kb.Sentence = true
			a.ShowModal(kb)
		}},
	}
	for _, b := range ns.btns {
		b.Draw(c)
	}
	y += H2.Line + 30
	if q := strings.TrimSpace(ns.note.Text); q != "" && ns.note.Anchor != "document" {
		top := y
		y = WrapDrawMax(c, Small, "“"+q+"”", m+20, y, a.W-2*m-20, 60, 2)
		FillRect(c, image.Rect(m, top+4, m+4, y-2), 0)
		y += 14
	}
	y = WrapDrawMax(c, Body, ns.note.Note.Text, m, y, a.W-2*m, 0, 12) + 10
	for _, rep := range repliesTo(ns.note.Article, ns.note.ID) {
		if y > r.Max.Y-Body.Line*2 {
			break
		}
		HLine(c, m, a.W-m, y+4, 1, 190)
		y += 16
		DrawTracked(c, Small, strings.ToUpper(authorName(rep.Author)), m, y, 60, 3)
		y += Small.Line + 4
		y = WrapDrawMax(c, Body, rep.Note.Text, m, y, a.W-2*m, 0, 6) + 6
	}
}

func (ns *NoteSheet) Touch(a *App, t Touch) {
	if t.Kind != TouchUp {
		return
	}
	if !image.Pt(t.X, t.Y).In(ns.rect) {
		a.CloseModal()
		return
	}
	hitButtons(a, t, ns.btns)
}

// ---- in the reader

// agentNoteAt: the agent note covering word idx, if any.
func (s *Article) agentNoteAt(idx int) (AgentNote, bool) {
	for _, n := range threadsFor(s.def.ID) {
		if n.Start != nil && n.End != nil && idx >= *n.Start && idx <= *n.End {
			return n, true
		}
	}
	return AgentNote{}, false
}

// drawAgentNotes marks the passages agents have written about on this page:
// a dashed line under the words and a diamond in the margin beside the first.
func (s *Article) drawAgentNotes(a *App) {
	notes := threadsFor(s.def.ID)
	if len(notes) == 0 {
		return
	}
	c := a.D.Canvas()
	p := s.pages[s.cur]
	for _, n := range notes {
		if n.Start == nil || n.End == nil {
			continue
		}
		first := true
		for _, w := range p.words {
			if w.Idx < *n.Start || w.Idx > *n.End {
				continue
			}
			y := w.R.Max.Y + 1
			for x := w.R.Min.X; x < w.R.Max.X; x += 10 {
				FillRect(c, image.Rect(x, y, min(x+6, w.R.Max.X), y+2), 0)
			}
			if first {
				first = false
				cx, cy := max(s.m-24, 12), (w.R.Min.Y+w.R.Max.Y)/2
				for d := 0; d <= 8; d++ { // a small filled diamond
					FillRect(c, image.Rect(cx-(8-d), cy-d, cx+(8-d)+1, cy-d+1), 0)
					FillRect(c, image.Rect(cx-(8-d), cy+d, cx+(8-d)+1, cy+d+1), 0)
				}
			}
		}
	}
}

// notesMenu lists every agent note on the open document (the way to the ones
// that are about the document as a whole, or on another page).
func (p *Pager) notesMenu(a *App, art *Article) {
	var items []sheetItem
	for _, n := range threadsFor(art.def.ID) {
		n := n
		where := "about the whole document"
		if n.Para != nil {
			where = fmt.Sprintf("p. %d", art.pageForBlock(*n.Para)+1)
		}
		items = append(items, sheetItem{
			Label: fitText(Body, strings.ReplaceAll(n.Note.Text, "\n", " "), a.W-200),
			Sub:   authorName(n.Author) + "  ·  " + where,
			OnTap: func() {
				a.modal = nil
				if n.Para != nil {
					p.jump(a, *n.Para)
				}
				showAgentNote(a, n)
			}})
	}
	a.ShowModal(NewListSheet(a, "Notes from agents", items))
}

// expiryLabel: "expires in 5 h" for a document an agent sent with a time limit.
func expiryLabel(expires string) string {
	if expires == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil {
		return ""
	}
	left := time.Until(t)
	switch {
	case left <= 0:
		return "expiring"
	case left < 90*time.Minute:
		return fmt.Sprintf("expires in %d min", int(left.Minutes()))
	case left < 36*time.Hour:
		return fmt.Sprintf("expires in %d h", int(left.Hours()+0.5))
	}
	return fmt.Sprintf("expires in %d days", int(left.Hours()/24+0.5))
}
