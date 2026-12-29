package shell

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/s501094/SaraShell/internal/lexer"
	"github.com/s501094/SaraShell/internal/parser"
)

// stage is one command of a pipeline: an external process or an in-process
// builtin running in a goroutine.
type stage struct {
	pid     int      // 0 for builtins and stages that never started
	ch      chan int // builtin result
	done    bool
	stopped bool
	status  int
	signal  syscall.Signal // set if the process was killed by a signal
}

// Job is a running or stopped pipeline.
type Job struct {
	ID     int
	Pgid   int // 0 if no external process was started
	Text   string
	stages []*stage
	tmodes *unix.Termios // terminal modes saved when the job stopped
}

func (j *Job) addDone(code int) { j.stages = append(j.stages, &stage{done: true, status: code}) }

func (j *Job) done() bool {
	for _, st := range j.stages {
		if !st.done {
			return false
		}
	}
	return true
}

// settled: every external process has exited or stopped.
func (j *Job) settled() bool {
	for _, st := range j.stages {
		if st.pid != 0 && !st.done && !st.stopped {
			return false
		}
	}
	return true
}

func (j *Job) stopped() bool {
	any := false
	for _, st := range j.stages {
		if st.pid != 0 && !st.done {
			if !st.stopped {
				return false
			}
			any = true
		}
	}
	return any
}

func (j *Job) status() int {
	if len(j.stages) == 0 {
		return 0
	}
	return j.stages[len(j.stages)-1].status
}

func (j *Job) lastPid() int {
	for i := len(j.stages) - 1; i >= 0; i-- {
		if j.stages[i].pid != 0 {
			return j.stages[i].pid
		}
	}
	return 0
}

func (j *Job) update(pid int, ws syscall.WaitStatus) {
	for _, st := range j.stages {
		if st.pid != pid {
			continue
		}
		switch {
		case ws.Stopped():
			st.stopped = true
		case ws.Continued():
			st.stopped = false
		case ws.Exited():
			st.done, st.stopped, st.status = true, false, ws.ExitStatus()
		case ws.Signaled():
			st.done, st.stopped, st.status = true, false, 128+int(ws.Signal())
			st.signal = ws.Signal()
		}
		return
	}
}

// collectBuiltins gathers results from builtin goroutines; with block=false
// it only takes results that are already available.
func (j *Job) collectBuiltins(block bool) {
	for _, st := range j.stages {
		if st.ch == nil || st.done {
			continue
		}
		if block {
			st.status, st.done = <-st.ch, true
			continue
		}
		select {
		case st.status = <-st.ch:
			st.done = true
		default:
		}
	}
}

// startJob starts every command of a pipeline, connected by pipes.
func (s *Shell) startJob(p parser.Pipeline, text string, fg bool) *Job {
	job := &Job{Text: text}
	base := s.base()
	in := base.in
	for i, c := range p {
		out := base.out
		var nextIn *os.File
		if i < len(p)-1 {
			r, w, err := os.Pipe()
			if err != nil {
				s.errorf("pipe: %v", err)
				job.addDone(1)
				break
			}
			out, nextIn = w, r
		}
		// Files the parent closes once the stage has its own copies.
		var owned []*os.File
		if in != base.in {
			owned = append(owned, in)
		}
		if out != base.out {
			owned = append(owned, out)
		}
		std := stdio{in, out, base.err}
		var args, assigns []string
		var err error
		if c.Compound != nil {
			// A compound command in a pipeline runs in a subshell.
			args, err = s.subshellArgv(c.Compound.String())
		} else {
			s.expandFailed = false
			if args, assigns = s.expandCommand(c); s.expandFailed {
				err = errors.New("expansion failed")
			}
		}
		var files []*os.File
		if err == nil {
			files, err = s.applyRedirs(c.Redirs, &std)
		}
		owned = append(owned, files...)
		switch {
		case err != nil:
			closeAll(owned)
			job.addDone(1)
		case len(args) == 0:
			closeAll(owned)
			job.addDone(0)
		default:
			s.startStage(job, args, assigns, std, owned, fg, len(p) > 1)
		}
		in = nextIn
	}
	return job
}

