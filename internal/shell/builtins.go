package shell

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/s501094/SaraShell/internal/parser"
)

type builtin func(s *Shell, args []string, std stdio) int

var builtins map[string]builtin

func init() {
	builtins = map[string]builtin{
		".":          builtinSource,
		":":          func(*Shell, []string, stdio) int { return 0 },
		"[":          builtinTest,
		"break":      loopControl(flowBreak, "break"),
		"continue":   loopControl(flowContinue, "continue"),
		"local":      builtinLocal,
		"read":       builtinRead,
		"return":     builtinReturn,
		"shift":      builtinShift,
		"test":       builtinTest,
		"alias":      builtinAlias,
		"bg":         builtinBg,
		"cd":         builtinCd,
		"echo":       builtinEcho,
		"disown":     builtinDisown,
		"exec":       builtinExec,
		"exit":       builtinExit,
		"export":     builtinExport,
		"false":      func(*Shell, []string, stdio) int { return 1 },
		"fg":         builtinFg,
		"history":    builtinHistory,
		"jobs":       builtinJobs,
		"kill":       builtinKill,
		"prompt_git": builtinPromptGit,
		"pwd":        builtinPwd,
		"set":        builtinSet,
		"source":     builtinSource,
		"true":       func(*Shell, []string, stdio) int { return 0 },
		"type":       builtinType,
		"unalias":    builtinUnalias,
		"unset":      builtinUnset,
		"wait":       builtinWait,
		"z":          builtinZ,
	}
}

// BuiltinNames is used for completion.
func BuiltinNames() []string {
	names := make([]string, 0, len(builtins))
	for n := range builtins {
		names = append(names, n)
	}
	return names
}

func builtinEcho(_ *Shell, args []string, std stdio) int {
	args = args[1:]
	newline := true
	if len(args) > 0 && args[0] == "-n" {
		newline, args = false, args[1:]
	}
	out := strings.Join(args, " ")
	if newline {
		out += "\n"
	}
	fmt.Fprint(std.out, out)
	return 0
}

func builtinExit(s *Shell, args []string, std stdio) int {
	if s.jobControl && !s.exitWarned && s.hasStoppedJobs() {
		fmt.Fprintln(std.err, "There are stopped jobs. Run exit again to quit anyway.")
		s.exitWarned = true
		return 1
	}
	code := s.LastStatus
	if len(args) > 1 {
		n, err := strconv.Atoi(args[1])
		if err != nil {
			fmt.Fprintf(std.err, "sara: exit: %s: numeric argument required\n", args[1])
			n = 2
		}
		code = n
	}
	s.Exited, s.ExitCode = true, code&0xff
	return s.ExitCode
}

func builtinPwd(_ *Shell, _ []string, std stdio) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(std.err, "sara: pwd: %v\n", err)
		return 1
	}
	fmt.Fprintln(std.out, wd)
	return 0
}

func builtinCd(s *Shell, args []string, std stdio) int {
	var target string
	switch {
	case len(args) < 2:
		target = s.home
	case len(args) > 2:
		fmt.Fprintln(std.err, "sara: cd: too many arguments")
		return 1
	case args[1] == "-":
		if s.prevDir == "" {
			fmt.Fprintln(std.err, "sara: cd: OLDPWD not set")
			return 1
		}
		target = s.prevDir
		fmt.Fprintln(std.out, target)
	default:
		target = args[1]
	}
	old, _ := os.Getwd()
	if err := os.Chdir(target); err != nil {
		fmt.Fprintf(std.err, "%ssara: cd: %s: %v%s\n", red, target, unwrapPathErr(err), reset)
		return 1
	}
	s.prevDir = old
	wd, _ := os.Getwd()
	os.Setenv("OLDPWD", old)
	os.Setenv("PWD", wd)
	if s.Interactive && wd != old {
		s.zAdd(wd)
	}
	return 0
}

func builtinExport(s *Shell, args []string, std stdio) int {
	if len(args) == 1 {
		env := os.Environ()
		sort.Strings(env)
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			fmt.Fprintf(std.out, "export %s=%s\n", k, shellQuote(v))
		}
		return 0
	}
	status := 0
	for _, a := range args[1:] {
		k, v, hasVal := strings.Cut(a, "=")
		if !validName(k) {
			fmt.Fprintf(std.err, "sara: export: `%s': not a valid identifier\n", a)
			status = 1
			continue
		}
		if !hasVal {
			if local, ok := s.vars[k]; ok {
				v = local
			} else if cur, ok := os.LookupEnv(k); ok {
				v = cur
			}
		}
		delete(s.vars, k)
		os.Setenv(k, v)
	}
	return status
}

