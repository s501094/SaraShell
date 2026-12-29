// Package fishcomp reads fish shell completion files (complete -c ...)
// so sara can complete options and subcommands for thousands of commands
// without shipping its own definitions.
//
// Only static information is used: option names, descriptions, fixed
// argument lists and the common subcommand conditions
// (__fish_use_subcommand, __fish_seen_subcommand_from, __fish_X_using_command,
// __fish_X_needs_command). Anything computed by fish code is ignored.
package fishcomp

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/s501094/SaraShell/internal/lexer"
)

// CondKind says when an entry applies.
type CondKind int

const (
	Always   CondKind = iota
	TopLevel          // no subcommand typed yet
	Seen              // one of Cond.Subs was typed
	Unknown           // a condition we can't evaluate
)

type Entry struct {
	Short, Long, Old []string // option names without dashes
	Desc             string
	Args             []Arg // fixed arguments
	Cond             CondKind
	Subs             []string // for Seen
	NoFiles          bool     // -f / -x
	NeedsArg         bool     // -r / -x: the option takes an argument
}

type Arg struct{ Text, Desc string }

type Spec struct {
	Entries []Entry
	Wraps   []string
}

// Dirs are searched in order; the first file found for a command wins,
// like fish (user completions override vendor and built-in ones).
func Dirs() []string {
	var dirs []string
	conf := os.Getenv("XDG_CONFIG_HOME")
	if conf == "" {
		if home, err := os.UserHomeDir(); err == nil {
			conf = filepath.Join(home, ".config")
		}
	}
	if conf != "" {
		dirs = append(dirs, filepath.Join(conf, "fish", "completions"))
	}
	return append(dirs,
		"/etc/fish/completions",
		"/usr/share/fish/vendor_completions.d",
		"/usr/local/share/fish/vendor_completions.d",
		"/usr/share/fish/completions",
		"/usr/local/share/fish/completions",
	)
}

// Loader caches parsed specs per command.
type Loader struct {
	Dirs  []string
	mu    sync.Mutex
	cache map[string]*Spec // nil value: no completions for that command
}

func NewLoader() *Loader { return &Loader{Dirs: Dirs(), cache: map[string]*Spec{}} }

// Get returns the spec for cmd (merged with commands it wraps), or nil.
func (l *Loader) Get(cmd string) *Spec { return l.get(cmd, 0) }

func (l *Loader) get(cmd string, depth int) *Spec {
	if cmd == "" || strings.ContainsAny(cmd, "/\x00") || depth > 3 {
		return nil
	}
	l.mu.Lock()
	sp, ok := l.cache[cmd]
	l.mu.Unlock()
	if !ok {
		sp = l.load(cmd)
		l.mu.Lock()
		if l.cache == nil {
			l.cache = map[string]*Spec{}
		}
		l.cache[cmd] = sp
		l.mu.Unlock()
	}
	if sp == nil || len(sp.Wraps) == 0 {
		return sp
	}
	merged := &Spec{Entries: append([]Entry(nil), sp.Entries...)}
	for _, w := range sp.Wraps {
		if ws := l.get(w, depth+1); ws != nil {
			merged.Entries = append(merged.Entries, ws.Entries...)
		}
	}
	return merged
}

func (l *Loader) load(cmd string) *Spec {
	for _, d := range l.Dirs {
		f, err := os.Open(filepath.Join(d, cmd+".fish"))
		if err != nil {
			continue
		}
		defer f.Close()
		sp := Parse(cmd, f)
		if len(sp.Entries) == 0 && len(sp.Wraps) == 0 {
			return nil
		}
		return sp
	}
	return nil
}

