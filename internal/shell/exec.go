package shell

import (
	"fmt"
	"os"
	"strconv"

	"github.com/s501094/SaraShell/internal/parser"
)

// flow is a pending break / continue / return that unwinds lists and loops.
type flow int

const (
	flowNone flow = iota
	flowBreak
	flowContinue
	flowReturn
)

type funcDef struct {
	body *parser.Command // a compound command
	src  []rune          // source it was defined in (for job texts)
}

// savedVar remembers a variable's state before `local` shadowed it.
type savedVar struct {
	val, env      string
	inVars, inEnv bool
}

const (
	maxFuncDepth = 1000
	maxExecDepth = 20000 // ~5KB of stack per level; Go's limit is 1GB
)

// stopping reports whether the current list should stop running commands.
func (s *Shell) stopping() bool {
	return s.Exited || s.flow != flowNone || s.interrupted.Load()
}

func (s *Shell) runList(l parser.List, src []rune) {
	for _, ao := range l {
		if s.stopping() {
			return
		}
		s.runAndOr(ao, src)
	}
}

// runCompound runs a compound command in the shell itself, with its
// redirections applied to everything inside it.
func (s *Shell) runCompound(c parser.Command, src []rune) int {
	// Functions (up to maxFuncDepth calls) can each nest compounds up to
	// parser.MaxDepth; cap the product so the stack can't overflow.
	if s.execDepth >= maxExecDepth {
		s.errorf("commands nested too deeply")
		return 1
	}
	s.execDepth++
	defer func() { s.execDepth-- }()
	if len(c.Redirs) > 0 {
		std := s.base()
		files, err := s.applyRedirs(c.Redirs, &std)
		defer closeAll(files)
		if err != nil {
			return 1
		}
		old := s.io
		s.io = std
		defer func() { s.io = old }()
	}
	k := c.Compound
	switch k.Kind {
	case parser.FuncDef:
		s.funcs[k.Name] = &funcDef{body: k.Func, src: src}
		return 0
	case parser.Group:
		s.runList(k.Bodies[0], src)
		return s.LastStatus
	case parser.If:
		for i, cond := range k.Conds {
			s.runList(cond, src)
			if s.stopping() {
				return s.LastStatus
			}
			if s.LastStatus == 0 {
				s.runList(k.Bodies[i], src)
				return s.LastStatus
			}
		}
		if k.HasElse {
			s.runList(k.Else, src)
			return s.LastStatus
		}
		return 0
	case parser.While, parser.Until:
		return s.loop(func(next func() bool) {
			for {
				s.runList(k.Conds[0], src)
				if s.stopping() || (s.LastStatus == 0) == (k.Kind == parser.Until) {
					return
				}
				if !next() {
					return
				}
			}
		}, k.Bodies[0], src)
	case parser.For:
		var items []string
		if k.HasIn {
			for _, w := range k.Words {
				items = append(items, s.expandWord(w)...)
			}
		} else {
			items = append(items, s.positional()...)
		}
		return s.loop(func(next func() bool) {
			for _, it := range items {
				s.setVar(k.Var, it)
				if !next() {
					return
				}
			}
		}, k.Bodies[0], src)
	case parser.Arith:
		v, err := s.arith(k.Expr)
		if err != nil {
			s.errorf("((%s)): %v", clip(k.Expr), err)
			return 1
		}
		if v == 0 {
			return 1
		}
		return 0
	}
	return 0
}

// loop drives a while/until/for loop. iterate calls next() once per pass;
// next runs the body and reports whether to keep looping, handling break
// and continue (including "break 2" for outer loops).
func (s *Shell) loop(iterate func(next func() bool), body parser.List, src []rune) int {
	s.loopDepth++
	defer func() { s.loopDepth-- }()
	status := 0
	iterate(func() bool {
		s.runList(body, src)
		status = s.LastStatus
		switch s.flow {
		case flowBreak:
			if s.flowN--; s.flowN <= 0 {
				s.flow = flowNone
			}
			return false
		case flowContinue:
			if s.flowN--; s.flowN <= 0 {
				s.flow = flowNone
				return !s.Exited && !s.interrupted.Load()
			}
			return false // continue an outer loop
		}
		return !s.stopping()
	})
	return status
}

// callFunc runs a shell function with args as its positional parameters.
func (s *Shell) callFunc(fn *funcDef, args []string, redirs []parser.Redirect) int {
	if s.funcDepth >= maxFuncDepth {
		s.errorf("%s: maximum function nesting level (%d) exceeded", args[0], maxFuncDepth)
		return 1
	}
	std := s.base()
	files, err := s.applyRedirs(redirs, &std)
	defer closeAll(files)
	if err != nil {
		return 1
	}
	oldIO, oldArgs, oldLoop := s.io, s.args, s.loopDepth
	s.io = std
	s.args = append([]string{s.lookupVar("0")}, args[1:]...)
	s.loopDepth = 0 // break/continue don't reach the caller's loops
	s.funcDepth++
	s.locals = append(s.locals, map[string]savedVar{})

	status := s.runCompound(*fn.body, fn.src)
	if s.flow == flowReturn {
		s.flow, status = flowNone, s.retStatus
	}

	s.restoreLocals(s.locals[len(s.locals)-1])
	s.locals = s.locals[:len(s.locals)-1]
	s.funcDepth--
	s.io, s.args, s.loopDepth = oldIO, oldArgs, oldLoop
	return status
}

func (s *Shell) restoreLocals(frame map[string]savedVar) {
	for name, sv := range frame {
		delete(s.vars, name)
		if sv.inVars {
			s.vars[name] = sv.val
		}
		if sv.inEnv {
			os.Setenv(name, sv.env)
		} else {
			os.Unsetenv(name)
		}
	}
}

