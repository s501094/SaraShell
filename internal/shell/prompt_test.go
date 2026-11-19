package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitInit(t *testing.T, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "trunk"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func TestPromptGit(t *testing.T) {
	dir := inTempDir(t)
	s := New()
	if p := s.Prompt(); strings.Contains(p, "(") {
		t.Fatalf("git info outside a repo: %q", p)
	}
	gitInit(t, dir)
	notified := make(chan struct{}, 4)
	s.OnPromptChange = func() { notified <- struct{}{} }

	s.Prompt()
	s.git.wait()
	if p := stripANSI(s.Prompt()); !strings.Contains(p, "(trunk)") {
		t.Fatalf("clean repo: %q", p)
	}
	os.WriteFile(filepath.Join(dir, "new.txt"), nil, 0o644)
	s.SetDuration(0) // a command ran: the cache is stale
	s.Prompt()
	s.git.wait()
	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("no redraw requested after the repo became dirty")
	}
	if p := stripANSI(s.Prompt()); !strings.Contains(p, "(trunk*)") {
		t.Fatalf("dirty repo: %q", p)
	}
	os.Mkdir("sub", 0o755)
	os.Chdir("sub")
	if p := stripANSI(s.Prompt()); !strings.Contains(p, "(trunk*)") {
		t.Fatalf("subdirectory: %q", p)
	}
	if out, _, _ := run(t, s, `prompt_git`); out != "trunk*\n" {
		t.Fatalf("prompt_git: %q", out)
	}
}

func TestPromptDetachedAndHostileHead(t *testing.T) {
	dir := inTempDir(t)
	os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("0123456789abcdef\n"), 0o644)
	if b := readBranch(filepath.Join(dir, ".git")); b != "0123456" {
		t.Fatalf("detached: %q", b)
	}
	os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/evil\x1b]0;pwned\x07name\n"), 0o644)
	if b := readBranch(filepath.Join(dir, ".git")); strings.ContainsAny(b, "\x1b\x07") {
		t.Fatalf("control characters reached the prompt: %q", b)
	}
}

func TestPromptDuration(t *testing.T) {
	inTempDir(t)
	s := New()
	s.SetDuration(4200 * time.Millisecond)
	if p := stripANSI(s.Prompt()); !strings.Contains(p, " 4.2s") {
		t.Fatalf("got %q", p)
	}
	if out, _, _ := run(t, s, `echo $CMD_DURATION`); out != "4200\n" {
		t.Fatalf("CMD_DURATION %q", out)
	}
	s.SetDuration(time.Second)
	if p := stripANSI(s.Prompt()); strings.Contains(p, "s $") {
		t.Fatalf("short command shows a duration: %q", p)
	}
	if got := formatDuration(125 * time.Second); got != "2m05s" {
		t.Fatalf("formatDuration: %q", got)
	}
}

func TestCustomPrompt(t *testing.T) {
	inTempDir(t)
	s := New()
	run(t, s, `sara_prompt() { echo "[$?] my> "; }`)
	run(t, s, `false`)
	if p := s.Prompt(); p != "[1] my> " {
		t.Fatalf("got %q", p)
	}
	if s.LastStatus != 1 {
		t.Fatal("custom prompt clobbered $?")
	}
}
