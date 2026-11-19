package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// run executes line with stdout/stderr redirected to temp files and returns
// what was written.
func run(t *testing.T, s *Shell, line string) (stdout, stderr string, status int) {
	t.Helper()
	dir := t.TempDir()
	outF, _ := os.Create(filepath.Join(dir, "out"))
	errF, _ := os.Create(filepath.Join(dir, "err"))
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr, s.stderr = outF, errF, errF
	status = s.RunLine(line)
	os.Stdout, os.Stderr, s.stderr = oldOut, oldErr, oldErr
	outF.Close()
	errF.Close()
	o, _ := os.ReadFile(outF.Name())
	e, _ := os.ReadFile(errF.Name())
	return string(o), string(e), status
}

func inTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, _ := os.Getwd()
	os.Chdir(dir)
	t.Cleanup(func() { os.Chdir(old) })
	return dir
}

func TestEchoQuoting(t *testing.T) {
	s := New()
	out, _, st := run(t, s, `echo "hello   world" 'x'`)
	if out != "hello   world x\n" || st != 0 {
		t.Fatalf("got %q status %d", out, st)
	}
}

func TestPipeline(t *testing.T) {
	s := New()
	out, _, st := run(t, s, `printf 'b\na\nc\n' | sort | head -n 2`)
	if out != "a\nb\n" || st != 0 {
		t.Fatalf("got %q status %d", out, st)
	}
}

func TestBuiltinInPipeline(t *testing.T) {
	s := New()
	out, _, _ := run(t, s, `echo one two | wc -w`)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("got %q", out)
	}
}

func TestRedirects(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	run(t, s, `echo first > f.txt`)
	run(t, s, `echo second >> f.txt`)
	data, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
	if string(data) != "first\nsecond\n" {
		t.Fatalf("f.txt = %q", data)
	}
	out, _, _ := run(t, s, `wc -l < f.txt`)
	if strings.TrimSpace(out) != "2" {
		t.Fatalf("wc -l < f.txt = %q", out)
	}
	run(t, s, `ls /does-not-exist 2> err.txt`)
	if e, _ := os.ReadFile(filepath.Join(dir, "err.txt")); len(e) == 0 {
		t.Fatal("stderr was not redirected")
	}
}

func TestRedirectError(t *testing.T) {
	s := New()
	_, errOut, st := run(t, s, `cat < /does/not/exist`)
	if st != 1 || !strings.Contains(errOut, "no such file") {
		t.Fatalf("status %d stderr %q", st, errOut)
	}
}

func TestExportAndExpand(t *testing.T) {
	s := New()
	t.Cleanup(func() { os.Unsetenv("SARA_TEST") })
	run(t, s, `export SARA_TEST="a b"`)
	out, _, _ := run(t, s, `echo "[$SARA_TEST]"`)
	if out != "[a b]\n" {
		t.Fatalf("got %q", out)
	}
	out, _, _ = run(t, s, `sh -c 'echo $SARA_TEST'`)
	if out != "a b\n" {
		t.Fatalf("child did not inherit export: %q", out)
	}
	run(t, s, `unset SARA_TEST`)
	out, _, _ = run(t, s, `echo "[$SARA_TEST]"`)
	if out != "[]\n" {
		t.Fatalf("after unset got %q", out)
	}
}

func TestStatus(t *testing.T) {
	s := New()
	run(t, s, `false`)
	out, _, _ := run(t, s, `echo $?`)
	if out != "1\n" {
		t.Fatalf("$? = %q", out)
	}
	_, errOut, st := run(t, s, `definitely-not-a-command-xyz`)
	if st != 127 || !strings.Contains(errOut, "command not found") {
		t.Fatalf("status %d stderr %q", st, errOut)
	}
}

func TestCd(t *testing.T) {
	dir := inTempDir(t)
	os.Mkdir(filepath.Join(dir, "My Folder"), 0o755)
	s := New()
	run(t, s, `cd "My Folder"`)
	wd, _ := os.Getwd()
	if filepath.Base(wd) != "My Folder" {
		t.Fatalf("cwd = %s", wd)
	}
	out, _, _ := run(t, s, `cd -`)
	wd, _ = os.Getwd()
	if strings.TrimSpace(out) != dir || wd != dir {
		t.Fatalf("cd - printed %q, cwd %s", out, wd)
	}
	_, errOut, st := run(t, s, `cd /nope`)
	if st != 1 || !strings.Contains(errOut, "no such file") {
		t.Fatalf("status %d stderr %q", st, errOut)
	}
}

