package parser

import (
	"testing"

	"github.com/s501094/sara/internal/lexer"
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