// builtinUnset removes variables, or functions with -f.
func builtinUnset(s *Shell, args []string, _ stdio) int {
	funcs := false
	args = args[1:]
	for len(args) > 0 && (args[0] == "-f" || args[0] == "-v") {
		funcs, args = args[0] == "-f", args[1:]
	}
	for _, k := range args {
		if funcs {
			delete(s.funcs, k)
			continue
		}
		delete(s.vars, k)
		os.Unsetenv(k)
	}
	return 0
}

//go:embed activate.sara
var builtinActivate string

// sourcePath picks what `source name` reads: the file itself, or, for a
// Python venv's activate scripts (written for bash, fish, csh and
// PowerShell, which sara can't run), activate.sara from the same folder.
// If the venv has no activate.sara, body is sara's built-in copy. path is
// what $SARA_SOURCE is set to.
func sourcePath(name string, std stdio) (path, body string, ok bool) {
	base := filepath.Base(name)
	switch base {
	case "activate", "activate.fish", "activate.csh", "activate.nu", "Activate.ps1", "activate.sara":
	default:
		return name, "", true
	}
	alt := filepath.Join(filepath.Dir(name), "activate.sara")
	if _, err := os.Stat(alt); err == nil {
		if base != "activate.sara" {
			fmt.Fprintf(std.err, "%ssara: sourcing %s instead%s\n", dim, alt, reset)
		}
		return alt, "", true
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(name), "..", "pyvenv.cfg")); err != nil {
		if _, err := os.Stat(name); err != nil || base == "activate.sara" {
			return name, "", true // let open report the error
		}
		fmt.Fprintf(std.err, "%ssara: %s is not sara syntax, and there is no %s%s\n", red, name, alt, reset)
		return "", "", false
	}
	return alt, builtinActivate, true
}

// builtinSet lists shell variables (not exported ones; see export).
// "set -- a b c" replaces the positional parameters.
func builtinSet(s *Shell, args []string, std stdio) int {
	if len(args) > 1 && args[1] == "--" {
		s.args = append([]string{s.lookupVar("0")}, args[2:]...)
		return 0
	}
	if len(args) > 1 {
		fmt.Fprintln(std.err, "usage: set [-- args...]")
		return 2
	}
	names := make([]string, 0, len(s.vars))
	for n := range s.vars {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(std.out, "%s=%s\n", n, shellQuote(s.vars[n]))
	}
	return 0
}

func builtinType(s *Shell, args []string, std stdio) int {
	if len(args) < 2 {
		fmt.Fprintln(std.err, "sara: type: missing operand")
		return 1
	}
	status := 0
	for _, name := range args[1:] {
		if v, ok := s.aliases[name]; ok {
			fmt.Fprintf(std.out, "%s is aliased to `%s'\n", name, v)
		} else if parser.IsReserved(name) {
			fmt.Fprintf(std.out, "%s is a shell keyword\n", name)
		} else if fn, ok := s.funcs[name]; ok {
			fmt.Fprintf(std.out, "%s is a function\n%s\n", name, fn.body.String())
		} else if _, ok := builtins[name]; ok {
			fmt.Fprintf(std.out, "%s is a shell builtin\n", name)
		} else if p, err := exec.LookPath(name); err == nil {
			fmt.Fprintf(std.out, "%s is %s\n", name, p)
		} else {
			fmt.Fprintf(std.err, "%ssara: type: %s: not found%s\n", red, name, reset)
			status = 1
		}
	}
	return status
}

func builtinAlias(s *Shell, args []string, std stdio) int {
	if len(args) == 1 {
		names := make([]string, 0, len(s.aliases))
		for n := range s.aliases {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(std.out, "alias %s=%s\n", n, shellQuote(s.aliases[n]))
		}
		return 0
	}
	status := 0
	for _, a := range args[1:] {
		name, val, ok := strings.Cut(a, "=")
		if !ok {
			if v, has := s.aliases[name]; has {
				fmt.Fprintf(std.out, "alias %s=%s\n", name, shellQuote(v))
			} else {
				fmt.Fprintf(std.err, "sara: alias: %s: not found\n", name)
				status = 1
			}
			continue
		}
		if name == "" || strings.ContainsAny(name, " \t/|&;<>()$`'\"\\") {
			fmt.Fprintf(std.err, "sara: alias: `%s': invalid alias name\n", name)
			status = 1
			continue
		}
		s.aliases[name] = val
	}
	return status
}

