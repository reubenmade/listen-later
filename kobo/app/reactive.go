package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Reactive instants: an instant (instants.go) that carries a declarative spec
// and is drawn natively, by reactive_view.go. The server's side is
// pkm/reactive.py; docs/AGENT-NATIVE.md has the format.
//
//	<data>/library/<id>.json           the plain-text body, as for any instant:
//	                                   paragraph N is spec block N. An old build
//	                                   shows only this; ink, highlights and notes
//	                                   anchor to it here too
//	<data>/library/<id>.rx.json        the spec, the server's copy of the inputs
//	<data>/library/<id>-rximg-<id>-<sha>.dat   illustrations
//	<data>/reactive-state.json         the owner's inputs, written the moment they
//	                                   change (before anything is sent), then sent
//	                                   to the server as "reactive-state" ops
//
// There is no code in a document: a spec is data, expressions are parsed by
// rxexpr.go (a fixed grammar and function list), and nothing is evaluated that
// the spec did not spell out.

type rxMeta struct {
	V       int    `json:"v"`
	Hash    string `json:"hash"`
	Rev     int    `json:"rev"`
	StateTS string `json:"state_ts"`
}

type rxOption struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	Detail string  `json:"detail"`
	Value  float64 `json:"value"`
}

type rxVar struct {
	Name    string     `json:"name"`
	Label   string     `json:"label"`
	Type    string     `json:"type"`
	Value   any        `json:"value"`
	Min     float64    `json:"min"`
	Max     float64    `json:"max"`
	Step    float64    `json:"step"`
	Options []rxOption `json:"options"`
	rxFmt
}

type rxCalc struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Expr  string `json:"expr"`
	rxFmt
	tree *rxNode
}

type rxBar struct {
	Label  string `json:"label"`
	Expr   string `json:"expr"`
	Series int    `json:"series"`
	tree   *rxNode
}

type rxCol struct {
	Label string `json:"label"`
	Align string `json:"align"`
}

type rxBlock struct {
	T string `json:"t"`
	// heading, prose, callout
	Text  string `json:"text"`
	Level int    `json:"level"`
	Tone  string `json:"tone"`
	// slider, options
	Var    string `json:"var"`
	Prompt string `json:"prompt"`
	// chart
	Kind        string  `json:"kind"`
	Title       string  `json:"title"`
	Items       []rxBar `json:"items"`
	Target      string  `json:"target"`
	TargetLabel string  `json:"target_label"`
	Lines       []rxBar `json:"lines"`
	XMin        float64 `json:"xmin"`
	XMax        float64 `json:"xmax"`
	XLabel      string  `json:"xlabel"`
	Mark        string  `json:"mark"`
	// image
	Image   string `json:"image"`
	Alt     string `json:"alt"`
	Caption string `json:"caption"`
	// table
	Columns []rxCol    `json:"columns"`
	Rows    [][]string `json:"rows"`
	Edit    bool       `json:"edit"`
	rxFmt

	targetTree, markTree *rxNode
	words                [][]rxSeg   // prose, callout: the words, each a run of text and values
	cells                [][][]rxSeg // table: row, column, a run of text and values
}

// rxSeg is a piece of a word or cell: literal text, or a value {name}.
type rxSeg struct {
	Lit, Name string
}

type rxSpec struct {
	V      int        `json:"v"`
	Title  string     `json:"title"`
	Vars   []*rxVar   `json:"vars"`
	Calcs  []*rxCalc  `json:"calcs"`
	Blocks []*rxBlock `json:"blocks"`
}

// rxFile is what sync leaves in <id>.rx.json (the server's /api/kobo/reactive/<id>).
type rxFile struct {
	V     int    `json:"v"`
	Hash  string `json:"hash"`
	Spec  rxSpec `json:"spec"`
	State struct {
		Vars map[string]any `json:"vars"`
		TS   string         `json:"ts"`
		Rev  int            `json:"rev"`
	} `json:"state"`
	Images []struct {
		ID  string `json:"id"`
		SHA string `json:"sha"`
		W   int    `json:"w"`
		H   int    `json:"h"`
	} `json:"images"`
}

