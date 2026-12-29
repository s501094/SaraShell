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
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/s501094/SaraShell/internal/fishcomp"
	"github.com/s501094/SaraShell/internal/history"
	"github.com/s501094/SaraShell/internal/lexer"
	"github.com/s501094/SaraShell/internal/parser"
	"github.com/s501094/SaraShell/internal/theme"
)

const (
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	blue   = "\033[34m"
	reset  = "\033[0m"
)

type Shell struct {
	LastStatus   int
	substStatus  int  // exit status of the last $(...)
	expandFailed bool // an expansion error (bad $((...))) aborts the command
	Exited       bool // set by the exit builtin
	ExitCode     int
	History      *history.History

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
	fish        *fishcomp.Loader // fish completion files; nil disables
	zPath       string           // z database; "" = ~/.local/share/sara/z
	Theme       *theme.Theme     // nil disables highlighting

	// scripting
	funcs       map[string]*funcDef
	flow        flow // pending break / continue / return
	flowN       int  // loop levels left for break N / continue N
	retStatus   int
	loopDepth   int
	funcDepth   int
	execDepth   int                   // compound commands being run, including inside functions
	locals      []map[string]savedVar // one frame per function call
	io          stdio                 // base streams; zero fields mean os.Std*
	interrupted atomic.Bool           // Ctrl+C while running: stop loops
	Interactive bool

	// prompt
	LastDuration   time.Duration
	git            gitState
	OnPromptChange func()   // called (from any goroutine) when the prompt should be redrawn
	args           []string // $0 followed by positional parameters
}

func New() *Shell {
	s := &Shell{stderr: os.Stderr, aliases: map[string]string{}, vars: map[string]string{}, funcs: map[string]*funcDef{}, fish: fishcomp.NewLoader()}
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

// RunLine parses and runs one line (which may hold several lines of a
// compound command), updating LastStatus.
func (s *Shell) RunLine(line string) int {
	list, err := s.parse(line)
	if err != nil {
		s.errorf("%v", err)
		s.LastStatus = 2
		return 2
	}
	s.runList(list, []rune(line))
	return s.LastStatus
}

func (s *Shell) parse(src string) (parser.List, error) {
	toks, err := lexer.Lex(src)
	if err != nil {
		return nil, err
	}
	return parser.Parse(s.expandAliases(toks))
}

// Incomplete reports whether src needs more input: an open quote,
// $( or compound command, a trailing | or &&, or a trailing backslash.
func (s *Shell) Incomplete(src string) bool {
	if n := len(src) - len(strings.TrimRight(src, `\`)); n%2 == 1 {
		return true
	}
	_, err := s.parse(src)
	return errors.Is(err, parser.ErrIncomplete) ||
		errors.Is(err, lexer.ErrUnterminated) || errors.Is(err, lexer.ErrUnterminatedSubst)
}

// Interrupt is called on SIGINT while the shell itself is running (e.g. a
// loop of builtins); running loops and lists stop.
func (s *Shell) Interrupt()      { s.interrupted.Store(true) }
func (s *Shell) ClearInterrupt() { s.interrupted.Store(false) }

// base returns the streams commands inherit: os.Std* unless a compound
// command or function call redirected them.
func (s *Shell) base() stdio {
	b := s.io
	if b.in == nil {
		b.in = os.Stdin
	}
	if b.out == nil {
		b.out = os.Stdout
	}
	if b.err == nil {
		b.err = os.Stderr
	}
	return b
}

func (s *Shell) runAndOr(ao parser.AndOr, src []rune) {
	// The job text is only needed when a job starts; building it eagerly
	// would copy the whole body at every nesting level and loop pass.
	text := func() string {
		return strings.TrimSpace(string(src[min(ao.Pos, len(src)):min(ao.End, len(src))]))
	}
	if ao.Background {
		s.LastStatus = s.launchBackground(ao, text())
		return
	}
	s.LastStatus = s.runNth(ao, 0, text, src)
	for i, op := range ao.Ops {
		if s.stopping() {
			return
		}
		if (op == lexer.And) == (s.LastStatus == 0) {
			s.LastStatus = s.runNth(ao, i+1, text, src)
		}
	}
}

// runNth runs the i'th pipeline of an and-or chain, applying any "!".
func (s *Shell) runNth(ao parser.AndOr, i int, text func() string, src []rune) int {
	st := s.runPipeline(ao.Pipes[i], text, src)
	if i < len(ao.Bang) && ao.Bang[i] {
		if st == 0 {
			return 1
		}
		return 0
	}
	return st
}

// runPipeline runs p in the foreground and returns its status.
func (s *Shell) runPipeline(p parser.Pipeline, text func() string, src []rune) int {
	// A lone compound command, function or builtin runs in-process so it
	// can change the shell (cd, variables, ...).
	if len(p) == 1 {
		c := p[0]
		if c.Compound != nil {
			return s.runCompound(c, src)
		}
		s.substStatus, s.expandFailed = 0, false
		args, assigns := s.expandCommand(c)
		if s.expandFailed {
			return 1
		}
		if len(args) == 0 {
			std := s.base()
			files, err := s.applyRedirs(c.Redirs, &std)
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
		if fn, ok := s.funcs[args[0]]; ok {
			return s.callFunc(fn, args, c.Redirs)
		}
		if b, ok := builtins[args[0]]; ok {
			std := s.base()
			files, err := s.applyRedirs(c.Redirs, &std)
			defer closeAll(files)
			if err != nil {
				return 1
			}
			return b(s, args, std)
		}
	}
	return s.waitForeground(s.startJob(p, text(), true))
}

// expandAliases replaces alias names in command position.
func (s *Shell) expandAliases(toks []lexer.Token) []lexer.Token {
	if len(s.aliases) == 0 {
		return toks
	}
	out := make([]lexer.Token, 0, len(toks))
	cmdStart := true
	for _, t := range toks {
		word, _ := t.Word.Literal()
		keyword := t.Kind == lexer.WordToken && cmdStart && parser.IsReserved(word)
		if t.Kind == lexer.WordToken && cmdStart && !keyword {
			out = append(out, s.aliasTokens(t, map[string]bool{})...)
		} else {
			out = append(out, t)
		}
		switch t.Kind {
		case lexer.Pipe, lexer.And, lexer.Or, lexer.Semi, lexer.Amp:
			cmdStart = true
		case lexer.WordToken:
			// After if/then/do/{/! another command starts.
			cmdStart = keyword && word != "fi" && word != "done" && word != "}" && word != "for" && word != "function"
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

// RunScript runs commands from r. Lines are joined while a construct is
// still open (if ... fi, a trailing backslash, an open quote, ...).
func (s *Shell) RunScript(r io.Reader) {
	br := bufio.NewReader(r)
	var pending string
	for !s.Exited && s.flow == flowNone {
		line, err := br.ReadString('\n')
		if err != nil && line == "" {
			if err != io.EOF {
				s.errorf("read error: %v", err)
				s.LastStatus = 2
			}
			break
		}
		line = strings.TrimSuffix(line, "\n")
		if pending != "" {
			line = pending + "\n" + line
		}
		if s.Incomplete(line) {
			pending = line
			continue
		}
		pending = ""
		s.RunLine(line)
	}
	if pending != "" && !s.Exited && s.flow == flowNone {
		s.RunLine(pending) // reports the syntax error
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
