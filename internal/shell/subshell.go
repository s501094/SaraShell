package shell

import (
	"os"
	"sort"
	"strings"
)

// subshellArgv returns the argv that runs script in a child sara which sees
// the same shell variables and positional parameters as this one. Pipeline
// stages that would change shell state, command substitutions and
// background chains all run this way, so they can never mutate the parent.
func (s *Shell) subshellArgv(script string) ([]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// "--" keeps a script that starts with "-" from being read as options.
	argv := []string{self, "-c", "--", s.varPrelude() + script}
	if len(s.args) > 0 {
		argv = append(argv, s.args...)
	} else {
		argv = append(argv, "sara")
	}
	return argv, nil
}

// quoteCommand renders already-expanded assignments and argv as a command
// line that lexes back to exactly the same words.
func quoteCommand(assigns, args []string) string {
	parts := make([]string, 0, len(assigns)+len(args))
	for _, a := range assigns {
		k, v, _ := strings.Cut(a, "=")
		parts = append(parts, k+"="+shellQuote(v))
	}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// pipeSafe reports whether a builtin can run in-process as one stage of a
// pipeline. Only builtins that just print are allowed; anything that would
// change the shell (cd, exit, export x=1, alias x=y, history -c, ...) runs
// in a child sara instead, like a bash subshell.
func pipeSafe(args []string) bool {
	switch args[0] {
	case "echo", "pwd", "true", "false", "type", "jobs":
		return true
	case "alias", "export":
		return len(args) == 1 // listing only
	case "history":
		for _, a := range args[1:] {
			if a == "-c" {
				return false
			}
		}
		return true
	}
	return false
}

// varPrelude is prepended to subshell scripts to recreate the shell
// variables and functions, which (unlike exported variables) the child
// can't inherit.
func (s *Shell) varPrelude() string {
	if len(s.vars) == 0 && len(s.funcs) == 0 {
		return ""
	}
	names := make([]string, 0, len(s.vars))
	for n := range s.vars {
		if validName(n) { // the name is written unquoted into a script
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n + "=" + shellQuote(s.vars[n]) + "; ")
	}
	fnames := make([]string, 0, len(s.funcs))
	for n := range s.funcs {
		fnames = append(fnames, n)
	}
	sort.Strings(fnames)
	for _, n := range fnames {
		b.WriteString(n + "() " + s.funcs[n].body.String() + "; ")
	}
	return b.String()
}

// SetArgs sets $0 and the positional parameters ($1, $2, ...). With no
// arguments $0 is "sara".
func (s *Shell) SetArgs(args []string) {
	if len(args) == 0 {
		args = []string{"sara"}
	}
	s.args = append([]string(nil), args...)
}