func (s *Shell) startStage(job *Job, args, assigns []string, std stdio, owned []*os.File, fg, inPipeline bool) {
	_, isFunc := s.funcs[args[0]]
	b, isBuiltin := builtins[args[0]]
	switch {
	case isFunc || isBuiltin && inPipeline && !pipeSafe(args):
		// Run it in a child sara so it can't change this shell's state.
		// (Functions only get here as part of a pipeline or background job.)
		argv, err := s.subshellArgv(quoteCommand(assigns, args))
		if err != nil {
			closeAll(owned)
			s.errorf("%s: %v", args[0], err)
			job.addDone(126)
			return
		}
		args, assigns = argv, nil
	case isBuiltin:
		st := &stage{ch: make(chan int, 1)}
		job.stages = append(job.stages, st)
		go func() {
			code := b(s, args, std)
			closeAll(owned)
			st.ch <- code
		}()
		return
	}

	path, err := exec.LookPath(args[0])
	if err != nil {
		closeAll(owned)
		if errors.Is(err, exec.ErrNotFound) {
			fmt.Fprintf(std.err, "%ssara: %s: command not found%s\n", red, args[0], reset)
			job.addDone(127)
		} else {
			s.errorf("%s: %v", args[0], err)
			job.addDone(126)
		}
		return
	}

	var env []string // nil inherits the shell's environment
	if len(assigns) > 0 {
		env = append(os.Environ(), assigns...)
	}
	files := []*os.File{std.in, std.out, std.err}
	sys := &syscall.SysProcAttr{}
	if s.jobControl {
		sys.Setpgid, sys.Pgid = true, job.Pgid
		if fg && job.Pgid == 0 {
			// The child puts its process group in the foreground before
			// exec, so it can never read the terminal before owning it.
			sys.Foreground = true
			sys.Ctty = ttyIndex(&files)
		}
	}
	attr := &os.ProcAttr{Env: env, Files: files, Sys: sys}
	proc, err := s.startProcess(path, args, attr)
	if errors.Is(err, syscall.ENOEXEC) {
		// A file with no #! line. Like bash, run text files as a sara
		// script; explain the ones that can't work that way.
		argv, ok := s.noExecFallback(path, args, std.err)
		if !ok {
			closeAll(owned)
			job.addDone(126)
			return
		}
		proc, err = s.startProcess(argv[0], argv, attr)
	}
	closeAll(owned)
	if err != nil {
		s.errorf("%s: %v", args[0], unwrapPathErr(err))
		job.addDone(126)
		return
	}
	if job.Pgid == 0 {
		job.Pgid = proc.Pid
	}
	job.stages = append(job.stages, &stage{pid: proc.Pid})
	proc.Release() // we reap with wait4 ourselves
}

// startProcess starts a process. If it fails after the child already put
// its process group in the foreground (sys.Foreground: e.g. exec says
// "exec format error"), the terminal belongs to a group that no longer
// exists; take it back, or the shell's next read of the terminal fails
// with EIO.
func (s *Shell) startProcess(path string, argv []string, attr *os.ProcAttr) (*os.Process, error) {
	proc, err := os.StartProcess(path, argv, attr)
	if err != nil && s.jobControl && attr.Sys != nil && attr.Sys.Foreground {
		s.giveTerminal(s.pgid)
		s.setTermios(s.tmodes)
	}
	return proc, err
}