// rxDoc is a loaded reactive document: its spec, the owner's inputs and every
// value computed from them.
type rxDoc struct {
	ID     string
	Spec   rxSpec
	Hash   string
	Images map[string]string // image id -> file on the card ("" = not here yet)
	vars   map[string]*rxVar
	calcs  map[string]*rxCalc
	State  map[string]any     // name -> float64 (a number) or string (an option id)
	Env    map[string]float64 // every name -> number, calcs included
	TS     string             // when State was last set (RFC 3339)
	known  map[string]bool

	pending   bool      // changed here, not yet queued for the server
	changed   time.Time // when it last changed
	persisted bool      // State is on the card
	// samples: widths are reserved from values at the edges of every range, so a
	// layout never depends on where the inputs are (it must not reflow mid-scrub)
	slot map[string]string
}

// rxSupported is the newest spec version this build draws.
const rxSupported = 1

func rxCompile(spec *rxSpec) error {
	if spec.V != rxSupported {
		return fmt.Errorf("spec v%d is not supported (this build draws v%d)", spec.V, rxSupported)
	}
	known := map[string]bool{}
	for _, v := range spec.Vars {
		known[v.Name] = true
		if v.Type == "" {
			v.Type = "number"
		}
		if v.Type == "number" && !(v.Max > v.Min && v.Step > 0) {
			return fmt.Errorf("variable %s has no usable range", v.Name)
		}
		if v.Type == "choice" && len(v.Options) == 0 {
			return fmt.Errorf("choice %s has no options", v.Name)
		}
	}
	for _, c := range spec.Calcs {
		t, err := rxParse(c.Expr, known)
		if err != nil {
			return fmt.Errorf("calc %s: %w", c.Name, err)
		}
		c.tree = t
		known[c.Name] = true
	}
	xs := map[string]bool{"x": true}
	for k := range known {
		xs[k] = true
	}
	parse := func(src string, names map[string]bool) (*rxNode, error) {
		t, err := rxParse(src, names)
		if err != nil {
			return nil, err
		}
		return t, nil
	}
	for i, b := range spec.Blocks {
		var err error
		for j := range b.Items {
			if b.Items[j].tree, err = parse(b.Items[j].Expr, known); err != nil {
				return fmt.Errorf("block %d: %w", i, err)
			}
		}
		for j := range b.Lines {
			if b.Lines[j].tree, err = parse(b.Lines[j].Expr, xs); err != nil {
				return fmt.Errorf("block %d: %w", i, err)
			}
		}
		if b.Target != "" {
			if b.targetTree, err = parse(b.Target, known); err != nil {
				return fmt.Errorf("block %d: %w", i, err)
			}
		}
		if b.Mark != "" {
			if b.markTree, err = parse(b.Mark, known); err != nil {
				return fmt.Errorf("block %d: %w", i, err)
			}
		}
		switch b.T {
		case "prose", "callout":
			for _, f := range strings.Fields(b.Text) {
				b.words = append(b.words, rxSegs(f))
			}
		case "table":
			for _, row := range b.Rows {
				var cr [][]rxSeg
				for _, cell := range row {
					cr = append(cr, rxSegs(cell))
				}
				b.cells = append(b.cells, cr)
			}
		}
	}
	return nil
}

var rxTokenRE = regexp.MustCompile(`\{\{|\}\}|\{([a-z][a-z0-9_]*)\}`)

// rxSegs splits a field of text into literal runs and {name} values.
// {{ and }} are literal braces.
func rxSegs(s string) []rxSeg {
	var out []rxSeg
	last := 0
	add := func(lit string) {
		if lit == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Name == "" {
			out[n-1].Lit += lit
			return
		}
		out = append(out, rxSeg{Lit: lit})
	}
	for _, m := range rxTokenRE.FindAllStringSubmatchIndex(s, -1) {
		add(s[last:m[0]])
		switch tok := s[m[0]:m[1]]; tok {
		case "{{":
			add("{")
		case "}}":
			add("}")
		default:
			out = append(out, rxSeg{Name: s[m[2]:m[3]]})
		}
		last = m[1]
	}
	add(s[last:])
	return out
}

