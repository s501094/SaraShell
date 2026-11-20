package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScripting(t *testing.T) {
	inTempDir(t)
	tests := []struct{ in, want string }{
		// if / elif / else
		{`if true; then echo yes; fi`, "yes\n"},
		{`if false; then echo a; elif true; then echo b; else echo c; fi`, "b\n"},
		{`if false; then echo a; else echo c; fi`, "c\n"},
		{"if true\nthen\n  echo multi\nfi", "multi\n"},
		{`if ! false; then echo negated; fi`, "negated\n"},
		// loops
		{`for x in a b c; do echo $x; done`, "a\nb\nc\n"},
		{`for f in $(echo 1 2); do echo "<$f>"; done`, "<1>\n<2>\n"},
		{`i=0; while [ $i -lt 3 ]; do echo $i; i=$((i+1)); done`, "0\n1\n2\n"},
		{`i=0; until [ $i -ge 2 ]; do echo $i; i=$((i+1)); done`, "0\n1\n"},
		{`for i in 1 2 3 4; do if [ $i = 3 ]; then break; fi; echo $i; done`, "1\n2\n"},
		{`for i in 1 2 3; do if [ $i = 2 ]; then continue; fi; echo $i; done`, "1\n3\n"},
		{`for a in 1 2; do for b in x y; do if [ $b = y ]; then continue 2; fi; echo $a$b; done; done`, "1x\n2x\n"},
		{`for a in 1 2; do for b in x y; do break 2; done; echo no; done; echo out`, "out\n"},
		{`for i in a b; do echo $i; done | sort -r`, "b\na\n"},
		{`for x in 1 2; do echo $x; done > out.txt; cat out.txt`, "1\n2\n"},
		// groups
		{`{ echo a; echo b; } | wc -l`, "2\n"},
		{`{ echo one; echo two; } > g.txt; cat g.txt`, "one\ntwo\n"},
		// functions
		{`greet() { echo "hi $1 ($#)"; }; greet bob x`, "hi bob (2)\n"},
		{`function f { echo kw; }; f`, "kw\n"},
		{`f() { return 3; echo no; }; f; echo $?`, "3\n"},
		{`f() { for i in 1 2 3; do if [ $i = 2 ]; then return 7; fi; done; }; f; echo $?`, "7\n"},
		{`x=global; f() { local x=inner; echo $x; }; f; echo $x`, "inner\nglobal\n"},
		{`f() { g=set_in_f; }; f; echo $g`, "set_in_f\n"},
		{`f() { echo "$@"; }; f a "b c"`, "a b c\n"},
		{`fact() { if [ $1 -le 1 ]; then echo 1; else echo $(( $1 * $(fact $(($1-1))) )); fi; }; fact 5`, "120\n"},
		{`up() { tr a-z A-Z; }; echo shout | up`, "SHOUT\n"},
		{`f() { echo $1; }; f "$(echo sub)"`, "sub\n"},
		{`set -- p q; f() { echo $1; }; f inner; echo $1`, "inner\np\n"},
		// arithmetic
		{`echo $((1 + 2 * 3)) $(( (1+2)*3 )) $((7 / 2)) $((7 % 3)) $((2 ** 10))`, "7 9 3 1 1024\n"},
		{`x=5; echo $((x * 2)) $(($x + 1)) $((x > 3 && x < 10)) $((x == 5 ? 100 : 200))`, "10 6 1 100\n"},
		{`i=1; ((i++)); ((i += 10)); echo $i`, "12\n"},
		{`if ((3 > 2)); then echo gt; fi`, "gt\n"},
		{`echo $((0x10 + 010))`, "24\n"},
		{`x=0; echo $(( x || (y=5) )); echo "[$y]"`, "1\n[5]\n"},
		{`x=1; echo $(( x || (y=5) )); echo "[$y]"`, "1\n[]\n"}, // short-circuit
		// test
		{`[ -d . ] && echo dir; [ -f nope ] || echo nofile`, "dir\nnofile\n"},
		{`[ abc = abc ] && [ 2 -gt 1 ] && [ -n x ] && [ -z "" ] && echo ok`, "ok\n"},
		{`test ! -e nope -a 1 -eq 1 && echo combined`, "combined\n"},
		{`[ \( 1 -eq 2 \) -o 3 -eq 3 ] && echo parens`, "parens\n"},
		// read
		{`printf 'a b c\n' | { read x y; echo "[$x][$y]"; }`, "[a][b c]\n"},
		{`printf 'l1\nl2\n' > in.txt; while read line; do echo "got $line"; done < in.txt`, "got l1\ngot l2\n"},
		{`printf 'no newline' | { read -r x; echo "$? $x"; }`, "1 no newline\n"},
		// shift
		{`set -- a b c; shift; echo $1 $#; shift 2; echo $#`, "b 2\n0\n"},
		// misc
		{`: ; echo colon`, "colon\n"},
		{`type if`, "if is a shell keyword\n"},
		{`f() { echo x; }; f &` + "\n" + `wait`, "x\n"},
	}
	for _, tt := range tests {
		s := New()
		out, errOut, _ := run(t, s, tt.in)
		if out != tt.want {
			t.Errorf("%s\n got  %q (stderr %q)\n want %q", tt.in, out, errOut, tt.want)
		}
	}
}

