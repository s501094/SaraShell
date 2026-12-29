package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/s501094/SaraShell/internal/lexer"
)

// canonWord renders a word so that equivalent spellings compare equal:
// adjacent literals merge, and quoting only matters for glob/tilde chars.
func canonWord(w lexer.Word) string {
	var b strings.Builder
	for _, p := range w {
		switch p.Kind {
		case lexer.Lit:
			for _, c := range p.Text {
				if p.Quoted && strings.ContainsRune("*?[", c) {
					fmt.Fprintf(&b, "\\%c", c)
				} else if c == '\\' {
					b.WriteString(`\\`)
				} else {
					b.WriteRune(c)
				}
			}
		default:
			fmt.Fprintf(&b, "{%d,%v,%q}", p.Kind, p.Quoted, p.Text)
		}
	}
	return b.String()
}

func dumpList(b *strings.Builder, l List) {
	b.WriteString("[")
	for _, ao := range l {
		fmt.Fprintf(b, "AO(bg=%v ops=%v bang=%v", ao.Background, ao.Ops, ao.Bang)
		for _, p := range ao.Pipes {
			b.WriteString(" P(")
			for _, c := range p {
				dumpCmd(b, c)
			}
			b.WriteString(")")
		}
		b.WriteString(")")
	}
	b.WriteString("]")
}

func dumpCmd(b *strings.Builder, c Command) {
	b.WriteString("C(")
	for _, w := range c.Words {
		fmt.Fprintf(b, "%q ", canonWord(w))
	}
	for _, r := range c.Redirs {
		fmt.Fprintf(b, "R%d>%q ", r.Kind, canonWord(r.Target))
	}
	if k := c.Compound; k != nil {
		fmt.Fprintf(b, "K%d var=%q in=%v else=%v name=%q expr=%q ", k.Kind, k.Var, k.HasIn, k.HasElse, k.Name, k.Expr)
		for _, w := range k.Words {
			fmt.Fprintf(b, "%q ", canonWord(w))
		}
		for _, l := range k.Conds {
			dumpList(b, l)
		}
		for _, l := range k.Bodies {
			dumpList(b, l)
		}
		dumpList(b, k.Else)
		if k.Func != nil {
			dumpCmd(b, *k.Func)
		}
	}
	b.WriteString(")")
}

func dump(l List) string {
	var b strings.Builder
	dumpList(&b, l)
	return b.String()
}

// FuzzRoundTrip checks that parsing never panics and that String() output
// (used to re-run functions and background chains in a child sara) parses
// back to the same program.
func FuzzRoundTrip(f *testing.F) {
	for _, s := range []string{
		"echo hi", "a=1 b='x y' cmd \"$@\" > out 2>&1 &", "if a; then b; elif c; then d; else e; fi",
		"while ! x; do break 2; done < f", "for i in a $b \"c d\"; do echo $i; done",
		"f() { local n=$1; return $((n+1)); }", "{ a | b && c || d; } >> log", "((i++)) && echo $(( 2**3 ))",
		"echo `date` $(ls 'x)') \"$(echo \")\")\"", "until false; do :; done", "function g { echo; }",
		"echo a\\ b 'it'\\''s' ~/x", "cmd &>/dev/null; echo $?", "echo \"${HOME}x\" $#  $*",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		toks, err := lexer.Lex(src)
		if err != nil {
			return
		}
		l, err := Parse(toks)
		if err != nil {
			return
		}
		out := l.String()
		toks2, err := lexer.Lex(out)
		if err != nil {
			t.Fatalf("String() of %q = %q does not lex: %v", src, out, err)
		}
		l2, err := Parse(toks2)
		if err != nil {
			t.Fatalf("String() of %q = %q does not parse: %v", src, out, err)
		}
		if d1, d2 := dump(l), dump(l2); d1 != d2 {
			t.Fatalf("round trip changed program:\n src %q\n out %q\n %s\n %s", src, out, d1, d2)
		}
	})
}
