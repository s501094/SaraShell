package shell

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	magenta = "\033[35m"
	dim     = "\033[2m"
)

// Prompt returns the prompt: a sara_prompt function's output if one is
// defined, else
//
//	user@host:~/dir (branch*) 4.2s $
//
// The git part reads .git directly; whether the tree is dirty comes from
// a background `git status`, and OnPromptChange is called when it changes
// so the editor can redraw. The $ is red after a failing command.
func (s *Shell) Prompt() string {
	if fn, ok := s.funcs["sara_prompt"]; ok {
		return s.customPrompt(fn)
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "?"
	}
	short := cwd
	if s.home != "" && (cwd == s.home || strings.HasPrefix(cwd, s.home+"/")) {
		short = "~" + cwd[len(s.home):]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s%s@%s%s%s:%s%s%s", green, s.userName, reset, blue, s.hostName, reset, yellow, short, reset)
	if g := s.gitPrompt(cwd, true); g != "" {
		fmt.Fprintf(&b, " %s(%s)%s", magenta, g, reset)
	}
	if d := s.LastDuration; d >= 3*time.Second {
		fmt.Fprintf(&b, " %s%s%s", yellow, formatDuration(d), reset)
	}
	mark := "$"
	if s.LastStatus != 0 {
		mark = red + "$" + reset
	}
	b.WriteString(mark + " ")
	return b.String()
}

// SetDuration records how long the last command took, for the prompt and
// $CMD_DURATION (milliseconds, like fish).
func (s *Shell) SetDuration(d time.Duration) {
	s.LastDuration = d
	s.vars["CMD_DURATION"] = strconv.FormatInt(d.Milliseconds(), 10)
	s.git.commandRan()
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	d = d.Round(time.Second)
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// customPrompt runs sara_prompt in-process and returns what it printed.
// $? is preserved so the function can show it.
func (s *Shell) customPrompt(fn *funcDef) string {
	r, w, err := os.Pipe()
	if err != nil {
		return "$ "
	}
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		io.CopyN(&buf, r, 64*1024)
		close(done)
	}()
	status, oldIO := s.LastStatus, s.io
	s.io = stdio{in: s.base().in, out: w, err: s.base().err}
	s.callFunc(fn, []string{"sara_prompt"}, nil)
	s.io, s.LastStatus, s.flow = oldIO, status, flowNone
	w.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second): // something kept the pipe open
	}
	r.Close()
	out := strings.TrimRight(buf.String(), "\n")
	if out == "" {
		return "$ "
	}
	return out
}

// builtinPromptGit prints "branch*"-style git status for the current
// directory, for use in sara_prompt. Prints nothing outside a repo.
func builtinPromptGit(s *Shell, _ []string, std stdio) int {
	cwd, err := os.Getwd()
	if err != nil {
		return 1
	}
	g := s.gitPrompt(cwd, false)
	if g == "" {
		return 1
	}
	fmt.Fprintln(std.out, g)
	return 0
}

// ---- git status ----

// gitState caches whether the current repo is dirty. Dirty checks run in
// the background (git status can take seconds on big repos or under
// WSL's /mnt/c) and are redone after every command.
type gitState struct {
	mu        sync.Mutex
	root      string // repo the cache is for
	dirty     int    // -1 unknown, 0 clean, 1 dirty
	gen       int    // bumped after every command
	doneGen   int    // gen the cached result was computed for
	running   bool
	noGit     bool // git binary not found
	checkedGB bool
	notify    func()
}

func (g *gitState) commandRan() {
	g.mu.Lock()
	g.gen++
	g.mu.Unlock()
}

// gitPrompt returns "branch", "branch*" (dirty), "branch|rebase", ... or
// "" outside a repository. With async, the dirty marker comes from the
// cache and a refresh is started if needed; otherwise git runs now.
func (s *Shell) gitPrompt(cwd string, async bool) string {
	root, gitDir := findGitDir(cwd)
	if root == "" {
		return ""
	}
	branch := readBranch(gitDir)
	if branch == "" {
		return ""
	}
	switch {
	case exists(filepath.Join(gitDir, "rebase-merge")), exists(filepath.Join(gitDir, "rebase-apply")):
		branch += "|rebase"
	case exists(filepath.Join(gitDir, "MERGE_HEAD")):
		branch += "|merge"
	}
	var dirty int
	if async {
		dirty = s.git.dirtyAsync(root, s.OnPromptChange)
	} else {
		dirty = gitDirty(root, 2*time.Second)
	}
	if dirty == 1 {
		branch += "*"
	}
	return branch
}

func (g *gitState) dirtyAsync(root string, notify func()) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.checkedGB {
		_, err := exec.LookPath("git")
		g.noGit, g.checkedGB = err != nil, true
	}
	if g.noGit {
		return -1
	}
	if g.root != root { // switched repos: the old answer doesn't apply
		g.root, g.dirty, g.doneGen = root, -1, -1
	}
	if !g.running && g.doneGen != g.gen {
		g.running = true
		gen := g.gen
		go func() {
			d := gitDirty(root, 10*time.Second)
			g.mu.Lock()
			changed := false
			if g.root == root {
				changed = g.dirty != d
				g.dirty, g.doneGen = d, gen
			}
			g.running = false
			g.mu.Unlock()
			if changed && notify != nil {
				notify()
			}
		}()
	}
	return g.dirty
}

// wait blocks until no background check is running (for tests).
func (g *gitState) wait() {
	for {
		g.mu.Lock()
		r := g.running
		g.mu.Unlock()
		if !r {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// gitDirty runs git status: 1 if anything is modified, staged or
// untracked, 0 if clean, -1 if it failed or timed out.
func gitDirty(root string, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain", "--ignore-submodules=dirty")
	// Don't take index.lock just to show a prompt.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return -1
	}
	if len(bytes.TrimSpace(out)) > 0 {
		return 1
	}
	return 0
}

// findGitDir walks up from dir to the repository root. It returns the root
// and the git directory (.git, or where a .git file points for worktrees
// and submodules).
func findGitDir(dir string) (root, gitDir string) {
	for {
		p := filepath.Join(dir, ".git")
		if fi, err := os.Stat(p); err == nil {
			if fi.IsDir() {
				return dir, p
			}
			if data, err := os.ReadFile(p); err == nil {
				if target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: "); ok {
					if !filepath.IsAbs(target) {
						target = filepath.Join(dir, target)
					}
					return dir, target
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ""
		}
		dir = parent
	}
}

// readBranch returns the checked-out branch, or a short commit id when
// HEAD is detached.
func readBranch(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		return printable(strings.TrimPrefix(ref, "refs/heads/"), 64)
	}
	if len(head) >= 7 {
		return printable(head[:7], 7)
	}
	return ""
}

// printable drops control characters (a cloned repo controls .git/HEAD,
// and escape sequences in it must not reach the terminal) and caps the
// length.
func printable(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			continue
		}
		if n++; n > max {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