func rxHasName(segs []rxSeg) bool {
	for _, s := range segs {
		if s.Name != "" {
			return true
		}
	}
	return false
}

// newRxDoc builds a document from a spec and the inputs to start from.
func newRxDoc(id string, spec rxSpec, hash string, state map[string]any, ts string) (*rxDoc, error) {
	if err := rxCompile(&spec); err != nil {
		return nil, err
	}
	d := &rxDoc{ID: id, Spec: spec, Hash: hash, Images: map[string]string{}, vars: map[string]*rxVar{}, calcs: map[string]*rxCalc{},
		State: map[string]any{}, known: map[string]bool{}, TS: ts}
	for _, v := range spec.Vars {
		d.vars[v.Name] = v
		d.known[v.Name] = true
	}
	for _, c := range spec.Calcs {
		d.calcs[c.Name] = c
		d.known[c.Name] = true
	}
	for _, v := range spec.Vars {
		d.State[v.Name] = d.initial(v)
		if got, ok := state[v.Name]; ok {
			if cv, ok := d.clean(v, got); ok {
				d.State[v.Name] = cv
			}
		}
	}
	d.recompute()
	return d, nil
}

func (d *rxDoc) initial(v *rxVar) any {
	if v.Type == "choice" {
		if s, ok := v.Value.(string); ok {
			for _, o := range v.Options {
				if o.ID == s {
					return s
				}
			}
		}
		return v.Options[0].ID
	}
	f, _ := v.Value.(float64)
	return rxSnap(v, f)
}

// clean checks an input against its variable: a number is clamped and snapped,
// a choice must be one of its options.
func (d *rxDoc) clean(v *rxVar, got any) (any, bool) {
	if v.Type == "choice" {
		s, ok := got.(string)
		if ok {
			for _, o := range v.Options {
				if o.ID == s {
					return s, true
				}
			}
		}
		return nil, false
	}
	f, ok := got.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, false
	}
	return rxSnap(v, f), true
}

// rxSnap clamps to the range and snaps to the step grid (as the server does).
func rxSnap(v *rxVar, x float64) float64 {
	x = math.Min(math.Max(x, v.Min), v.Max)
	x = math.Round((x-v.Min)/v.Step)*v.Step + v.Min
	return math.Round(x*1e10) / 1e10
}

func (d *rxDoc) recompute() {
	env := map[string]float64{}
	for _, v := range d.Spec.Vars {
		switch s := d.State[v.Name].(type) {
		case float64:
			env[v.Name] = s
		case string:
			for _, o := range v.Options {
				if o.ID == s {
					env[v.Name] = o.Value
				}
			}
		}
	}
	for _, c := range d.Spec.Calcs {
		env[c.Name] = rxEval(c.tree, env)
	}
	d.Env = env
}

func (d *rxDoc) fmtOf(name string) rxFmt {
	if v := d.vars[name]; v != nil {
		return v.rxFmt
	}
	if c := d.calcs[name]; c != nil {
		return c.rxFmt
	}
	return rxFmt{}
}

// text is a value as it reads in a sentence.
func (d *rxDoc) text(name string) string { return d.fmtOf(name).textAt(d.Env, name) }

func (f rxFmt) textAt(env map[string]float64, name string) string {
	v, ok := env[name]
	if !ok {
		return "—"
	}
	return f.text(v)
}

// isScrub: a token that is a number variable (accent: touch it), not a calc.
func (d *rxDoc) isScrub(name string) bool {
	v := d.vars[name]
	return v != nil && v.Type == "number"
}

func (d *rxDoc) num(name string) float64 { f, _ := d.State[name].(float64); return f }

// setNum sets a number input; true if it changed.
func (d *rxDoc) setNum(name string, x float64) bool {
	v := d.vars[name]
	if v == nil || v.Type != "number" {
		return false
	}
	x = rxSnap(v, x)
	if cur, _ := d.State[name].(float64); cur == x {
		return false
	}
	d.State[name] = x
	d.recompute()
	d.touch()
	return true
}

