package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The expression language of a reactive instant (reactive.go). It is the same
// language, with the same conformance vectors (tests/reactive_expr_cases.json),
// as the server's pkm/reactive.py: numbers, names, + - * / % ^, comparisons
// and and/or/not (1 or 0), parentheses, and a fixed list of functions. A
// document is DATA: nothing here can call anything else, read anything,
// loop, or run for long (length, node and depth caps). Division by zero, a
// square root of a negative, an overflow: NaN, which carries through and is
// shown as an em dash.

const (
	rxMaxExpr  = 400
	rxMaxNodes = 120
	rxMaxDepth = 24
)

// rxFuncs: name -> [min, max] arguments. The whole standard library.
var rxFuncs = map[string][2]int{
	"min": {1, 8}, "max": {1, 8}, "clamp": {3, 3}, "round": {1, 2}, "floor": {1, 1}, "ceil": {1, 1},
	"abs": {1, 1}, "sqrt": {1, 1}, "pow": {2, 2}, "log": {1, 1}, "exp": {1, 1}, "if": {3, 3},
}

type rxNode struct {
	k    byte // n number, v name, u unary, b binary, c call
	num  float64
	name string // v: the name; u, b: the operator; c: the function
	a, b *rxNode
	args []*rxNode
}

type rxTok struct {
	k   byte // n number, w word, o operator
	num float64
	s   string
}

func rxTokenize(src string) ([]rxTok, error) {
	if strings.TrimSpace(src) == "" {
		return nil, fmt.Errorf("an expression is empty")
	}
	if len(src) > rxMaxExpr {
		return nil, fmt.Errorf("an expression is longer than %d characters", rxMaxExpr)
	}
	var out []rxTok
	i := 0
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case isDigit(c):
			j := i
			for j < len(src) && isDigit(src[j]) {
				j++
			}
			if j+1 < len(src) && src[j] == '.' && isDigit(src[j+1]) {
				j++
				for j < len(src) && isDigit(src[j]) {
					j++
				}
			}
			if j < len(src) && (src[j] == 'e' || src[j] == 'E') {
				k := j + 1
				if k < len(src) && (src[k] == '+' || src[k] == '-') {
					k++
				}
				if k < len(src) && isDigit(src[k]) {
					for k < len(src) && isDigit(src[k]) {
						k++
					}
					j = k
				}
			}
			v, err := strconv.ParseFloat(src[i:j], 64)
			if err != nil {
				return nil, fmt.Errorf("bad number %q", src[i:j])
			}
			out = append(out, rxTok{k: 'n', num: v})
			i = j
		case c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			j := i
			for j < len(src) && (src[j] == '_' || isDigit(src[j]) || (src[j] >= 'a' && src[j] <= 'z') || (src[j] >= 'A' && src[j] <= 'Z')) {
				j++
			}
			out = append(out, rxTok{k: 'w', s: src[i:j]})
			i = j
		default:
			if i+1 < len(src) {
				switch two := src[i : i+2]; two {
				case "<=", ">=", "==", "!=", "&&", "||":
					out = append(out, rxTok{k: 'o', s: two})
					i += 2
					continue
				}
			}
			if strings.IndexByte("-+*/%^()<>!,", c) < 0 {
				return nil, fmt.Errorf("unexpected character %q in expression %q", string(c), src)
			}
			out = append(out, rxTok{k: 'o', s: string(c)})
			i++
		}
	}
	return out, nil
}

type rxParser struct {
	src   string
	toks  []rxTok
	i     int
	known map[string]bool
	nodes int
}

func (p *rxParser) fail(msg string) { panic(fmt.Errorf("%s in expression %q", msg, p.src)) }

func (p *rxParser) peek() rxTok {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return rxTok{}
}

func (p *rxParser) eatOp(s string) bool {
	if t := p.peek(); t.k == 'o' && t.s == s {
		p.i++
		return true
	}
	return false
}

func (p *rxParser) eatWord(s string) bool {
	if t := p.peek(); t.k == 'w' && t.s == s {
		p.i++
		return true
	}
	return false
}

func (p *rxParser) node(n *rxNode, depth int) *rxNode {
	p.nodes++
	if p.nodes > rxMaxNodes {
		p.fail(fmt.Sprintf("more than %d terms", rxMaxNodes))
	}
	if depth > rxMaxDepth {
		p.fail(fmt.Sprintf("nested more than %d levels deep (parentheses, function arguments, unary minus, ^); split it into two calcs", rxMaxDepth))
	}
	return n
}

// rxParse parses src; known are the names it may use. It returns an error
// (never panics out) for anything outside the language.
func rxParse(src string, known map[string]bool) (n *rxNode, err error) {
	toks, err := rxTokenize(src)
	if err != nil {
		return nil, err
	}
	p := &rxParser{src: src, toks: toks, known: known}
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				n, err = nil, e
				return
			}
			panic(r)
		}
	}()
	n = p.or(0)
	if p.i != len(p.toks) {
		p.fail(fmt.Sprintf("unexpected %q", p.describe(p.peek())))
	}
	return n, nil
}

