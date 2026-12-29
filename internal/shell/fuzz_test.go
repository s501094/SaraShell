package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/s501094/SaraShell/internal/lexer"
)

// Arithmetic must never panic or hang, whatever the expression.
func FuzzArith(f *testing.F) {
	for _, s := range []string{"1+2*3", "x=5, y=x**2", "a ? b : c/0", "2**62 << 3", "-(-9223372036854775807-1) / -1",
		"((1)) && i++ || --j", "0x1f % 07", "~!x ^ y | z & w", "a += b -= c <<= 2"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		if strings.ContainsAny(expr, "$`") { // would run commands
			return
		}
		s := New()
		done := make(chan struct{})
		go func() { s.arith(expr); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("arith(%q) hung", expr)
		}
	})
}

// Highlighting runs on every keystroke: it must not panic and must give
// one role per rune.
func FuzzHighlight(f *testing.F) {
	for _, s := range []string{"echo $(ls 'a b') `x` \"$y\" > f 2>&1 &", "for i in 1 2; do ((i++)); done", "f() { :; }", "${", "\"$(", "'"} {
		f.Add(s)
	}
	s := New()
	f.Fuzz(func(t *testing.T, line string) {
		roles := s.highlightRoles(line)
		if len(roles) != len([]rune(line)) {
			t.Fatalf("%q: %d roles for %d runes", line, len(roles), len([]rune(line)))
		}
		s.Highlight(line)
	})
}

// shellQuote output is what the subshell prelude uses for variable values:
// it must always lex back to exactly one literal word.
func FuzzShellQuote(f *testing.F) {
	for _, s := range []string{"", "a b", "it's", "$(id)", "`id`", "\\", "\n;&|", "'\"'"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		toks, err := lexer.Lex("x=" + shellQuote(v))
		if err != nil || len(toks) != 1 {
			t.Fatalf("%q: %d tokens, %v", v, len(toks), err)
		}
		var b strings.Builder
		for _, p := range toks[0].Word {
			if p.Kind != lexer.Lit {
				t.Fatalf("%q: non-literal part %+v", v, p)
			}
			b.WriteString(p.Text)
		}
		if got := b.String(); got != "x="+v {
			t.Fatalf("%q came back as %q", v, got)
		}
	})
}
