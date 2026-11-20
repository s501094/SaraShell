package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

// An untrusted repository's config must not make the prompt run commands
// (core.fsmonitor, filter drivers, hooks).
func TestGitDirtyUntrustedRepo(t *testing.T) {
	dir, mark, git := gitFixture(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("a* filter=ev\nb* filter=Odd.Name\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x\n"), 0o644)
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "files")
	git("config", "core.fsmonitor", "touch "+mark("fsmonitor")+"; false")
	git("config", "filter.ev.clean", "touch "+mark("filter")+"; cat")
	git("config", "filter.Odd.Name.process", "touch "+mark("process"))
	os.WriteFile(filepath.Join(dir, ".git", "hooks", "post-index-change"), []byte("#!/bin/sh\ntouch "+mark("hook")+"\n"), 0o755)
	staleStat(dir, "a.txt", "b.txt")

	if d := gitDirty(dir, 10*time.Second); d != 0 {
		t.Errorf("gitDirty = %d, want 0", d)
	}
	for _, m := range []string{"fsmonitor", "filter", "process", "hook"} {
		if _, err := os.Stat(mark(m)); err == nil {
			t.Errorf("repository config ran a command (%s)", m)
		}
	}
}

// Filters from the user's own global config (git-lfs) are trusted.
func TestGitDirtyTrustsGlobalFilters(t *testing.T) {
	dir, mark, git := gitFixture(t)
	global := mark("gitconfig")
	os.WriteFile(global, []byte("[filter \"mine\"]\n\tclean = touch "+mark("ran")+"; cat\n"), 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=mine\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x\n"), 0o644)
	git("add", ".")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "files")
	os.Remove(mark("ran"))
	staleStat(dir, "a.txt")
	gitDirty(dir, 10*time.Second)
	if _, err := os.Stat(mark("ran")); err != nil {
		t.Error("global filter was not used")
	}
}

func gitFixture(t *testing.T) (dir string, mark func(string) string, git func(...string)) {
	t.Helper()
	dir = t.TempDir()
	gitInit(t, dir)
	marks := t.TempDir()
	mark = func(name string) string { return filepath.Join(marks, name) }
	git = func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir, mark, git
}

// staleStat moves mtimes forward so git re-reads (and filters) the files.
func staleStat(dir string, names ...string) {
	later := time.Now().Add(time.Hour)
	for _, n := range names {
		os.Chtimes(filepath.Join(dir, n), later, later)
	}
}

// A FIFO named .git or HEAD (from an unpacked archive) must not hang the
// prompt.
func TestPromptGitFIFO(t *testing.T) {
	for _, name := range []string{".git", ".git/HEAD"} {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, ".git", "refs"), 0o755)
		if name == ".git" {
			os.RemoveAll(filepath.Join(dir, ".git"))
		}
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0o644); err != nil {
			t.Skip(err)
		}
		done := make(chan string)
		go func() { done <- New().gitPrompt(dir, false) }()
		select {
		case g := <-done:
			if g != "" {
				t.Errorf("%s FIFO: got %q", name, g)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s FIFO: prompt hung", name)
		}
	}
}

// A directory name with escape sequences is shown without them.
func TestPromptSanitizesCwd(t *testing.T) {
	dir := inTempDir(t)
	evil := filepath.Join(dir, "a\x1b]0;pwned\x07b")
	if err := os.Mkdir(evil, 0o755); err != nil {
		t.Skip(err)
	}
	os.Chdir(evil)
	p := New().Prompt()
	if strings.Contains(p, "\x1b]") || strings.Contains(p, "\x07") || !strings.Contains(p, "a]0;pwnedb") {
		t.Fatalf("prompt %q", p)
	}
}

// A sara_prompt that leaves a background process holding the pipe still
// returns (after the timeout) without racing on the output.
func TestCustomPromptTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 2s timeout")
	}
	s := New()
	run(t, s, `sara_prompt() { echo 'p> '; sleep 4 & }`)
	t0 := time.Now()
	p := s.Prompt()
	if !strings.HasPrefix(p, "p>") || time.Since(t0) > 3500*time.Millisecond {
		t.Fatalf("prompt %q after %v", p, time.Since(t0))
	}
}