func (p *rxParser) describe(t rxTok) string {
	if t.k == 'n' {
		return strconv.FormatFloat(t.num, 'g', -1, 64)
	}
	return t.s
}

func (p *rxParser) or(d int) *rxNode {
	n := p.and(d)
	for p.eatOp("||") || p.eatWord("or") {
		n = p.node(&rxNode{k: 'b', name: "or", a: n, b: p.and(d)}, d)
	}
	return n
}

func (p *rxParser) and(d int) *rxNode {
	n := p.not(d)
	for p.eatOp("&&") || p.eatWord("and") {
		n = p.node(&rxNode{k: 'b', name: "and", a: n, b: p.not(d)}, d)
	}
	return n
}

func (p *rxParser) not(d int) *rxNode {
	if p.eatOp("!") || p.eatWord("not") {
		return p.node(&rxNode{k: 'u', name: "!", a: p.not(d + 1)}, d)
	}
	return p.cmp(d)
}

func (p *rxParser) cmp(d int) *rxNode {
	n := p.add(d)
	if t := p.peek(); t.k == 'o' {
		switch t.s {
		case "<", "<=", ">", ">=", "==", "!=":
			p.i++
			n = p.node(&rxNode{k: 'b', name: t.s, a: n, b: p.add(d)}, d)
		}
	}
	return n
}

func (p *rxParser) add(d int) *rxNode {
	n := p.mul(d)
	for {
		if t := p.peek(); t.k == 'o' && (t.s == "+" || t.s == "-") {
			p.i++
			n = p.node(&rxNode{k: 'b', name: t.s, a: n, b: p.mul(d)}, d)
		} else {
			return n
		}
	}
}

func (p *rxParser) mul(d int) *rxNode {
	n := p.unary(d)
	for {
		if t := p.peek(); t.k == 'o' && (t.s == "*" || t.s == "/" || t.s == "%") {
			p.i++
			n = p.node(&rxNode{k: 'b', name: t.s, a: n, b: p.unary(d)}, d)
		} else {
			return n
		}
	}
}

func (p *rxParser) unary(d int) *rxNode {
	if p.eatOp("-") {
		return p.node(&rxNode{k: 'u', name: "-", a: p.unary(d + 1)}, d)
	}
	return p.pow(d)
}

func (p *rxParser) pow(d int) *rxNode {
	n := p.atom(d)
	if p.eatOp("^") {
		return p.node(&rxNode{k: 'b', name: "^", a: n, b: p.unary(d + 1)}, d)
	}
	return n
}

func (p *rxParser) atom(d int) *rxNode {
	t := p.peek()
	switch t.k {
	case 'n':
		p.i++
		return p.node(&rxNode{k: 'n', num: t.num}, d)
	case 'w':
		p.i++
		name := t.s
		if p.eatOp("(") {
			lim, ok := rxFuncs[name]
			if !ok {
				p.fail(fmt.Sprintf("unknown function %q", name))
			}
			var args []*rxNode
			if !p.eatOp(")") {
				for {
					args = append(args, p.or(d + 1))
					if p.eatOp(")") {
						break
					}
					if !p.eatOp(",") {
						p.fail(fmt.Sprintf("expected \",\" or \")\" in a call to %s", name))
					}
				}
			}
			if len(args) < lim[0] || len(args) > lim[1] {
				p.fail(fmt.Sprintf("%s takes %d to %d argument(s), not %d", name, lim[0], lim[1], len(args)))
			}
			return p.node(&rxNode{k: 'c', name: name, args: args}, d)
		}
		if _, ok := rxFuncs[name]; ok {
			p.fail(fmt.Sprintf("%s is a function: write %s(...)", name, name))
		}
		if name == "true" || name == "false" {
			v := 0.0
			if name == "true" {
				v = 1
			}
			return p.node(&rxNode{k: 'n', num: v}, d)
		}
		if !p.known[name] {
			p.fail(fmt.Sprintf("unknown name %q", name))
		}
		return p.node(&rxNode{k: 'v', name: name}, d)
	case 'o':
		if t.s == "(" {
			p.i++
			n := p.or(d + 1)
			if !p.eatOp(")") {
				p.fail("missing \")\"")
			}
			return n
		}
		p.fail(fmt.Sprintf("unexpected %q", t.s))
	}
	p.fail("an expression ended too soon")
	return nil
}

// rxNames collects the names a tree reads.
func rxNames(n *rxNode, acc map[string]bool) {
	if n == nil {
		return
	}
	if n.k == 'v' {
		acc[n.name] = true
	}
	rxNames(n.a, acc)
	rxNames(n.b, acc)
	for _, a := range n.args {
		rxNames(a, acc)
	}
}