func builtinUnalias(s *Shell, args []string, std stdio) int {
	if len(args) < 2 {
		fmt.Fprintln(std.err, "usage: unalias [-a] name ...")
		return 2
	}
	status := 0
	for _, n := range args[1:] {
		if n == "-a" {
			s.aliases = map[string]string{}
			continue
		}
		if _, ok := s.aliases[n]; !ok {
			fmt.Fprintf(std.err, "sara: unalias: %s: not found\n", n)
			status = 1
		}
		delete(s.aliases, n)
	}
	return status
}

func builtinSource(s *Shell, args []string, std stdio) int {
	if len(args) < 2 {
		fmt.Fprintf(std.err, "sara: %s: filename argument required\n", args[0])
		return 2
	}
	path, body, ok := sourcePath(args[1], std)
	if !ok {
		return 1
	}
	var r io.Reader = strings.NewReader(body)
	if body == "" {
		f, err := os.Open(path)
		if err != nil {
			fmt.Fprintf(std.err, "%ssara: %s: %v%s\n", red, path, unwrapPathErr(err), reset)
			return 1
		}
		defer f.Close()
		r = f
	}
	if s.sourceDepth >= 64 {
		fmt.Fprintln(std.err, "sara: source: too deeply nested")
		return 1
	}
	s.sourceDepth++
	defer func() { s.sourceDepth-- }()
	// $SARA_SOURCE is the file being sourced, as an absolute path, like
	// bash's $BASH_SOURCE; a file can find what sits next to it.
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	old, had := s.vars["SARA_SOURCE"]
	s.vars["SARA_SOURCE"] = path
	defer func() {
		if had {
			s.vars["SARA_SOURCE"] = old
		} else {
			delete(s.vars, "SARA_SOURCE")
		}
	}()
	s.RunScript(r)
	if s.flow == flowReturn && s.funcDepth == 0 {
		s.flow = flowNone // return ends the sourced file
		return s.retStatus
	}
	return s.LastStatus
}

func builtinHistory(s *Shell, args []string, std stdio) int {
	if s.History == nil {
		return 0
	}
	lines := s.History.Lines
	start := 0
	if len(args) > 1 {
		if args[1] == "-c" {
			s.History.Clear()
			return 0
		}
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 0 {
			fmt.Fprintln(std.err, "usage: history [-c] [n]")
			return 2
		}
		start = max(0, len(lines)-n)
	}
	for i := start; i < len(lines); i++ {
		fmt.Fprintf(std.out, "%5d  %s\n", i+1, lines[i])
	}
	return 0
}

func builtinExec(s *Shell, args []string, std stdio) int {
	if len(args) < 2 {
		return 0
	}
	path, err := exec.LookPath(args[1])
	if err != nil {
		fmt.Fprintf(std.err, "%ssara: exec: %s: not found%s\n", red, args[1], reset)
		return 127
	}
	if s.jobControl {
		s.setTermios(s.tmodes)
	}
	err = syscall.Exec(path, args[1:], os.Environ())
	fmt.Fprintf(std.err, "sara: exec: %s: %v\n", args[1], err)
	return 126
}

// --- job control ---

func builtinJobs(s *Shell, args []string, std stdio) int {
	s.ReapJobs()
	long := len(args) > 1 && args[1] == "-l"
	for i, j := range s.jobs {
		mark := " "
		if i == len(s.jobs)-1 {
			mark = "+"
		}
		state := "Running"
		if j.stopped() {
			state = "Stopped"
		}
		if long {
			fmt.Fprintf(std.out, "[%d]%s %d %-10s %s\n", j.ID, mark, j.Pgid, state, j.Text)
		} else {
			fmt.Fprintf(std.out, "[%d]%s  %-22s %s\n", j.ID, mark, state, j.Text)
		}
	}
	return 0
}

func jobArg(args []string) string {
	if len(args) > 1 {
		return args[1]
	}
	return ""
}

func builtinFg(s *Shell, args []string, std stdio) int {
	if !s.jobControl {
		fmt.Fprintln(std.err, "sara: fg: no job control")
		return 1
	}
	job, err := s.findJob(jobArg(args))
	if err != nil {
		fmt.Fprintf(std.err, "sara: fg: %v\n", err)
		return 1
	}
	fmt.Fprintln(std.out, job.Text)
	// Restore the job's terminal modes while we still own the terminal.
	if job.tmodes != nil {
		s.setTermios(job.tmodes)
	}
	s.giveTerminal(job.Pgid)
	s.continueJob(job)
	return s.waitForeground(job)
}