func (d *rxDoc) setChoice(name, id string) bool {
	v := d.vars[name]
	if v == nil || v.Type != "choice" {
		return false
	}
	if cv, ok := d.clean(v, id); !ok || d.State[name] == cv {
		return false
	}
	d.State[name] = id
	d.recompute()
	d.touch()
	return true
}

func (d *rxDoc) touch() {
	d.TS = time.Now().UTC().Format(time.RFC3339)
	d.pending, d.persisted, d.changed = true, false, time.Now()
}

// slotText is the widest a value ever reads: the longest of the text it has at
// the defaults, at every number input's two ends, at each option, and with
// everything at its minimum or maximum. The layout reserves this width, so
// it is the same wherever the owner has the inputs.
func (d *rxDoc) slotText(name string, width func(string) int) string {
	if d.slot == nil {
		d.slot = map[string]string{}
		var envs []map[string]float64
		def := func() map[string]float64 {
			e := map[string]float64{}
			for _, v := range d.Spec.Vars {
				if v.Type == "choice" {
					e[v.Name] = d.optionValue(v, d.initial(v).(string))
				} else {
					e[v.Name] = d.initial(v).(float64)
				}
			}
			return e
		}
		withCalcs := func(e map[string]float64) map[string]float64 {
			for _, c := range d.Spec.Calcs {
				e[c.Name] = rxEval(c.tree, e)
			}
			return e
		}
		envs = append(envs, withCalcs(def()))
		lo, hi := def(), def()
		for _, v := range d.Spec.Vars {
			if v.Type == "choice" {
				for _, o := range v.Options {
					e := def()
					e[v.Name] = o.Value
					envs = append(envs, withCalcs(e))
				}
				continue
			}
			for _, x := range []float64{v.Min, v.Max} {
				e := def()
				e[v.Name] = x
				envs = append(envs, withCalcs(e))
			}
			lo[v.Name], hi[v.Name] = v.Min, v.Max
		}
		envs = append(envs, withCalcs(lo), withCalcs(hi))
		for _, n := range d.names() {
			best, bw := "", -1
			for _, e := range envs {
				s := d.fmtOf(n).textAt(e, n)
				if w := width(s); w > bw {
					best, bw = s, w
				}
			}
			d.slot[n] = best
		}
	}
	if s, ok := d.slot[name]; ok {
		return s
	}
	return d.text(name)
}

func (d *rxDoc) optionValue(v *rxVar, id string) float64 {
	for _, o := range v.Options {
		if o.ID == id {
			return o.Value
		}
	}
	return 0
}

func (d *rxDoc) names() []string {
	var out []string
	for _, v := range d.Spec.Vars {
		out = append(out, v.Name)
	}
	for _, c := range d.Spec.Calcs {
		out = append(out, c.Name)
	}
	return out
}

// ---------------------------------------------------------------- on the card

func rxPath(dataDir, id string) string { return filepath.Join(libDir(dataDir), id+".rx.json") }

func rxImgPath(dataDir, id, img, sha string) string {
	return filepath.Join(libDir(dataDir), id+"-rximg-"+img+"-"+sha+".dat")
}

// loadRx reads a reactive instant from the card: its spec and the inputs to
// start from (the owner's own, if newer than what the server has). nil: not a
// reactive instant here, or its spec is not one this build can draw — then
// the plain-text body is read as it always was.
func loadRx(dataDir, id string, paras int) *rxDoc {
	data, err := os.ReadFile(rxPath(dataDir, id))
	if err != nil {
		return nil
	}
	var f rxFile
	if err := json.Unmarshal(data, &f); err != nil {
		log.Printf("reactive: %s: unreadable: %v", id, err)
		return nil
	}
	if len(f.Spec.Blocks) != paras {
		log.Printf("reactive: %s: %d blocks but %d paragraphs; showing the plain text", id, len(f.Spec.Blocks), paras)
		return nil
	}
	start, ts := map[string]any{}, f.State.TS
	for k, v := range f.State.Vars {
		start[k] = v
	}
	if mine := rxLocal(dataDir)[id]; mine != nil && (ts == "" || mine.TS >= ts) {
		for k, v := range mine.Vars {
			start[k] = v
		}
		ts = mine.TS
	}
	d, err := newRxDoc(id, f.Spec, f.Hash, start, ts)
	if err != nil {
		log.Printf("reactive: %s: %v; showing the plain text", id, err)
		return nil
	}
	d.persisted = true
	for _, im := range f.Images {
		p := rxImgPath(dataDir, id, im.ID, im.SHA)
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			d.Images[im.ID] = p
		} else {
			d.Images[im.ID] = ""
		}
	}
	if mine := rxLocal(dataDir)[id]; mine != nil && mine.Pending {
		d.pending, d.changed = true, time.Now().Add(-time.Minute)
	}
	return d
}