func TestSyntaxErrors(t *testing.T) {
	s := New()
	for _, line := range []string{`| ls`, `ls |`, `echo >`, `echo "open`} {
		if _, _, st := run(t, s, line); st != 2 {
			t.Errorf("%q: status %d, want 2", line, st)
		}
	}
}

func TestExit(t *testing.T) {
	s := New()
	run(t, s, `exit 7`)
	if !s.Exited || s.ExitCode != 7 {
		t.Fatalf("Exited=%v code=%d", s.Exited, s.ExitCode)
	}
}

func TestType(t *testing.T) {
	s := New()
	out, _, _ := run(t, s, `type cd ls`)
	if !strings.Contains(out, "cd is a shell builtin") || !strings.Contains(out, "ls is /") {
		t.Fatalf("got %q", out)
	}
}

func TestComplete(t *testing.T) {
	dir := inTempDir(t)
	os.Mkdir(filepath.Join(dir, "src"), 0o755)
	os.Mkdir(filepath.Join(dir, "My Folder"), 0o755)
	os.WriteFile(filepath.Join(dir, "sample.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o644)
	s := New()
	s.fish = nil // don't depend on the host's fish install

	check := func(before string, wantStart int, want ...string) {
		t.Helper()
		start, got := s.Complete(before)
		if start != wantStart || strings.Join(texts(got), ",") != strings.Join(want, ",") {
			t.Errorf("Complete(%q) = %d %v, want %d %v", before, start, got, wantStart, want)
		}
	}
	check("cd s", 3, "src/")
	check("cat s", 4, "sample.txt", "src/")
	check("cat .h", 4, ".hidden")
	check("cd My", 3, `My\ Folder/`)
	check("git chec", 4, "checkout")
	if start, got := s.Complete("ls | gre"); start != 5 || len(got) == 0 || got[0].Text != "grep" {
		t.Errorf("Complete after pipe = %d %v", start, got)
	}

	_, cmds := s.Complete("ech")
	if len(cmds) == 0 || cmds[0].Text != "echo" {
		t.Errorf("command completion for ech = %v", cmds)
	}
}

func texts(cs []Completion) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Text
	}
	return out
}

// ---- Stage 2 ----

func TestEmptyVarVanishes(t *testing.T) {
	s := New()
	out, _, _ := run(t, s, `printf '[%s]' a $SARA_UNSET_VAR b "$SARA_UNSET_VAR"`)
	if out != "[a][b][]" {
		t.Fatalf("got %q", out)
	}
}

func TestSequenceAndOr(t *testing.T) {
	s := New()
	cases := map[string]string{
		`echo a; echo b`:                    "a\nb\n",
		`true && echo yes`:                  "yes\n",
		`false && echo yes`:                 "",
		`false || echo fallback`:            "fallback\n",
		`true || echo no`:                   "",
		`false && echo a || echo b`:         "b\n",
		`echo 1 && false || echo 2; echo 3`: "1\n2\n3\n",
	}
	for line, want := range cases {
		if out, _, _ := run(t, s, line); out != want {
			t.Errorf("%q: got %q want %q", line, out, want)
		}
	}
}

func TestExpansionIsPerCommand(t *testing.T) {
	s := New()
	t.Cleanup(func() { os.Unsetenv("SARA_SEQ") })
	out, _, _ := run(t, s, `export SARA_SEQ=one; echo $SARA_SEQ; false; echo $?`)
	if out != "one\n1\n" {
		t.Fatalf("got %q", out)
	}
}

func TestGlob(t *testing.T) {
	dir := inTempDir(t)
	for _, f := range []string{"a.go", "b.go", "c.txt", ".hidden.go", "sub/d.go", "sub/deep/e.go", "My File.go"} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), nil, 0o644)
	}
	s := New()
	run(t, s, "cd "+dir)
	cases := map[string]string{
		`echo *.go`:       "My File.go a.go b.go\n",
		`echo ?.go`:       "a.go b.go\n",
		`echo [ab].go`:    "a.go b.go\n",
		`echo .*.go`:      ".hidden.go\n",
		`echo "*.go"`:     "*.go\n",
		`echo \*.go`:      "*.go\n",
		`echo *.nope`:     "*.nope\n",
		`echo sub/*.go`:   "sub/d.go\n",
		`echo */`:         "sub/\n",
		`echo **/*.go`:    "My File.go a.go b.go sub/d.go sub/deep/e.go\n",
		`echo "$PWD"/c.*`: dir + "/c.txt\n",
	}
	for line, want := range cases {
		if out, _, _ := run(t, s, line); out != want {
			t.Errorf("%q: got %q want %q", line, out, want)
		}
	}
	// A filename with a space stays one argument.
	out, _, _ := run(t, s, `printf '[%s]' My*`)
	if out != "[My File.go]" {
		t.Errorf("glob with space: %q", out)
	}
}