// noExecFallback handles a file the kernel refused to exec (ENOEXEC).
// Text files run as sara scripts, like bash runs them as bash scripts; it
// returns the argv for that. Venv activate scripts, other shells' scripts
// and binaries for another platform get an explanation instead.
func (s *Shell) noExecFallback(path string, args []string, errw *os.File) ([]string, bool) {
	name := args[0]
	base := filepath.Base(path)
	if strings.HasPrefix(strings.ToLower(base), "activate") {
		fmt.Fprintf(errw, "%ssara: %s: activate scripts must be sourced, not run%s\n", red, name, reset)
		fmt.Fprintf(errw, "  try: source %s\n", activateHint(filepath.Join(filepath.Dir(name), base)))
		return nil, false
	}
	if sh := foreignShell(base); sh != "" {
		fmt.Fprintf(errw, "%ssara: %s: this is a %s script with no #! line%s\n", red, name, sh, reset)
		fmt.Fprintf(errw, "  try: %s %s\n", sh, shellQuote(name))
		return nil, false
	}
	if !looksLikeText(path) {
		s.errorf("%s: cannot execute binary file: exec format error", name)
		return nil, false
	}
	self, err := os.Executable()
	if err != nil {
		s.errorf("%s: %v", name, err)
		return nil, false
	}
	// $0 is the script, $1... its arguments.
	return append([]string{self, "-c", ". " + shellQuote(path), path}, args[1:]...), true
}

// activateHint names the activate.sara next to an activate script.
func activateHint(script string) string {
	return shellQuote(filepath.Join(filepath.Dir(script), "activate.sara"))
}

// foreignShell names the shell a script is for, from its extension.
func foreignShell(base string) string {
	switch strings.ToLower(filepath.Ext(base)) {
	case ".fish":
		return "fish"
	case ".csh":
		return "csh"
	case ".ps1":
		return "pwsh"
	case ".nu":
		return "nu"
	case ".zsh":
		return "zsh"
	}
	return ""
}

// looksLikeText reports whether a file's start has no NUL bytes, the test
// bash uses before running a file without #! as a script.
func looksLikeText(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	return bytes.IndexByte(buf[:n], 0) < 0
}

// ttyIndex returns the child fd that refers to the terminal, adding the
// shell's terminal as fd 3 if all three standard streams are redirected.
func ttyIndex(files *[]*os.File) int {
	for i, f := range *files {
		if term.IsTerminal(int(f.Fd())) {
			return i
		}
	}
	*files = append(*files, os.Stdin)
	return 3
}