func TestScriptErrors(t *testing.T) {
	for _, in := range []string{
		`if true; then fi`, `fi`, `done`, `for 1x in a; do echo; done`,
		`f() echo x`, `while true do echo; done x`, `{ }`,
	} {
		s := New()
		if _, _, st := run(t, s, in); st != 2 {
			t.Errorf("%q: status %d, want 2 (syntax error)", in, st)
		}
	}
	s := New()
	if _, e, st := run(t, s, `echo $((1/0))`); st != 1 || !strings.Contains(e, "division by zero") {
		t.Errorf("1/0: status %d %q", st, e)
	}
	if _, e, st := run(t, s, `break`); st != 1 || !strings.Contains(e, "only meaningful in a loop") {
		t.Errorf("break outside loop: %d %q", st, e)
	}
	if _, _, st := run(t, s, `return`); st != 1 {
		t.Errorf("return outside function: %d", st)
	}
	if _, e, _ := run(t, s, `f() { f; }; f`); !strings.Contains(e, "nesting") {
		t.Errorf("infinite recursion not stopped: %q", e)
	}
}

func TestIncomplete(t *testing.T) {
	s := New()
	for _, in := range []string{`if true; then`, `for x in a b; do echo`, `ls |`, `a &&`,
		`echo "open`, `echo $(ls`, `f() {`, "echo a \\", `while true`} {
		if !s.Incomplete(in) {
			t.Errorf("%q should be incomplete", in)
		}
	}
	for _, in := range []string{`if true; then echo; fi`, `echo hi`, `fi`, `echo \\`, ``} {
		if s.Incomplete(in) {
			t.Errorf("%q should be complete", in)
		}
	}
}

func TestScriptFileMultiLine(t *testing.T) {
	dir := inTempDir(t)
	script := `#!/usr/bin/env sara
# count down
n=$1
while [ $n -gt 0 ]; do
  echo "n=$n"
  n=$((n - 1))
done
check() {
  if [ "$1" = ok ]; then
    return 0
  fi
  return 1
}
check ok && echo passed
long=$(echo one \
  two)
echo $long
`
	path := filepath.Join(dir, "count.sh")
	os.WriteFile(path, []byte(script), 0o755)
	s := New()
	s.SetArgs([]string{path, "2"})
	out, errOut, _ := run(t, s, "source "+path)
	if want := "n=2\nn=1\npassed\none two\n"; out != want {
		t.Fatalf("got %q (stderr %q) want %q", out, errOut, want)
	}
}

func TestReturnFromSource(t *testing.T) {
	dir := inTempDir(t)
	os.WriteFile(filepath.Join(dir, "r.sh"), []byte("echo before\nreturn 4\necho after\n"), 0o644)
	s := New()
	out, _, st := run(t, s, "source r.sh; echo $?")
	if out != "before\n4\n" || st != 0 {
		t.Fatalf("got %q status %d", out, st)
	}
}

func TestAliasAfterKeyword(t *testing.T) {
	s := New()
	s.aliases["say"] = "echo said"
	out, _, _ := run(t, s, `if true; then say x; fi; for i in 1; do say $i; done`)
	if out != "said x\nsaid 1\n" {
		t.Fatalf("got %q", out)
	}
}

func TestInterruptStopsLoop(t *testing.T) {
	s := New()
	s.Interrupt()
	out, _, _ := run(t, s, `for i in 1 2 3; do echo $i; done`)
	if out != "" {
		t.Fatalf("loop ran while interrupted: %q", out)
	}
}

// Variable names are written unquoted into subshell scripts: one that
// isn't a valid identifier must never be created.
func TestNoInvalidVarNames(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	run(t, s, `: $(( ++${a;touch pwned} + "" )); : $(( ${b;touch pwned}++ + "" )); f() { :; }; f | cat`)
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("command injected through a variable name")
	}
	for n := range s.vars {
		if !validName(n) {
			t.Errorf("invalid variable name %q", n)
		}
	}
}

// Absurd nesting is an error, not a stack overflow that kills the shell.
func TestDeepNesting(t *testing.T) {
	s := New()
	for _, src := range []string{
		"echo $((" + strings.Repeat("(", 100000) + "1" + strings.Repeat(")", 100000) + "))",
		strings.Repeat("{ ", 100000) + "echo x; " + strings.Repeat("}; ", 100000),
		"f() { " + strings.Repeat("if true; then ", 900) + "f" + strings.Repeat("; fi", 900) + "; }; f",
	} {
		out, _, st := run(t, s, src)
		if st == 0 || out != "" {
			t.Errorf("nesting %.20q...: status %d, out %q", src, st, out)
		}
	}
	if out, _, _ := run(t, s, "echo $(("+strings.Repeat("(", 500)+"1"+strings.Repeat(")", 500)+"))"); out != "1\n" {
		t.Errorf("reasonable nesting failed: %q", out)
	}
}

// Bytes that aren't UTF-8 (Latin-1 file names, binary data) pass through
// variables, subshells and functions unchanged.
func TestNonUTF8Bytes(t *testing.T) {
	dir := inTempDir(t)
	name := "caf\xe9"
	os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644)
	s := New()
	out, _, _ := run(t, s, "v=$(ls); f() { echo \"$v\" | cat; }; f | cat; echo caf\xe9* | cat")
	if want := name + "\n" + name + "\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}