// ----------------------------------------------- the owner's inputs, locally

// rxSaved is one document's inputs as kept on the card.
type rxSaved struct {
	Vars    map[string]any `json:"vars"`
	TS      string         `json:"ts"`
	Pending bool           `json:"pending,omitempty"` // not yet queued for the server
}

var (
	rxMu     sync.Mutex
	rxLoaded = map[string]map[string]*rxSaved{}
)

func rxStatePath(dir string) string { return filepath.Join(dir, "reactive-state.json") }

func rxLocal(dir string) map[string]*rxSaved {
	rxMu.Lock()
	defer rxMu.Unlock()
	if m, ok := rxLoaded[dir]; ok {
		return m
	}
	m := map[string]*rxSaved{}
	if data, err := os.ReadFile(rxStatePath(dir)); err == nil {
		if err := json.Unmarshal(data, &m); err != nil {
			log.Printf("reactive: state file unreadable: %v", err)
			m = map[string]*rxSaved{}
		}
	}
	rxLoaded[dir] = m
	return m
}

// rxPersist writes a document's inputs to the card at once (atomically). This
// is the first thing that happens to a change; sending it is later.
func rxPersist(dir string, d *rxDoc) {
	m := rxLocal(dir)
	rxMu.Lock()
	m[d.ID] = &rxSaved{Vars: d.State, TS: d.TS, Pending: d.pending}
	data, _ := json.Marshal(m)
	rxMu.Unlock()
	if err := writeFileAtomic(rxStatePath(dir), data); err != nil {
		log.Printf("reactive: could not save inputs: %v", err)
		return
	}
	d.persisted = true
}

// rxSend queues a document's inputs for the server (the "reactive-state" op,
// whole each time; the newest wins there) and clears its pending mark.
func rxSend(s *Store, d *rxDoc) {
	vars := map[string]any{}
	for k, v := range d.State {
		vars[k] = v
	}
	s.enqueueAny("reactive-state", fmt.Sprintf("%s-%d", d.ID, time.Now().UnixNano()), map[string]any{
		"article": d.ID, "vars": vars, "ts": d.TS,
	})
	d.pending = false
	rxPersist(s.dir, d)
	log.Printf("reactive: %s: inputs queued (%d)", d.ID, len(vars))
}

// rxFlush queues every reactive instant's changed inputs that have been quiet
// for `quiet` (0 = now: leaving the document, or syncing).
func rxFlush(s *Store, quiet time.Duration) {
	for i := range instantDefs {
		if d := instantDefs[i].Reactive; d != nil && d.pending && time.Since(d.changed) >= quiet {
			rxSend(s, d)
		}
	}
}

// rxByID: the live reactive document, from the instants page or an open reader.
func rxByID(id string) *rxDoc {
	if d := instantByID(id); d != nil {
		return d.Reactive
	}
	return nil
}

// rxFindImages looks again for a document's pictures on the card (a sync may
// have brought them since it was loaded).
func rxFindImages(dataDir string, d *rxDoc) {
	data, err := os.ReadFile(rxPath(dataDir, d.ID))
	if err != nil {
		return
	}
	var f rxFile
	if json.Unmarshal(data, &f) != nil {
		return
	}
	for _, im := range f.Images {
		p := rxImgPath(dataDir, d.ID, im.ID, im.SHA)
		if st, err := os.Stat(p); err == nil && st.Size() > 0 {
			d.Images[im.ID] = p
		}
	}
}