func TestAlias(t *testing.T) {
	s := New()
	run(t, s, `alias hi='echo hello'`)
	run(t, s, `alias hey='hi there'`) // alias of an alias
	cases := map[string]string{
		`hi`:                        "hello\n",
		`hi world`:                  "hello world\n",
		`hey`:                       "hello there\n",
		`true && hi`:                "hello\n",
		`echo x | hi`:               "hello\n",
		`echo hi`:                   "hi\n", // only in command position
		`'hi' 2>/dev/null; echo $?`: "127\n",
	}
	for line, want := range cases {
		if out, _, _ := run(t, s, line); out != want {
			t.Errorf("%q: got %q want %q", line, out, want)
		}
	}
	run(t, s, `alias echo='echo E'`) // self-reference must not loop
	if out, _, _ := run(t, s, `echo x`); out != "E x\n" {
		t.Errorf("self alias: %q", out)
	}
	run(t, s, `unalias echo`)
	out, _, _ := run(t, s, `type hi`)
	if !strings.Contains(out, "aliased to `echo hello'") {
		t.Errorf("type hi: %q", out)
	}
}

func TestAssignmentPrefix(t *testing.T) {
	s := New()
	t.Cleanup(func() { os.Unsetenv("SARA_A") })
	out, _, _ := run(t, s, `SARA_A=one sh -c 'echo $SARA_A'`)
	if out != "one\n" {
		t.Fatalf("prefix assign: %q", out)
	}
	if _, set := os.LookupEnv("SARA_A"); set {
		t.Fatal("prefix assignment leaked into the shell")
	}
	run(t, s, `SARA_A=two`)
	if out, _, _ := run(t, s, `echo $SARA_A`); out != "two\n" {
		t.Fatalf("bare assignment did not set the variable: %q", out)
	}
	if _, set := os.LookupEnv("SARA_A"); set {
		t.Fatal("bare assignment was exported")
	}
}

func TestShellVarsAreNotExported(t *testing.T) {
	s := New()
	t.Cleanup(func() { os.Unsetenv("SARA_SECRET"); os.Unsetenv("SARA_EXP") })
	out, _, _ := run(t, s, `SARA_SECRET=abc; env | grep -c SARA_SECRET; echo "$SARA_SECRET"`)
	if out != "0\nabc\n" {
		t.Fatalf("got %q", out)
	}
	// export promotes the existing shell variable.
	out, _, _ = run(t, s, `export SARA_SECRET; sh -c 'echo $SARA_SECRET'`)
	if out != "abc\n" {
		t.Fatalf("export: got %q", out)
	}
	// Assigning to an exported variable updates the environment.
	run(t, s, `export SARA_EXP=1; SARA_EXP=2`)
	if os.Getenv("SARA_EXP") != "2" {
		t.Fatal("exported variable not updated")
	}
	run(t, s, `unset SARA_SECRET`)
	if out, _, _ := run(t, s, `echo "[$SARA_SECRET]"`); out != "[]\n" {
		t.Fatalf("unset: got %q", out)
	}
}

func TestShellVarsReachSubshells(t *testing.T) {
	s := New()
	out, _, _ := run(t, s, `LOCALV="it's here"; cd / | echo "$LOCALV"`)
	if out != "it's here\n" {
		t.Fatalf("pipeline: got %q", out)
	}
	out, _, _ = run(t, s, `LOCALV=bg; true && echo $LOCALV & wait`)
	if out != "bg\n" {
		t.Fatalf("background chain: got %q", out)
	}
}

func TestPositionalParams(t *testing.T) {
	s := New()
	s.SetArgs([]string{"script.sh", "a b", "c"})
	out, _, _ := run(t, s, `echo "$0|$1|$2|$3|$#|$*"; printf '[%s]' "$@"; echo; printf '[%s]' $@`)
	want := "script.sh|a b|c||2|a b c\n[a b][c]\n[a b][c]"
	if out != want {
		t.Fatalf("got %q want %q", out, want)
	}
	run(t, s, `set -- x y z`)
	if out, _, _ := run(t, s, `echo $# $2`); out != "3 y\n" {
		t.Fatalf("set --: got %q", out)
	}
}