var rxNaN = math.NaN()

func rxFin(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return rxNaN
	}
	return v
}

// rxRound rounds half away from zero (not to even: the server does the same).
func rxRound(v float64, n int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return rxNaN
	}
	f := math.Pow(10, float64(n))
	r := math.Floor(math.Abs(v)*f+0.5) / f
	if r == 0 {
		return 0
	}
	return math.Copysign(r, v)
}

func rxPow(a, b float64) float64 {
	if a == 0 && b < 0 {
		return rxNaN
	}
	return rxFin(math.Pow(a, b))
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// rxEval evaluates a tree against env (a missing name is NaN).
func rxEval(n *rxNode, env map[string]float64) float64 {
	switch n.k {
	case 'n':
		return n.num
	case 'v':
		if v, ok := env[n.name]; ok {
			return v
		}
		return rxNaN
	case 'u':
		v := rxEval(n.a, env)
		if n.name == "-" {
			return -v
		}
		if math.IsNaN(v) {
			return rxNaN
		}
		return b2f(v == 0)
	case 'b':
		a, b := rxEval(n.a, env), rxEval(n.b, env)
		switch n.name {
		case "and", "or":
			if math.IsNaN(a) || math.IsNaN(b) {
				return rxNaN
			}
			if n.name == "and" {
				return b2f(a != 0 && b != 0)
			}
			return b2f(a != 0 || b != 0)
		}
		if math.IsNaN(a) || math.IsNaN(b) {
			return rxNaN
		}
		switch n.name {
		case "+":
			return rxFin(a + b)
		case "-":
			return rxFin(a - b)
		case "*":
			return rxFin(a * b)
		case "/":
			if b == 0 {
				return rxNaN
			}
			return rxFin(a / b)
		case "%":
			if b == 0 {
				return rxNaN
			}
			return rxFin(math.Mod(a, b))
		case "^":
			return rxPow(a, b)
		case "<":
			return b2f(a < b)
		case "<=":
			return b2f(a <= b)
		case ">":
			return b2f(a > b)
		case ">=":
			return b2f(a >= b)
		case "==":
			return b2f(a == b)
		case "!=":
			return b2f(a != b)
		}
		return rxNaN
	}
	args := make([]float64, len(n.args))
	for i, a := range n.args {
		args[i] = rxEval(a, env)
	}
	if n.name == "if" {
		if math.IsNaN(args[0]) {
			return rxNaN
		}
		if args[0] != 0 {
			return args[1]
		}
		return args[2]
	}
	for _, a := range args {
		if math.IsNaN(a) {
			return rxNaN
		}
	}
	switch n.name {
	case "min":
		m := args[0]
		for _, a := range args[1:] {
			m = math.Min(m, a)
		}
		return m
	case "max":
		m := args[0]
		for _, a := range args[1:] {
			m = math.Max(m, a)
		}
		return m
	case "clamp":
		if args[1] > args[2] {
			return rxNaN
		}
		return math.Min(math.Max(args[0], args[1]), args[2])
	case "round":
		d := 0
		if len(args) > 1 && args[1] >= 0 && args[1] <= 9 {
			d = int(args[1])
		}
		return rxRound(args[0], d)
	case "floor":
		return math.Floor(args[0])
	case "ceil":
		return math.Ceil(args[0])
	case "abs":
		return math.Abs(args[0])
	case "sqrt":
		if args[0] < 0 {
			return rxNaN
		}
		return math.Sqrt(args[0])
	case "pow":
		return rxPow(args[0], args[1])
	case "log":
		if args[0] <= 0 {
			return rxNaN
		}
		return math.Log(args[0])
	case "exp":
		if args[0] > 700 {
			return rxNaN
		}
		return math.Exp(args[0])
	}
	return rxNaN
}

// rxFmt is how a number is written: always ONE word of text (no spaces), so
// that a value can be laid out as a word and its width reserved.
type rxFmt struct {
	Prefix   string `json:"prefix,omitempty"`
	Suffix   string `json:"suffix,omitempty"`
	Decimals int    `json:"decimals,omitempty"`
	Commas   *bool  `json:"commas,omitempty"`
}

func (f rxFmt) text(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	v = rxRound(v, f.Decimals)
	body := strconv.FormatFloat(math.Abs(v), 'f', f.Decimals, 64)
	if f.Commas == nil || *f.Commas {
		body = rxCommas(body)
	}
	sign := ""
	if v < 0 {
		if z, _ := strconv.ParseFloat(strings.ReplaceAll(body, ",", ""), 64); z != 0 {
			sign = "-"
		}
	}
	return sign + f.Prefix + body + f.Suffix
}

func rxCommas(s string) string {
	whole, frac := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		whole, frac = s[:i], s[i:]
	}
	if len(whole) <= 3 {
		return s
	}
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String() + frac
}