// Parse reads the complete commands for cmd from a fish file.
func Parse(cmd string, r interface{ Read([]byte) (int, error) }) *Spec {
	sp := &Spec{}
	vars := map[string][]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var pending string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasSuffix(line, `\`) { // continued on the next line
			pending += strings.TrimSuffix(line, `\`) + " "
			continue
		}
		line, pending = pending+line, ""
		switch {
		case strings.HasPrefix(line, "set "):
			parseSet(line, vars)
		case strings.HasPrefix(line, "complete "):
			if e, wraps, ok := parseComplete(cmd, line, vars); ok {
				if wraps != "" {
					sp.Wraps = append(sp.Wraps, wraps)
				}
				if e != nil {
					sp.Entries = append(sp.Entries, *e)
				}
			}
		}
	}
	return sp
}

// words lexes a fish line into plain strings. $var is replaced from vars
// (joined with spaces); ok is false if the line can't be lexed.
func words(line string, vars map[string][]string) ([]string, bool) {
	toks, err := lexer.Lex(line)
	if err != nil {
		return nil, false
	}
	var out []string
	for _, t := range toks {
		if t.Kind != lexer.WordToken {
			return out, true // stop at ; | etc.
		}
		var b strings.Builder
		for _, p := range t.Word {
			switch p.Kind {
			case lexer.Lit:
				b.WriteString(p.Text)
			case lexer.Var:
				if v, ok := vars[p.Text]; ok {
					b.WriteString(strings.Join(v, " "))
				} else {
					b.WriteString("$" + p.Text) // unknown: marks it dynamic
				}
			default:
				b.WriteString("$(") // command substitution: dynamic
			}
		}
		out = append(out, b.String())
	}
	return out, true
}

// parseSet records "set [-l|-g|...] NAME values..." when the values are static.
func parseSet(line string, vars map[string][]string) {
	w, ok := words(line, vars)
	if !ok || len(w) < 2 {
		return
	}
	i := 1
	for i < len(w) && strings.HasPrefix(w[i], "-") {
		i++
	}
	if i >= len(w) {
		return
	}
	name, vals := w[i], w[i+1:]
	for _, v := range vals {
		if isDynamic(v) {
			return
		}
	}
	var split []string
	for _, v := range vals {
		split = append(split, strings.Fields(v)...)
	}
	vars[name] = split
}

// static drops names that still contain unexpanded fish code.
func static(names []string) []string {
	out := names[:0]
	for _, n := range names {
		if n != "" && !isDynamic(n) {
			out = append(out, n)
		}
	}
	return out
}

func isDynamic(s string) bool { return strings.ContainsAny(s, "($") }

// option letters of `complete` that take a value
const valueFlags = "csloadnwe"

var longToShort = map[string]byte{
	"command": 'c', "short-option": 's', "long-option": 'l', "old-option": 'o',
	"arguments": 'a', "description": 'd', "condition": 'n', "wraps": 'w', "erase": 'e',
	"no-files": 'f', "require-parameter": 'r', "exclusive": 'x', "force-files": 'F',
	"keep-order": 'k', "path": 'p',
}

func parseComplete(cmd, line string, vars map[string][]string) (e *Entry, wraps string, ok bool) {
	w, ok := words(line, vars)
	if !ok || len(w) < 2 {
		return nil, "", false
	}
	var (
		target, args string
		conds        []string
		ent          Entry
		erase        bool
	)
	set := func(flag byte, val string) {
		switch flag {
		case 'c':
			target = val
		case 's':
			ent.Short = append(ent.Short, val)
		case 'l':
			ent.Long = append(ent.Long, val)
		case 'o':
			ent.Old = append(ent.Old, val)
		case 'd':
			ent.Desc = val
		case 'a':
			args = val
		case 'n': // several -n must all hold
			conds = append(conds, val)
		case 'w':
			wraps = val
		case 'e':
			erase = true
		case 'f':
			ent.NoFiles = true
		case 'r':
			ent.NeedsArg = true
		case 'x':
			ent.NoFiles, ent.NeedsArg = true, true
		}
	}
	for i := 1; i < len(w); i++ {
		a := w[i]
		switch {
		case strings.HasPrefix(a, "--"):
			name, val, hasVal := strings.Cut(a[2:], "=")
			f, known := longToShort[name]
			if !known {
				continue
			}
			if strings.IndexByte(valueFlags, f) >= 0 && !hasVal {
				if i+1 >= len(w) {
					return nil, "", false
				}
				i++
				val = w[i]
			}
			set(f, val)
		case len(a) > 1 && a[0] == '-':
			// Clustered short flags: -xa 'args', -fs h
			for j := 1; j < len(a); j++ {
				f := a[j]
				if strings.IndexByte(valueFlags, f) < 0 {
					set(f, "")
					continue
				}
				val := a[j+1:]
				if val == "" {
					if i+1 >= len(w) {
						return nil, "", false
					}
					i++
					val = w[i]
				}
				set(f, val)
				break
			}
		case target == "":
			target = a // "complete git -l help": positional command
		}
	}
	if erase || target != cmd {
		return nil, "", false
	}
	if wraps != "" && len(ent.Short)+len(ent.Long)+len(ent.Old) == 0 && args == "" {
		return nil, wraps, true
	}
	// Use the most specific condition we understand; the others (like
	// __fish_git_is_rebasing) only narrow it further.
	ent.Cond = Always
	for _, c := range conds {
		kind, subs := parseCond(c)
		if kind == Unknown && ent.Cond == Always || kind == Seen || kind == TopLevel && ent.Cond != Seen {
			ent.Cond, ent.Subs = kind, subs
		}
	}
	ent.Short, ent.Long, ent.Old = static(ent.Short), static(ent.Long), static(ent.Old)
	if args != "" && !isDynamic(args) {
		ent.Args = parseArgs(args)
	}
	if len(ent.Short)+len(ent.Long)+len(ent.Old)+len(ent.Args) == 0 && !ent.NoFiles {
		return nil, wraps, wraps != "" // nothing to offer ("complete -c x -f" is kept: no files)
	}
	return &ent, wraps, true
}

var (
	usingCommand = regexp.MustCompile(`^__fish_\w+_using_command$`)
	needsCommand = regexp.MustCompile(`^__fish_\w+_needs_command$`)
)

func parseCond(cond string) (CondKind, []string) {
	f := strings.Fields(cond)
	if len(f) == 0 {
		return Always, nil
	}
	switch {
	case f[0] == "__fish_use_subcommand" || needsCommand.MatchString(f[0]) && len(f) == 1:
		return TopLevel, nil
	case f[0] == "not" && len(f) > 1 && f[1] == "__fish_seen_subcommand_from":
		return TopLevel, nil
	case f[0] == "__fish_seen_subcommand_from" && len(f) > 1:
		return Seen, subsUntilSeparator(f[1:])
	case usingCommand.MatchString(f[0]) && len(f) > 1:
		return Seen, subsUntilSeparator(f[1:])
	}
	return Unknown, nil
}

// subsUntilSeparator keeps the subcommand names in "x y; and other" or
// "x y && other".
func subsUntilSeparator(f []string) []string {
	var out []string
	for _, w := range f {
		end := strings.ContainsAny(w, ";&|")
		if w = strings.TrimRight(w, ";&|"); w != "" {
			out = append(out, w)
		}
		if end {
			break
		}
	}
	return out
}

// parseArgs splits an -a value into candidates; "name\tdescription" (a
// real tab or the two characters \t) carries a description.
func parseArgs(s string) []Arg {
	var out []Arg
	for _, f := range strings.Fields(s) {
		f = strings.ReplaceAll(f, `\t`, "\t")
		text, desc, _ := strings.Cut(f, "\t")
		if text != "" {
			out = append(out, Arg{Text: text, Desc: desc})
		}
	}
	return out
}