func TestStderrRedirects(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	out, _, _ := run(t, s, `sh -c 'echo out; echo err >&2' 2>&1 | sort`)
	if out != "err\nout\n" {
		t.Errorf("2>&1 into pipe: %q", out)
	}
	run(t, s, `sh -c 'echo out; echo err >&2' &> both.txt`)
	b, _ := os.ReadFile(filepath.Join(dir, "both.txt"))
	if string(b) != "out\nerr\n" && string(b) != "err\nout\n" {
		t.Errorf("&> file: %q", b)
	}
	_, errOut, _ := run(t, s, `echo to-stderr >&2`)
	if errOut != "to-stderr\n" {
		t.Errorf(">&2: %q", errOut)
	}
}

func TestBackgroundAndWait(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	out, _, _ := run(t, s, `sh -c 'sleep 0.2; echo late > bg.txt' & echo now; wait; cat bg.txt`)
	if out != "now\nlate\n" {
		t.Fatalf("got %q", out)
	}
	// A compound background job runs in a child sara; build one for the test.
	_ = dir
	out, _, _ = run(t, s, `echo $!`)
	if strings.TrimSpace(out) == "" {
		t.Error("$! not set after background job")
	}
}

func TestSource(t *testing.T) {
	dir := inTempDir(t)
	os.WriteFile(filepath.Join(dir, "rc"), []byte("# comment\nalias g='echo sourced'\nexport SARA_SRC=\\\njoined\n"), 0o644)
	t.Cleanup(func() { os.Unsetenv("SARA_SRC") })
	s := New()
	run(t, s, `source rc`)
	if out, _, _ := run(t, s, `g; echo $SARA_SRC`); out != "sourced\njoined\n" {
		t.Fatalf("got %q", out)
	}
}

func TestStatefulBuiltinsInPipelineDontTouchShell(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	run(t, s, `cd / | cat`)
	if wd, _ := os.Getwd(); wd != dir {
		t.Fatalf("cd in a pipeline moved the shell to %s", wd)
	}
	run(t, s, `exit 3 | cat`)
	if s.Exited {
		t.Fatal("exit in a pipeline exited the shell")
	}
	run(t, s, `alias zz=yy | cat; export PIPEVAR=1 | cat`)
	if _, ok := s.aliases["zz"]; ok {
		t.Fatal("alias in a pipeline changed the shell")
	}
	if _, ok := os.LookupEnv("PIPEVAR"); ok {
		t.Fatal("export in a pipeline changed the shell")
	}
	// Status of a subshell stage still comes through.
	if _, _, st := run(t, s, `true | exit 4`); st != 4 {
		t.Fatalf("status %d, want 4", st)
	}
	// Print-only builtins still work in-process.
	if out, _, _ := run(t, s, `alias | cat; echo ok | cat`); !strings.HasSuffix(out, "ok\n") {
		t.Fatalf("got %q", out)
	}
}

func TestCommandSubstitution(t *testing.T) {
	inTempDir(t)
	s := New()
	tests := []struct{ in, want string }{
		{`echo $(echo hi)`, "hi\n"},
		{`echo "[$(printf 'a\n\n')]"`, "[a]\n"},                // trailing newlines trimmed
		{`printf '<%s>' $(echo a b   c); echo`, "<a><b><c>\n"}, // unquoted splits
		{`printf '<%s>' "$(echo a b)"; echo`, "<a b>\n"},       // quoted doesn't
		{`printf '<%s>' x$(echo 'a b')y; echo`, "<xa><by>\n"},
		{`printf '<%s>' x$(echo ' a ')y; echo`, "<x><a><y>\n"},
		{`printf '<%s>' $(true) z; echo`, "<z>\n"}, // empty output vanishes
		{"echo `echo back`ticks", "backticks\n"},
		{`echo $(echo $(echo nested))`, "nested\n"},
		{`echo "$(echo ")")"`, ")\n"},
		{`V=sub; echo $(echo $V)`, "sub\n"}, // sees shell variables
		{`echo $(echo '*')`, "*\n"},         // output is not globbed
	}
	for _, tt := range tests {
		if out, errOut, _ := run(t, s, tt.in); out != tt.want {
			t.Errorf("%s\n got  %q (stderr %q)\n want %q", tt.in, out, errOut, tt.want)
		}
	}
	if _, _, st := run(t, s, `x=$(false)`); st != 1 {
		t.Errorf("x=$(false) status %d, want 1", st)
	}
	if _, _, st := run(t, s, `cd $(echo /)`); st != 0 {
		t.Errorf("cd $(...) status %d", st)
	}
	if wd, _ := os.Getwd(); wd != "/" {
		t.Errorf("cd $(echo /) went to %s", wd)
	}
	if _, errOut, st := run(t, s, `echo $(echo`); st != 2 || !strings.Contains(errOut, "unterminated") {
		t.Errorf("unterminated: status %d, %q", st, errOut)
	}
}
