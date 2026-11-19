// Package shell runs parsed command lists and holds shell state.
package shell

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/s501094/sara/internal/history"
	"github.com/s501094/sara/internal/lexer"
	"github.com/s501094/sara/internal/parser"
	"github.com/s501094/sara/internal/theme"
)

const (
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	reset  = "\033[0m"
)

type Shell struct {
	LastStatus  int
	substStatus int  // exit status of the last $(...)
	Exited      bool // set by the exit builtin
	ExitCode    int
	History     *history.History

	// job control (interactive sessions only)
	jobControl bool
	ttyFd      int
	pgid       int
	tmodes     *unix.Termios
	jobs       []*Job
	jobsMu     sync.Mutex // guards jobs against HangupJobs on the signal goroutine
	lastBgPid  int
	exitWarned bool

	aliases     map[string]string
	vars        map[string]string // shell variables that are not exported
	sourceDepth int
	prevDir     string
	home        string
	userName    string
	hostName    string
	stderr      io.Writer
	cmds        cmdIndex
	Theme       *theme.Theme // nil disables highlighting
	args        []string     // $0 followed by positional parameters
}

func New() *Shell {
	s := &Shell{stderr: os.Stderr, aliases: map[string]string{}, vars: map[string]string{}}
	s.home, _ = os.UserHomeDir()
	// os/user works without a controlling terminal, unlike getlogin(3).
	if u, err := user.Current(); err == nil {
		s.userName = u.Username
	} else {
		s.userName = os.Getenv("USER")
	}
	s.hostName, _ = os.Hostname()
	return s
}

// Status is the code sara should exit with.
func (s *Shell) Status() int {
	if s.Exited {
		return s.ExitCode
	}
	return s.LastStatus
}

// Prompt returns the colored user@host:cwd$ prompt; the $ turns red when
// the previous command failed.
func (s *Shell) Prompt() string {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "?"
	}
	if s.home != "" && (cwd == s.home || strings.HasPrefix(cwd, s.home+"/")) {
		cwd = "~" + cwd[len(s.home):]
	}
	mark := "$"
	if s.LastStatus != 0 {
		mark = red + "$" + reset
	}
	return fmt.Sprintf("%s%s%s@%s%s%s:%s%s%s%s ",
		green, s.userName, reset, blue, s.hostName, reset, yellow, cwd, reset, mark)
}

// RunLine parses and runs one line, updating LastStatus.
func (s *Shell) RunLine(line string) int {
	toks, err := lexer.Lex(line)
	if err == nil {
		var list parser.List
		if list, err = parser.Parse(s.expandAliases(toks)); err == nil {
			src := []rune(line)
			for _, ao := range list {
				if s.Exited {
					break
				}
				s.runAndOr(ao, src)
			}
			return s.LastStatus
		}
	}
	s.errorf("%v", err)
	s.LastStatus = 2
	return 2
}

func (s *Shell) runAndOr(ao parser.AndOr, src []rune) {
	text := strings.TrimSpace(string(src[min(ao.Pos, len(src)):min(ao.End, len(src))]))
	if ao.Background {
		s.LastStatus = s.launchBackground(ao, text)
		return
	}
	s.LastStatus = s.runPipeline(ao.Pipes[0], text)
	for i, op := range ao.Ops {
		if s.Exited {
			return
		}
		if (op == lexer.And) == (s.LastStatus == 0) {
			s.LastStatus = s.runPipeline(ao.Pipes[i+1], text)
		}
	}
}

// runPipeline runs p in the foreground and returns its status.
func (s *Shell) runPipeline(p parser.Pipeline, text string) int {
	// A lone builtin runs in-process so cd/export/exit affect the shell.
	if len(p) == 1 {
		s.substStatus = 0
		args, assigns := s.expandCommand(p[0])
		if len(args) == 0 {
			std := stdio{os.Stdin, os.Stdout, os.Stderr}
			files, err := s.applyRedirs(p[0].Redirs, &std)
			closeAll(files)
			if err != nil {
				return 1
			}
			for _, a := range assigns { // bare NAME=value sets a shell variable
				k, v, _ := strings.Cut(a, "=")
				s.setVar(k, v)
			}
			return s.substStatus // x=$(false) fails, like bash
		}
		if b, ok := builtins[args[0]]; ok {
			std := stdio{os.Stdin, os.Stdout, os.Stderr}
			files, err := s.applyRedirs(p[0].Redirs, &std)
			defer closeAll(files)
			if err != nil {
				return 1
			}
			return b(s, args, std)
		}
	}
	return s.waitForeground(s.startJob(p, text, true))
}