// waitJob blocks until every external process in the job has exited or
// stopped, then collects builtin results if the job finished.
func (s *Shell) waitJob(job *Job) {
	flags := 0
	if s.jobControl {
		flags = syscall.WUNTRACED
	}
	for !job.settled() {
		target := -job.Pgid
		if !s.jobControl {
			target = 0
			for _, st := range job.stages {
				if st.pid != 0 && !st.done {
					target = st.pid
					break
				}
			}
		}
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(target, &ws, flags, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil { // ECHILD: nothing left to wait for
			for _, st := range job.stages {
				if st.pid != 0 && !st.done {
					st.done = true
				}
			}
			break
		}
		job.update(pid, ws)
	}
	if !job.stopped() {
		job.collectBuiltins(true)
	}
}

// waitForeground waits for a foreground job, then takes the terminal back.
func (s *Shell) waitForeground(job *Job) int {
	s.waitJob(job)
	// If Ctrl+C / Ctrl+\ killed the program, stop any loop running it too,
	// as bash does: otherwise "while true; do sleep 1; done" can't be quit.
	for _, st := range job.stages {
		if st.signal == syscall.SIGINT || st.signal == syscall.SIGQUIT {
			s.Interrupt()
		}
	}
	if s.jobControl && job.Pgid != 0 {
		s.giveTerminal(s.pgid)
		if job.stopped() {
			job.tmodes = s.getTermios()
			s.addJob(job)
			fmt.Fprintf(os.Stderr, "\n[%d]+  Stopped                 %s\n", job.ID, job.Text)
		} else {
			s.removeJob(job)
		}
		s.setTermios(s.tmodes) // undo whatever the program left behind
	}
	if job.stopped() {
		return 128 + int(syscall.SIGTSTP)
	}
	if s.jobControl && job.status() == 128+int(syscall.SIGINT) {
		fmt.Fprintln(os.Stderr)
	}
	return job.status()
}

// launchBackground starts an and-or chain without waiting for it. Chains of
// several pipelines, or pipelines containing builtins, run in a child sara
// so they can be stopped, resumed and killed as one job.
func (s *Shell) launchBackground(ao parser.AndOr, text string) int {
	var job *Job
	if len(ao.Pipes) == 1 && !ao.Bang[0] && !s.needsSubshell(ao.Pipes[0]) {
		job = s.startJob(ao.Pipes[0], text, false)
	} else {
		argv, err := s.subshellArgv(ao.String())
		if err != nil {
			s.errorf("cannot run in background: %v", err)
			return 1
		}
		cmd := parser.Command{}
		for _, a := range argv {
			cmd.Words = append(cmd.Words, lexer.Word{{Kind: lexer.Lit, Text: a, Quoted: true}})
		}
		job = s.startJob(parser.Pipeline{cmd}, text, false)
	}
	if job.Pgid == 0 { // nothing started, e.g. command not found
		return job.status()
	}
	s.addJob(job)
	s.lastBgPid = job.lastPid()
	if s.jobControl {
		fmt.Fprintf(os.Stderr, "[%d] %d\n", job.ID, s.lastBgPid)
	}
	return 0
}

// needsSubshell reports whether a background pipeline contains something
// only a shell can run: a builtin, a function or a compound command.
func (s *Shell) needsSubshell(p parser.Pipeline) bool {
	for _, c := range p {
		if c.Compound != nil {
			return true
		}
		for _, w := range c.Words {
			if _, _, ok := splitAssignment(w); ok {
				continue
			}
			if name, ok := w.Literal(); ok && (builtins[name] != nil || s.funcs[name] != nil) {
				return true
			}
			break
		}
	}
	return false
}

// ReapJobs collects status changes of background jobs without blocking and
// reports finished and newly stopped ones.
func (s *Shell) ReapJobs() {
	for _, job := range append([]*Job(nil), s.jobs...) {
		wasStopped := job.stopped()
		for _, st := range job.stages {
			if st.pid == 0 || st.done {
				continue
			}
			var ws syscall.WaitStatus
			pid, err := syscall.Wait4(st.pid, &ws, syscall.WNOHANG|syscall.WUNTRACED|syscall.WCONTINUED, nil)
			if err == syscall.ECHILD {
				st.done = true
			} else if err == nil && pid == st.pid {
				job.update(pid, ws)
			}
		}
		job.collectBuiltins(false)
		switch {
		case job.done():
			if s.jobControl {
				state := "Done"
				if st := job.status(); st != 0 {
					state = "Exit " + strconv.Itoa(st)
				}
				fmt.Fprintf(os.Stderr, "[%d]   %-22s %s\n", job.ID, state, job.Text)
			}
			s.removeJob(job)
		case job.stopped() && !wasStopped && s.jobControl:
			fmt.Fprintf(os.Stderr, "[%d]+  %-22s %s\n", job.ID, "Stopped", job.Text)
		}
	}
}

func (s *Shell) addJob(job *Job) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for _, j := range s.jobs {
		if j == job {
			return
		}
	}
	job.ID = 1
	for _, j := range s.jobs {
		job.ID = max(job.ID, j.ID+1)
	}
	s.jobs = append(s.jobs, job)
}

func (s *Shell) removeJob(job *Job) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for i, j := range s.jobs {
		if j == job {
			s.jobs = append(s.jobs[:i], s.jobs[i+1:]...)
			return
		}
	}
}

