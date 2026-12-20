package main

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
)

// The server's vectors (tests/reactive_expr_cases.json) are the contract:
// this interpreter and pkm/reactive.py must give the same answers.
func TestRxExprConformanceVectors(t *testing.T) {
	data, err := os.ReadFile("../../tests/reactive_expr_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases [][3]json.RawMessage `json:"cases"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 60 {
		t.Fatalf("only %d vectors", len(f.Cases))
	}
	for _, c := range f.Cases {
		var src string
		var envIn map[string]float64
		json.Unmarshal(c[0], &src)
		json.Unmarshal(c[1], &envIn)
		known := map[string]bool{}
		for k := range envIn {
			known[k] = true
		}
		n, perr := rxParse(src, known)
		var s string
		if json.Unmarshal(c[2], &s) == nil && s == "error" {
			if perr == nil {
				t.Errorf("%q should be refused", src)
			}
			continue
		}
		if perr != nil {
			t.Errorf("%q: %v", src, perr)
			continue
		}
		got := rxEval(n, envIn)
		if s == "nan" {
			if !math.IsNaN(got) {
				t.Errorf("%q = %v, want NaN", src, got)
			}
			continue
		}
		var want float64
		json.Unmarshal(c[2], &want)
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%q = %v, want %v", src, got, want)
		}
	}
}

func TestRxExprLimits(t *testing.T) {
	for _, src := range []string{strings.Repeat("1+", 300) + "1", strings.Repeat("(", 40) + "1" + strings.Repeat(")", 40),
		strings.TrimSuffix(strings.Repeat("1 + ", 130), " + ")} {
		if _, err := rxParse(src, nil); err == nil {
			t.Errorf("a %d-character expression should be refused", len(src))
		}
	}
	for _, evil := range []string{`__import__("os")`, `a.b`, `open("f")`, `a[0]`, `exec(1)`, `a; b`, `"s"`} {
		if _, err := rxParse(evil, map[string]bool{"a": true, "b": true}); err == nil {
			t.Errorf("%q must not parse", evil)
		}
	}
}

func TestRxFormat(t *testing.T) {
	no := false
	for _, c := range []struct {
		f    rxFmt
		v    float64
		want string
	}{
		{rxFmt{Prefix: "$"}, 8000, "$8,000"},
		{rxFmt{Suffix: "%", Decimals: 1}, 6.5, "6.5%"},
		{rxFmt{Prefix: "$"}, -1234.5, "-$1,235"},
		{rxFmt{}, -0.2, "0"},
		{rxFmt{}, math.NaN(), "—"},
		{rxFmt{Commas: &no}, 1234567, "1234567"},
		{rxFmt{Prefix: "$"}, 1234567.891, "$1,234,568"},
		{rxFmt{Decimals: 2}, 0.005, "0.01"},
	} {
		if got := c.f.text(c.v); got != c.want {
			t.Errorf("%+v %v = %q, want %q", c.f, c.v, got, c.want)
		}
	}
}
