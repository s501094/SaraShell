// Package shell runs parsed pipelines and holds shell state.
package shell

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"

	"github.com/s501094/sara/internal/lexer"
	"github.com/s501094/sara/internal/parser"
)

const (
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	reset  = "\033[0m"
)

type Shell struct {
	LastStatus int
	Exited     bool // set by the exit builtin
	ExitCode   int

	prevDir  string
	home     string
	userName string
	hostName string
	stderr   io.Writer

	pathCache pathCache
}

func New() *Shell {
	s := &Shell{stderr: os.Stderr}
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

// RunLine lexes, parses and runs one line, updating LastStatus.
func (s *Shell) RunLine(line string) int {
	toks, err := lexer.Lex(line, lexer.Env{
		Get:        os.Getenv,
		Home:       s.home,
		LastStatus: strconv.Itoa(s.LastStatus),
	})
	if err == nil {
		var p parser.Pipeline
		if p, err = parser.Parse(toks); err == nil {
			if len(p) == 0 {
				return s.LastStatus
			}
			s.LastStatus = s.runPipeline(p)
			return s.LastStatus
		}
	}
	s.errorf("%v", err)
	s.LastStatus = 2
	return 2
}

// stage is one running command in a pipeline.
type stage struct {
	wait func() int
}

func (s *Shell) runPipeline(p parser.Pipeline) int {
	// A lone builtin runs in-process so cd/export/exit affect the shell.
	if len(p) == 1 {
		if b, ok := builtins[p[0].Args[0]]; ok {
			std := stdio{os.Stdin, os.Stdout, os.Stderr}
			files, err := s.applyRedirs(p[0].Redirs, &std)
			defer closeAll(files)
			if err != nil {
				return 1
			}
			return b(s, p[0].Args, std)
		}
	}

	stages := make([]stage, len(p))
	in := os.Stdin
	for i, c := range p {
		var (
			out    = os.Stdout
			nextIn *os.File
		)
		if i < len(p)-1 {
			r, w, err := os.Pipe()
			if err != nil {
				s.errorf("pipe: %v", err)
				return 1
			}
			out, nextIn = w, r
		}
		// Files the parent must close once this stage no longer needs them.
		var owned []*os.File
		if in != os.Stdin {
			owned = append(owned, in)
		}
		if out != os.Stdout {
			owned = append(owned, out)
		}

		std := stdio{in, out, os.Stderr}
		files, err := s.applyRedirs(c.Redirs, &std)
		owned = append(owned, files...)
		if err != nil {
			closeAll(owned)
			stages[i] = stage{func() int { return 1 }}
		} else {
			stages[i] = s.start(c.Args, std, owned)
		}
		in = nextIn
	}

	status := 0
	for _, st := range stages {
		status = st.wait()
	}
	return status
}

// start launches a builtin (in a goroutine) or an external command and
// arranges for owned files to be closed when the parent is done with them.
func (s *Shell) start(args []string, std stdio, owned []*os.File) stage {
	if b, ok := builtins[args[0]]; ok {
		done := make(chan int, 1)
		go func() {
			code := b(s, args, std)
			closeAll(owned)
			done <- code
		}()
		return stage{func() int { return <-done }}
	}

	path, err := exec.LookPath(args[0])
	if err != nil {
		closeAll(owned)
		code := 127
		if errors.Is(err, exec.ErrNotFound) {
			fmt.Fprintf(std.err, "%ssara: %s: command not found%s\n", red, args[0], reset)
		} else {
			s.errorf("%s: %v", args[0], err)
			code = 126
		}
		return stage{func() int { return code }}
	}

	cmd := &exec.Cmd{Path: path, Args: args, Stdin: std.in, Stdout: std.out, Stderr: std.err}
	err = cmd.Start()
	closeAll(owned) // the child has its own copies now
	if err != nil {
		s.errorf("%s: %v", args[0], err)
		return stage{func() int { return 126 }}
	}
	return stage{func() int { return exitCode(cmd.Wait()) }}
}

type stdio struct {
	in       *os.File
	out, err *os.File
}

func (s *Shell) applyRedirs(rs []parser.Redirect, std *stdio) ([]*os.File, error) {
	var opened []*os.File
	for _, r := range rs {
		var (
			f   *os.File
			err error
		)
		switch r.Kind {
		case lexer.RedirIn:
			f, err = os.Open(r.Target)
		case lexer.RedirOut, lexer.RedirErr:
			f, err = os.OpenFile(r.Target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		case lexer.RedirAppend, lexer.RedirErrAppend:
			f, err = os.OpenFile(r.Target, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		}
		if err != nil {
			s.errorf("%s: %v", r.Target, unwrapPathErr(err))
			return opened, err
		}
		opened = append(opened, f)
		switch r.Kind {
		case lexer.RedirIn:
			std.in = f
		case lexer.RedirOut, lexer.RedirAppend:
			std.out = f
		default:
			std.err = f
		}
	}
	return opened, nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			if ws.Signal() == syscall.SIGINT {
				fmt.Fprintln(os.Stderr)
			}
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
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
	return err
}

func (s *Shell) errorf(format string, a ...any) {
	fmt.Fprintf(s.stderr, red+"sara: "+format+reset+"\n", a...)
}