// ---- builtins for scripting ----

func builtinLocal(s *Shell, args []string, std stdio) int {
	if len(s.locals) == 0 {
		fmt.Fprintln(std.err, "sara: local: can only be used in a function")
		return 1
	}
	frame := s.locals[len(s.locals)-1]
	status := 0
	for _, a := range args[1:] {
		name, val, _ := cutAssign(a)
		if !validName(name) {
			fmt.Fprintf(std.err, "sara: local: `%s': not a valid identifier\n", a)
			status = 1
			continue
		}
		if _, saved := frame[name]; !saved {
			sv := savedVar{}
			sv.val, sv.inVars = s.vars[name]
			sv.env, sv.inEnv = os.LookupEnv(name)
			frame[name] = sv
		}
		// A local shadows any exported variable of the same name; it is
		// not exported itself.
		os.Unsetenv(name)
		s.vars[name] = val
	}
	return status
}

func cutAssign(a string) (name, val string, hasVal bool) {
	for i := 0; i < len(a); i++ {
		if a[i] == '=' {
			return a[:i], a[i+1:], true
		}
	}
	return a, "", false
}

func builtinReturn(s *Shell, args []string, std stdio) int {
	if s.funcDepth == 0 && s.sourceDepth == 0 {
		fmt.Fprintln(std.err, "sara: return: can only be used in a function or sourced script")
		return 1
	}
	n := s.LastStatus
	if len(args) > 1 {
		v, err := strconv.Atoi(args[1])
		if err != nil {
			fmt.Fprintf(std.err, "sara: return: %s: numeric argument required\n", args[1])
			v = 2
		}
		n = v & 0xff
	}
	s.flow, s.retStatus = flowReturn, n
	return n
}

func loopControl(kind flow, name string) builtin {
	return func(s *Shell, args []string, std stdio) int {
		if s.loopDepth == 0 {
			fmt.Fprintf(std.err, "sara: %s: only meaningful in a loop\n", name)
			return 1
		}
		n := 1
		if len(args) > 1 {
			v, err := strconv.Atoi(args[1])
			if err != nil || v < 1 {
				fmt.Fprintf(std.err, "sara: %s: %s: loop count out of range\n", name, args[1])
				return 1
			}
			n = v
		}
		s.flow, s.flowN = kind, min(n, s.loopDepth)
		return 0
	}
}

func builtinShift(s *Shell, args []string, std stdio) int {
	n := 1
	if len(args) > 1 {
		v, err := strconv.Atoi(args[1])
		if err != nil || v < 0 {
			fmt.Fprintf(std.err, "sara: shift: %s: numeric argument required\n", args[1])
			return 1
		}
		n = v
	}
	pos := s.positional()
	if n > len(pos) {
		return 1
	}
	s.args = append([]string{s.lookupVar("0")}, pos[n:]...)
	return 0
}

// builtinRead reads one line from stdin into variables:
//
//	read [-r] [-p prompt] [name ...]
//
// Words are split on spaces and tabs; the last name gets the rest of the
// line. With no names the line goes to REPLY. Without -r, a backslash
// escapes the next character and backslash-newline continues the line.
func builtinRead(s *Shell, args []string, std stdio) int {
	raw, prompt := false, ""
	args = args[1:]
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		switch args[0] {
		case "-r":
			raw = true
		case "-p":
			if len(args) < 2 {
				fmt.Fprintln(std.err, "sara: read: -p: option requires an argument")
				return 2
			}
			prompt, args = args[1], args[1:]
		case "--":
			args = args[1:]
			goto names
		default:
			fmt.Fprintf(std.err, "sara: read: %s: invalid option\n", args[0])
			return 2
		}
		args = args[1:]
	}
names:
	for _, n := range args {
		if !validName(n) {
			fmt.Fprintf(std.err, "sara: read: `%s': not a valid identifier\n", n)
			return 1
		}
	}
	if prompt != "" {
		fmt.Fprint(std.err, prompt)
	}
	// Read a byte at a time so nothing past the newline is consumed: the
	// rest of stdin belongs to whatever runs next.
	var line []byte
	var b [1]byte
	eof, escaped := false, false
	for {
		n, err := std.in.Read(b[:])
		if n == 0 || err != nil {
			eof = true
			break
		}
		c := b[0]
		if escaped {
			escaped = false
			if c != '\n' {
				line = append(line, c)
			}
			continue
		}
		if c == '\\' && !raw {
			escaped = true
			continue
		}
		if c == '\n' {
			break
		}
		line = append(line, c)
	}
	if eof && len(line) == 0 {
		return 1
	}
	if len(args) == 0 {
		s.setVar("REPLY", string(line))
	} else {
		rest := trimIFS(string(line))
		for i, name := range args {
			if i == len(args)-1 {
				s.setVar(name, rest)
				break
			}
			field, after := nextField(rest)
			s.setVar(name, field)
			rest = after
		}
	}
	if eof {
		return 1
	}
	return 0
}

func isIFS(c byte) bool { return c == ' ' || c == '\t' }

func trimIFS(s string) string {
	i, j := 0, len(s)
	for i < j && isIFS(s[i]) {
		i++
	}
	for j > i && isIFS(s[j-1]) {
		j--
	}
	return s[i:j]
}

func nextField(s string) (field, rest string) {
	i := 0
	for i < len(s) && !isIFS(s[i]) {
		i++
	}
	return s[:i], trimIFS(s[i:])
}
