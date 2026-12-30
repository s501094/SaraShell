package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// With SARA_TEST_MAIN=1 the test binary behaves like sara itself, so the
// tests below can run the whole program, subshells included.
func TestMain(m *testing.M) {
	if os.Getenv("SARA_TEST_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestInvocation(t *testing.T) {
	const alias = "alias ll='echo LL'"
	script := filepath.Join(t.TempDir(), "s.sh")
	if err := os.WriteFile(script, []byte("ll\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, rc, stdin string
		args            []string
		want            string // stdout
		status          int
	}{
		{"-ic loads the rc", alias, "", []string{"-ic", "ll"}, "LL\n", 0},
		{"-lc does not", alias, "", []string{"-lc", "ll"}, "", 127},
		{"piped -i loads the rc", alias, "ll\n", []string{"-i"}, "LL\n", 0},
		{"piped without -i does not", alias, "ll\n", nil, "", 127},
		{"-i script loads the rc", alias, "", []string{"-i", script}, "LL\n", 0},
		{"rc sees the arguments", `echo "rc $0 $1"`, "", []string{"-ic", `echo "cmd $0 $1"`, "name", "a"}, "rc name a\ncmd name a\n", 0},
		{"rc can set arguments", "set -- x y", "", []string{"-ic", "echo $0 $1", "name", "a"}, "name x\n", 0},
		{"interrupt in the rc does not skip the command", `sh -c 'kill -INT $$'`, "", []string{"-ic", "echo ran"}, "ran\n", 0},
		{"exit in the rc wins over a missing script", "exit 42", "", []string{"-i", "nonexistent"}, "", 42},
		{"a lone - reads stdin", "", "echo OK\n", []string{"-"}, "OK\n", 0},
		{"a substitution is never read as options", "echo RC", "", []string{"-c", `x=$(-i); echo "$x st=$?"`}, " st=127\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, ".sararc"), []byte(tt.rc+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], tt.args...)
			cmd.Env = append(os.Environ(), "SARA_TEST_MAIN=1", "HOME="+home)
			cmd.Stdin = strings.NewReader(tt.stdin)
			out, _ := cmd.Output()
			if got := cmd.ProcessState.ExitCode(); string(out) != tt.want || got != tt.status {
				t.Errorf("sara %q printed %q, status %d; want %q, status %d", tt.args, out, got, tt.want, tt.status)
			}
		})
	}
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		args []string
		want options
	}{
		{nil, options{}},
		{[]string{"-l"}, options{args: []string{}}},
		{[]string{"-c", "echo hi", "name", "-l"}, options{hasCommand: true, command: "echo hi", args: []string{"name", "-l"}}},
		{[]string{"-lc", "echo hi"}, options{hasCommand: true, command: "echo hi", args: []string{}}},
		{[]string{"-l", "-i", "-c", "ls"}, options{interactive: true, hasCommand: true, command: "ls", args: []string{}}},
		{[]string{"--login", "-ic", "ls"}, options{interactive: true, hasCommand: true, command: "ls", args: []string{}}},
		{[]string{"-c", "--", "ls"}, options{hasCommand: true, command: "ls", args: []string{}}},
		{[]string{"script.sh", "-c", "x"}, options{args: []string{"script.sh", "-c", "x"}}},
		{[]string{"--", "-odd-name"}, options{args: []string{"-odd-name"}}},
		{[]string{"--", "-"}, options{args: []string{"-"}}},
	}
	for _, tt := range tests {
		got, err := parseArgs(tt.args)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parseArgs(%q) = %+v, %v; want %+v", tt.args, got, err, tt.want)
		}
	}
	for _, args := range [][]string{{"-c"}, {"-lc"}, {"-x"}, {"--nope"}} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%q) succeeded, want an error", args)
		}
	}
}