// findJob resolves "", "%2", "2", "%+" or "%vim" to a job.
func (s *Shell) findJob(spec string) (*Job, error) {
	if len(s.jobs) == 0 {
		return nil, errors.New("no current job")
	}
	spec = strings.TrimPrefix(spec, "%")
	if spec == "" || spec == "+" || spec == "%" {
		return s.jobs[len(s.jobs)-1], nil
	}
	if n, err := strconv.Atoi(spec); err == nil {
		for _, j := range s.jobs {
			if j.ID == n {
				return j, nil
			}
		}
		return nil, fmt.Errorf("%%%s: no such job", spec)
	}
	for i := len(s.jobs) - 1; i >= 0; i-- {
		if strings.HasPrefix(s.jobs[i].Text, spec) {
			return s.jobs[i], nil
		}
	}
	return nil, fmt.Errorf("%%%s: no such job", spec)
}

func (s *Shell) continueJob(job *Job) {
	for _, st := range job.stages {
		st.stopped = false
	}
	syscall.Kill(-job.Pgid, syscall.SIGCONT)
}

// HangupJobs is called when sara exits. Stopped jobs get SIGHUP then
// SIGCONT (a stopped process can't act on SIGHUP), as bash does; running
// background jobs are left alone unless all is set, which is used when
// the terminal itself hangs up. Jobs removed with disown are never touched.
//
// It may run on the signal goroutine, so it only reads the job list under
// jobsMu and sends SIGCONT unconditionally instead of checking state.
func (s *Shell) HangupJobs(all bool) {
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()
	for _, j := range s.jobs {
		if j.Pgid == 0 || (!all && !j.stopped()) {
			continue
		}
		syscall.Kill(-j.Pgid, syscall.SIGHUP)
		syscall.Kill(-j.Pgid, syscall.SIGCONT)
	}
}

func (s *Shell) hasStoppedJobs() bool {
	for _, j := range s.jobs {
		if j.stopped() {
			return true
		}
	}
	return false
}

// EnableJobControl puts the shell in its own process group and takes the
// terminal. Call it only for interactive sessions.
func (s *Shell) EnableJobControl() error {
	fd := int(os.Stdin.Fd())
	fg, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	if err != nil {
		return err
	}
	if fg != syscall.Getpgrp() {
		return errors.New("not started in the foreground")
	}
	pid := os.Getpid()
	if syscall.Getpgrp() != pid {
		if err := syscall.Setpgid(0, 0); err != nil {
			return err
		}
	}
	s.ttyFd, s.pgid = fd, pid
	s.giveTerminal(pid)
	s.tmodes = s.getTermios()
	s.jobControl = true
	return nil
}

// giveTerminal makes pgid the terminal's foreground process group. SIGTTOU
// is blocked on this thread so the call works while the shell itself is in
// the background (after a job stops), without ignoring the signal — ignored
// signals would be inherited by every child.
func (s *Shell) giveTerminal(pgid int) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var set, old unix.Sigset_t
	set.Val[0] = 1 << (uint(syscall.SIGTTOU) - 1)
	unix.PthreadSigmask(unix.SIG_BLOCK, &set, &old)
	unix.IoctlSetPointerInt(s.ttyFd, unix.TIOCSPGRP, pgid)
	unix.PthreadSigmask(unix.SIG_SETMASK, &old, nil)
}

// ReclaimTerminal takes the terminal back for the shell, e.g. after a read
// failed with EIO because some other process group was left in the
// foreground. It reports whether it could do anything.
func (s *Shell) ReclaimTerminal() bool {
	if !s.jobControl {
		return false
	}
	s.giveTerminal(s.pgid)
	s.setTermios(s.tmodes)
	return true
}

func (s *Shell) getTermios() *unix.Termios {
	t, err := unix.IoctlGetTermios(s.ttyFd, unix.TCGETS)
	if err != nil {
		return nil
	}
	return t
}

func (s *Shell) setTermios(t *unix.Termios) {
	if t != nil {
		unix.IoctlSetTermios(s.ttyFd, unix.TCSETSW, t)
	}
}
