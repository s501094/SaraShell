package shell

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/s501094/SaraShell/internal/lexer"
	"github.com/s501094/SaraShell/internal/parser"
)

func (s *Shell) lookupVar(name string) string {
	switch name {
	case "?":
		return strconv.Itoa(s.LastStatus)
	case "$":
		return strconv.Itoa(os.Getpid())
	case "!":
		if s.lastBgPid == 0 {
			return ""
		}
		return strconv.Itoa(s.lastBgPid)
	case "0":
		if len(s.args) == 0 {
			return "sara"
		}
		return s.args[0]
	case "#":
		return strconv.Itoa(len(s.positional()))
	case "@", "*":
		return strings.Join(s.positional(), " ")
	}
	if n, err := strconv.Atoi(name); err == nil && n > 0 {
		if pos := s.positional(); n <= len(pos) {
			return pos[n-1]
		}
		return ""
	}
	if v, ok := s.vars[name]; ok {
		return v
	}
	return os.Getenv(name)
}

// positional returns $1, $2, ...
func (s *Shell) positional() []string {
	if len(s.args) < 2 {
		return nil
	}
	return s.args[1:]
}

// setVar assigns a variable. Exported variables stay exported (their new
// value goes to child processes); anything else is a shell variable that
// child processes never see.
func (s *Shell) setVar(k, v string) {
	if !validName(k) { // callers validate; this guards the subshell prelude
		return
	}
	if _, exported := os.LookupEnv(k); exported {
		os.Setenv(k, v)
		return
	}
	s.vars[k] = v
}

// expandWord turns one word into zero or more arguments: variables and ~ are
// substituted, unquoted glob characters are matched against the filesystem,
// and an unquoted variable that expands to nothing disappears.
func (s *Shell) expandWord(w lexer.Word) []string {
	// "$@" and $@ expand to one argument per positional parameter.
	if at, ok := soleAtVar(w); ok {
		var out []string
		for _, a := range s.positional() {
			if a != "" || at.Quoted {
				out = append(out, a)
			}
		}
		return out
	}
	var (
		str, pat    strings.Builder
		keep, glob  bool
		fields      []string // finished fields when $(...) output splits
		split       bool     // an unquoted $(...) was split into fields
		breakBefore bool     // next text starts a new field
	)
	// add appends text to the current field; pattern is its glob form.
	add := func(text, pattern string) {
		if text == "" {
			return
		}
		if breakBefore {
			if str.Len() > 0 || keep {
				fields = append(fields, str.String())
			}
			str.Reset()
			breakBefore = false
		}
		str.WriteString(text)
		pat.WriteString(pattern)
		keep = true
	}
	for _, p := range w {
		switch p.Kind {
		case lexer.Lit:
			if p.Quoted {
				keep = true
				add(p.Text, escapeGlob(p.Text))
			} else {
				add(p.Text, p.Text)
				glob = glob || strings.ContainsAny(p.Text, "*?[")
			}
		case lexer.Tilde:
			add(s.home, escapeGlob(s.home))
		case lexer.Var:
			v := s.lookupVar(p.Text)
			keep = keep || p.Quoted
			add(v, escapeGlob(v))
		case lexer.Arith:
			v := s.arithExpand(p.Text)
			add(v, escapeGlob(v))
		case lexer.Cmd:
			out := s.cmdSubst(p.Text)
			if p.Quoted {
				keep = true
				add(out, escapeGlob(out))
				continue
			}
			// Unquoted output splits on whitespace into separate arguments.
			split = true
			fs := strings.Fields(out)
			if len(fs) == 0 {
				breakBefore = breakBefore || out != ""
				continue
			}
			breakBefore = breakBefore || startsWithSpace(out)
			add(fs[0], "")
			for _, f := range fs[1:] {
				breakBefore = true
				add(f, "")
			}
			breakBefore = endsWithSpace(out)
		}
	}
	if split { // no globbing of command output
		if str.Len() > 0 || keep {
			fields = append(fields, str.String())
		}
		return fields
	}
	if glob {
		if m := globPattern(pat.String()); len(m) > 0 {
			return m
		}
		// No match: pass the word through literally, like bash.
	}
	if !keep {
		return nil
	}
	return []string{str.String()}
}

func startsWithSpace(s string) bool { return s != "" && strings.ContainsRune(" \t\n", rune(s[0])) }
func endsWithSpace(s string) bool   { return s != "" && strings.ContainsRune(" \t\n", rune(s[len(s)-1])) }

// arithExpand evaluates $((expr)). Errors are reported and abort the
// command, like bash.
func (s *Shell) arithExpand(expr string) string {
	v, err := s.arith(expr)
	if err != nil {
		s.errorf("$((%s)): %v", clip(expr), err)
		s.expandFailed = true
		return ""
	}
	return strconv.FormatInt(v, 10)
}

// cmdSubst runs script in a subshell and returns its output with trailing
// newlines removed. Its exit status is kept in substStatus.
func (s *Shell) cmdSubst(script string) string {
	argv, err := s.subshellArgv(script)
	if err != nil {
		s.errorf("command substitution: %v", err)
		s.substStatus = 1
		return ""
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	out, err := cmd.Output()
	s.substStatus = 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			s.substStatus = ee.ExitCode()
			if s.substStatus < 0 { // killed by a signal
				s.substStatus = 128 + int(ee.Sys().(syscall.WaitStatus).Signal())
			}
		} else {
			s.errorf("command substitution: %v", err)
			s.substStatus = 1
		}
	}
	// Arguments can't hold NUL bytes; drop them like bash does.
	return strings.TrimRight(strings.ReplaceAll(string(out), "\x00", ""), "\n")
}

