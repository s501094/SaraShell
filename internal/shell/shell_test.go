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

	check := func(before string, wantStart int, want ...string) {
		t.Helper()
		start, got := s.Complete(before)
		if start != wantStart || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("Complete(%q) = %d %v, want %d %v", before, start, got, wantStart, want)
		}
	}
	check("cd s", 3, "src/")
	check("cat s", 4, "sample.txt", "src/")
	check("cat .h", 4, ".hidden")
	check("cd My", 3, `My\ Folder/`)
	check("git chec", 4, "checkout")
	if start, got := s.Complete("ls | gre"); start != 5 || len(got) == 0 || got[0] != "grep" {
		t.Errorf("Complete after pipe = %d %v", start, got)
	}

	_, cmds := s.Complete("ech")
	if len(cmds) == 0 || cmds[0] != "echo" {
		t.Errorf("command completion for ech = %v", cmds)
	}
}
