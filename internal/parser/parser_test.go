package parser

import (
	"testing"

	"github.com/s501094/SaraShell/internal/lexer"
)

func parse(t *testing.T, in string) (List, error) {
	t.Helper()
	toks, err := lexer.Lex(in)
	if err != nil {
		t.Fatal(err)
	}
	return Parse(toks)
}

func TestParseStructure(t *testing.T) {
	l, err := parse(t, `a | b && c || d; e &`)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 {
		t.Fatalf("got %d items", len(l))
	}
	if len(l[0].Pipes) != 3 || len(l[0].Pipes[0]) != 2 || l[0].Ops[0] != lexer.And || l[0].Ops[1] != lexer.Or {
		t.Errorf("first item = %+v", l[0])
	}
	if l[0].Background || !l[1].Background {
		t.Errorf("background flags wrong")
	}
	if got := l[0].String(); got != "a | b && c || d" {
		t.Errorf("String() = %q", got)
	}
}

func TestParseSpan(t *testing.T) {
	src := `sleep 5 &  ls -l > out`
	l, _ := parse(t, src)
	r := []rune(src)
	if s := string(r[l[0].Pos:l[0].End]); s != "sleep 5" {
		t.Errorf("span 0 = %q", s)
	}
	if s := string(r[l[1].Pos:l[1].End]); s != "ls -l > out" {
		t.Errorf("span 1 = %q", s)
	}
}

func TestParseBlank(t *testing.T) {
	for _, in := range []string{``, `;`, `a;`, `a;;b`, "\n\n"} {
		if _, err := parse(t, in); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{`| a`, `a |`, `a &&`, `&& a`, `& a`, `a > `, `> f`, `a | | b`} {
		if _, err := parse(t, in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestParseCompoundRoundTrip(t *testing.T) {
	for _, in := range []string{
		`if a; then b; elif c; then d; else e; fi`,
		`while a; do b; c; done`,
		`until a; do b; done`,
		`for x in 1 2 "3 4"; do echo $x; done`,
		`for x; do echo $x; done`,
		`{ a; b & }`,
		`f() { a | b; }`,
		`! a && ! b`,
		`((i += 1))`,
		`if a; then for x in y; do { b; }; done; fi > out`,
	} {
		l, err := parse(t, in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		again, err := parse(t, l.String())
		if err != nil || again.String() != l.String() {
			t.Errorf("%q: round trip %q -> %v %q", in, l.String(), err, again.String())
		}
	}
}

func TestParseIncomplete(t *testing.T) {
	for _, in := range []string{`if a; then b`, `while a`, `for x in a`, `{ a;`, `f() {`, `a |`, `a &&`, `if a; then b; else`} {
		if _, err := parse(t, in); err != ErrIncomplete {
			t.Errorf("%q: got %v, want ErrIncomplete", in, err)
		}
	}
}

func TestParseFuncForms(t *testing.T) {
	for _, in := range []string{`f() { a; }`, `f () { a; }`, `function f { a; }`, `function f() { a; }`, "f()\n{\n a\n}"} {
		l, err := parse(t, in)
		if err != nil || l[0].Pipes[0][0].Compound == nil || l[0].Pipes[0][0].Compound.Name != "f" {
			t.Errorf("%q: %v %+v", in, err, l)
		}
	}
}