// soleAtVar reports whether w is just $@ (ignoring empty literals, which
// "..." produces).
func soleAtVar(w lexer.Word) (lexer.Part, bool) {
	var at lexer.Part
	found := false
	for _, p := range w {
		switch {
		case p.Kind == lexer.Lit && p.Text == "":
		case p.Kind == lexer.Var && p.Text == "@" && !found:
			at, found = p, true
		default:
			return lexer.Part{}, false
		}
	}
	return at, found
}

// expandString expands a word to a single string with no globbing.
func (s *Shell) expandString(w lexer.Word) string {
	var b strings.Builder
	for _, p := range w {
		switch p.Kind {
		case lexer.Lit:
			b.WriteString(p.Text)
		case lexer.Tilde:
			b.WriteString(s.home)
		case lexer.Var:
			b.WriteString(s.lookupVar(p.Text))
		case lexer.Cmd:
			b.WriteString(s.cmdSubst(p.Text))
		case lexer.Arith:
			b.WriteString(s.arithExpand(p.Text))
		}
	}
	return b.String()
}

// expandCommand peels leading NAME=value assignments off a command and
// expands the remaining words into argv.
func (s *Shell) expandCommand(c parser.Command) (args, assigns []string) {
	words := c.Words
	for len(words) > 0 {
		name, rest, ok := splitAssignment(words[0])
		if !ok {
			break
		}
		assigns = append(assigns, name+"="+s.expandString(rest))
		words = words[1:]
	}
	for _, w := range words {
		args = append(args, s.expandWord(w)...)
	}
	return args, assigns
}

// splitAssignment recognises NAME=value where NAME is unquoted.
func splitAssignment(w lexer.Word) (string, lexer.Word, bool) {
	if len(w) == 0 || w[0].Kind != lexer.Lit || w[0].Quoted {
		return "", nil, false
	}
	name, val, ok := strings.Cut(w[0].Text, "=")
	if !ok || !validName(name) {
		return "", nil, false
	}
	rest := lexer.Word{{Kind: lexer.Lit, Text: val}}
	return name, append(rest, w[1:]...), true
}

func escapeGlob(s string) string {
	if !strings.ContainsAny(s, `*?[\`) {
		return s
	}
	var b strings.Builder
	for _, c := range s {
		if strings.ContainsRune(`*?[\`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// globPattern expands a pattern whose literal parts are backslash-escaped.
// Supports * ? [...] per path segment and ** for any depth of directories.
// Names starting with "." only match when the pattern segment does too.
func globPattern(pattern string) []string {
	base := ""
	if strings.HasPrefix(pattern, "/") {
		base, pattern = "/", strings.TrimLeft(pattern, "/")
	}
	res := globWalk(base, strings.Split(pattern, "/"))
	sort.Strings(res)
	out := res[:0]
	for i, r := range res {
		if i == 0 || r != res[i-1] {
			out = append(out, r)
		}
	}
	return out
}

func globWalk(base string, segs []string) []string {
	if len(segs) == 0 {
		return []string{base}
	}
	seg, rest := segs[0], segs[1:]
	switch {
	case seg == "":
		if len(rest) == 0 { // trailing slash: directories only
			if fi, err := os.Stat(base); err == nil && fi.IsDir() {
				return []string{strings.TrimSuffix(base, "/") + "/"}
			}
			return nil
		}
		return globWalk(base, rest)
	case seg == "**":
		if len(rest) == 0 {
			return descendants(base, false)
		}
		var out []string
		for _, d := range append([]string{base}, descendants(base, true)...) {
			out = append(out, globWalk(d, rest)...)
		}
		return out
	case hasMeta(seg):
		dir := base
		if dir == "" {
			dir = "."
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var out []string
		for _, e := range entries {
			name := e.Name()
			if name[0] == '.' && seg[0] != '.' {
				continue
			}
			if ok, _ := filepath.Match(seg, name); ok {
				out = append(out, globWalk(join(base, name), rest)...)
			}
		}
		return out
	default:
		p := join(base, globUnescape(seg))
		if _, err := os.Lstat(p); err != nil {
			return nil
		}
		return globWalk(p, rest)
	}
}

// descendants lists everything below base (or only directories), skipping
// hidden entries and not following symlinks.
func descendants(base string, dirsOnly bool) []string {
	root := base
	if root == "" {
		root = "."
	}
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !dirsOnly || d.IsDir() {
			if base == "" {
				p = strings.TrimPrefix(p, "./")
			}
			out = append(out, p)
		}
		return nil
	})
	return out
}

func join(base, name string) string {
	switch {
	case base == "":
		return name
	case strings.HasSuffix(base, "/"):
		return base + name
	}
	return base + "/" + name
}

func hasMeta(seg string) bool {
	for i := 0; i < len(seg); i++ {
		switch seg[i] {
		case '\\':
			i++
		case '*', '?', '[':
			return true
		}
	}
	return false
}

func globUnescape(seg string) string {
	if !strings.Contains(seg, `\`) {
		return seg
	}
	var b strings.Builder
	for i := 0; i < len(seg); i++ {
		if seg[i] == '\\' && i+1 < len(seg) {
			i++
		}
		b.WriteByte(seg[i])
	}
	return b.String()
}