func builtinBg(s *Shell, args []string, std stdio) int {
	if !s.jobControl {
		fmt.Fprintln(std.err, "sara: bg: no job control")
		return 1
	}
	job, err := s.findJob(jobArg(args))
	if err != nil {
		fmt.Fprintf(std.err, "sara: bg: %v\n", err)
		return 1
	}
	if !job.stopped() {
		fmt.Fprintf(std.err, "sara: bg: job %d already in background\n", job.ID)
		return 0
	}
	s.continueJob(job)
	fmt.Fprintf(std.out, "[%d]+ %s &\n", job.ID, job.Text)
	return 0
}

// builtinDisown removes jobs from the job table, so they keep running
// after sara exits or the terminal closes. "disown -a" removes all.
func builtinDisown(s *Shell, args []string, std stdio) int {
	s.ReapJobs()
	if len(args) > 1 && args[1] == "-a" {
		for _, j := range append([]*Job(nil), s.jobs...) {
			s.removeJob(j)
		}
		return 0
	}
	specs := args[1:]
	if len(specs) == 0 {
		specs = []string{""}
	}
	status := 0
	for _, spec := range specs {
		j, err := s.findJob(spec)
		if err != nil {
			fmt.Fprintf(std.err, "sara: disown: %v\n", err)
			status = 1
			continue
		}
		// A disowned stopped job could never be resumed; wake it first.
		if j.stopped() {
			s.continueJob(j)
		}
		s.removeJob(j)
	}
	return status
}

func builtinWait(s *Shell, args []string, std stdio) int {
	targets := s.jobs
	if len(args) > 1 {
		targets = nil
		for _, a := range args[1:] {
			j, err := s.findJob(a)
			if err != nil {
				fmt.Fprintf(std.err, "sara: wait: %v\n", err)
				return 127
			}
			targets = append(targets, j)
		}
	}
	status := 0
	for _, j := range append([]*Job(nil), targets...) {
		s.waitJob(j)
		status = j.status()
		if j.done() {
			s.removeJob(j)
		}
	}
	return status
}

var signals = map[string]syscall.Signal{
	"HUP": syscall.SIGHUP, "INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT,
	"KILL": syscall.SIGKILL, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
	"TERM": syscall.SIGTERM, "CONT": syscall.SIGCONT, "STOP": syscall.SIGSTOP,
	"TSTP": syscall.SIGTSTP, "WINCH": syscall.SIGWINCH,
}

func parseSignal(s string) (syscall.Signal, bool) {
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n < 65 {
		return syscall.Signal(n), true
	}
	sig, ok := signals[strings.TrimPrefix(strings.ToUpper(s), "SIG")]
	return sig, ok
}

func builtinKill(s *Shell, args []string, std stdio) int {
	args = args[1:]
	sig := syscall.SIGTERM
	if len(args) > 0 && args[0] == "-l" {
		names := make([]string, 0, len(signals))
		for n := range signals {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintln(std.out, strings.Join(names, " "))
		return 0
	}
	if len(args) > 1 && args[0] == "-s" {
		args = append([]string{"-" + args[1]}, args[2:]...)
	}
	if len(args) > 0 && strings.HasPrefix(args[0], "-") && len(args[0]) > 1 {
		var ok bool
		if sig, ok = parseSignal(args[0][1:]); !ok {
			fmt.Fprintf(std.err, "sara: kill: %s: invalid signal\n", args[0][1:])
			return 1
		}
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(std.err, "usage: kill [-SIGNAL] pid | %job ...")
		return 2
	}
	status := 0
	for _, a := range args {
		var pid int
		var job *Job
		if strings.HasPrefix(a, "%") {
			j, err := s.findJob(a)
			if err != nil {
				fmt.Fprintf(std.err, "sara: kill: %v\n", err)
				status = 1
				continue
			}
			job, pid = j, -j.Pgid
		} else if n, err := strconv.Atoi(a); err == nil {
			pid = n
		} else {
			fmt.Fprintf(std.err, "sara: kill: %s: arguments must be process or job IDs\n", a)
			status = 1
			continue
		}
		if err := syscall.Kill(pid, sig); err != nil {
			fmt.Fprintf(std.err, "sara: kill: (%s) - %v\n", a, err)
			status = 1
			continue
		}
		// A stopped job can't act on most signals until it runs again.
		if job != nil && job.stopped() && sig != syscall.SIGSTOP && sig != syscall.SIGTSTP {
			s.continueJob(job)
		}
	}
	return status
}

func shellQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