// expandAliases replaces alias names in command position.
func (s *Shell) expandAliases(toks []lexer.Token) []lexer.Token {
	if len(s.aliases) == 0 {
		return toks
	}
	out := make([]lexer.Token, 0, len(toks))
	cmdStart := true
	for _, t := range toks {
		if t.Kind == lexer.WordToken && cmdStart {
			out = append(out, s.aliasTokens(t, map[string]bool{})...)
		} else {
			out = append(out, t)
		}
		switch t.Kind {
		case lexer.Pipe, lexer.And, lexer.Or, lexer.Semi, lexer.Amp:
			cmdStart = true
		case lexer.WordToken:
			cmdStart = false
		}
	}
	return out
}

func (s *Shell) aliasTokens(t lexer.Token, seen map[string]bool) []lexer.Token {
	name, ok := t.Word.Literal()
	val, has := s.aliases[name]
	if !ok || !has || seen[name] {
		return []lexer.Token{t}
	}
	seen[name] = true
	toks, err := lexer.Lex(val)
	if err != nil {
		return []lexer.Token{t}
	}
	for i := range toks {
		toks[i].Pos, toks[i].End = t.Pos, t.End
	}
	if len(toks) > 0 && toks[0].Kind == lexer.WordToken {
		toks = append(s.aliasTokens(toks[0], seen), toks[1:]...)
	}
	return toks
}

// RunScript runs commands from r line by line. A trailing backslash joins
// a line with the next one.
func (s *Shell) RunScript(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var pending string
	for sc.Scan() && !s.Exited {
		line := pending + sc.Text()
		if n := len(line) - len(strings.TrimRight(line, `\`)); n%2 == 1 {
			pending = line[:len(line)-1]
			continue
		}
		pending = ""
		s.RunLine(line)
	}
	if pending != "" && !s.Exited {
		s.RunLine(pending)
	}
}

// SourceRC runs ~/.sararc if it exists.
func (s *Shell) SourceRC() {
	f, err := os.Open(filepath.Join(s.home, ".sararc"))
	if err != nil {
		return
	}
	defer f.Close()
	s.RunScript(f)
	s.LastStatus = 0
}

type stdio struct {
	in       *os.File
	out, err *os.File
}

func (s *Shell) applyRedirs(rs []parser.Redirect, std *stdio) ([]*os.File, error) {
	var opened []*os.File
	for _, r := range rs {
		switch r.Kind {
		case lexer.ErrToOut:
			std.err = std.out
			continue
		case lexer.OutToErr:
			std.out = std.err
			continue
		}
		targets := s.expandWord(r.Target)
		if len(targets) != 1 {
			s.errorf("%s: ambiguous redirect", r.Target.String())
			return opened, errors.New("ambiguous redirect")
		}
		var (
			f    *os.File
			err  error
			trnc = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
			app  = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		)
		switch r.Kind {
		case lexer.RedirIn:
			f, err = os.Open(targets[0])
		case lexer.RedirOut, lexer.RedirErr, lexer.RedirBoth:
			f, err = os.OpenFile(targets[0], trnc, 0o644)
		default:
			f, err = os.OpenFile(targets[0], app, 0o644)
		}
		if err != nil {
			s.errorf("%s: %v", targets[0], unwrapPathErr(err))
			return opened, err
		}
		opened = append(opened, f)
		switch r.Kind {
		case lexer.RedirIn:
			std.in = f
		case lexer.RedirOut, lexer.RedirAppend:
			std.out = f
		case lexer.RedirErr, lexer.RedirErrAppend:
			std.err = f
		default: // &> and &>>
			std.out, std.err = f, f
		}
	}
	return opened, nil
}

func closeAll(fs []*os.File) {
	for _, f := range fs {
		f.Close()
	}
}

func unwrapPathErr(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var se *os.SyscallError
	if errors.As(err, &se) {
		return se.Err
	}
	if errors.Is(err, syscall.ENOENT) {
		return syscall.ENOENT
	}
	return err
}

func (s *Shell) errorf(format string, a ...any) {
	fmt.Fprintf(s.stderr, red+"sara: "+format+reset+"\n", a...)
}
