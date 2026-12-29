package shell

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/s501094/SaraShell/internal/parser"
)

// role is what a character on the command line is, for coloring.
type role uint8

const (
	rNone role = iota
	rCommand
	rError
	rParam
	rOption
	rQuote
	rEscape
	rOperator // $vars, globs, ~, && ||
	rRedirect
	rEnd // ; | & newline
	rComment
	rKeyword

	underline role = 0x80 // flag: an existing path
)

// Highlight returns line with ANSI colors from the fish theme. The visible
// text is unchanged, so cursor math in the editor still holds.
func (s *Shell) Highlight(line string) string {
	if s.Theme == nil || line == "" {
		return line
	}
	roles := s.highlightRoles(line)
	var b strings.Builder
	cur, curStyle := role(0xff), ""
	for i, c := range []rune(line) {
		if roles[i] != cur {
			if curStyle != "" {
				b.WriteString("\x1b[0m")
			}
			cur, curStyle = roles[i], s.style(roles[i])
			b.WriteString(curStyle)
		}
		b.WriteRune(c)
	}
	if curStyle != "" {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func (s *Shell) style(ro role) string {
	t := s.Theme
	var seq string
	switch ro &^ underline {
	case rCommand:
		seq = t.Command
	case rError:
		seq = t.Error
	case rParam:
		seq = t.Param
	case rOption:
		seq = t.Option
	case rQuote:
		seq = t.Quote
	case rEscape:
		seq = t.Escape
	case rOperator:
		seq = t.Operator
	case rRedirect:
		seq = t.Redirection
	case rEnd:
		seq = t.End
	case rComment:
		seq = t.Comment
	case rKeyword:
		seq = t.Keyword
	default:
		seq = t.Normal
	}
	if ro&underline != 0 {
		seq += t.ValidPath
	}
	return seq
}

// redirection operators, longest first
var redirOps = []struct {
	op          string
	needsTarget bool
}{
	{"2>&1", false}, {"1>&2", false}, {"&>>", true}, {"2>>", true}, {"1>>", true},
	{">&2", false}, {"&>", true}, {"2>", true}, {"1>", true}, {">>", true}, {">", true}, {"<", true},
}

// highlightRoles assigns a role to every rune of line. Unlike the lexer it
// never fails: half-typed input (open quotes etc.) is colored as far as it goes.
func (s *Shell) highlightRoles(line string) []role {
	r := []rune(line)
	roles := make([]role, len(r))
	at := func(i int, p string) bool { return strings.HasPrefix(string(r[i:min(len(r), i+len(p))]), p) }
	mark := func(from, to int, ro role) {
		for k := from; k < to && k < len(r); k++ {
			roles[k] = ro
		}
	}

	cmdPos, redirTarget := true, false
	forState := 0 // 1: after "for" (variable next), 2: "in" next
	for i := 0; i < len(r); {
		c := r[i]
		switch {
		case c == ' ' || c == '\t':
			i++
			continue
		case at(i, "&&") || at(i, "||"):
			mark(i, i+2, rOperator)
			i += 2
			cmdPos, redirTarget = true, false
			continue
		case c == '#':
			end := i
			for end < len(r) && r[end] != '\n' {
				end++
			}
			mark(i, end, rComment)
			i = end
			continue
		}
		if n, target := redirAt(r, i); n > 0 {
			mark(i, i+n, rRedirect)
			i += n
			redirTarget = target
			continue
		}
		if c == ';' || c == '\n' || c == '|' || c == '&' {
			roles[i] = rEnd
			i++
			cmdPos, redirTarget = true, false
			continue
		}
		if cmdPos && at(i, "((") { // arithmetic command
			end := i + substLen(append([]rune{'$'}, r[i:]...), 0) - 1
			mark(i, end, rOperator)
			i, cmdPos = end, false
			continue
		}
		if kw := plainWordAt(r, i); kw != "" && (cmdPos && parser.IsReserved(kw) || forState == 2 && kw == "in") {
			mark(i, i+len([]rune(kw)), rKeyword)
			i += len([]rune(kw))
			switch kw {
			case "for":
				forState, cmdPos = 1, false
			case "function":
				cmdPos = false
			case "in":
				forState = 0
			case "fi", "done", "}":
				cmdPos = false
			}
			continue
		}
		if forState == 1 { // the loop variable
			end := s.highlightWord(r, i, roles, false, false)
			i, forState = end, 2
			continue
		}
		forState = 0
		end := s.highlightWord(r, i, roles, cmdPos, redirTarget)
		if redirTarget {
			redirTarget = false
		} else if cmdPos && !isAssignmentAt(r, i) && !strings.HasSuffix(plainWordAt(r, i), "()") {
			cmdPos = false // (a "name()" definition is followed by its { body)
		}
		i = end
	}
	return roles
}

// plainWordAt returns the word at r[i] if it is plain text (no quotes,
// $ or escapes), else "".
func plainWordAt(r []rune, i int) string {
	j := i
	for j < len(r) && !isWordBreak(r[j]) {
		if strings.ContainsRune("'\"\\$`", r[j]) {
			return ""
		}
		j++
	}
	return string(r[i:j])
}

func redirAt(r []rune, i int) (int, bool) {
	for _, op := range redirOps {
		if strings.HasPrefix(string(r[i:min(len(r), i+len(op.op))]), op.op) {
			return len(op.op), op.needsTarget
		}
	}
	return 0, false
}

func isWordBreak(c rune) bool { return strings.ContainsRune(" \t\n;|&<>", c) }

// isAssignmentAt reports whether the word at r[i] looks like NAME=...
func isAssignmentAt(r []rune, i int) bool {
	j := i
	for j < len(r) && (r[j] == '_' || r[j] >= 'a' && r[j] <= 'z' || r[j] >= 'A' && r[j] <= 'Z' || j > i && r[j] >= '0' && r[j] <= '9') {
		j++
	}
	return j > i && j < len(r) && r[j] == '='
}

// highlightWord colors one word starting at r[start] and returns its end.
func (s *Shell) highlightWord(r []rune, start int, roles []role, cmdPos, redirTarget bool) int {
	var (
		lit     strings.Builder // the word's literal value, for lookups
		plain   []int           // positions colored by the word's overall role
		dynamic bool            // contains $vars or globs: can't check it
		i       = start
	)
	for i < len(r) && !isWordBreak(r[i]) {
		c := r[i]
		switch {
		case c == '\'':
			j := i + 1
			for j < len(r) && r[j] != '\'' {
				j++
			}
			lit.WriteString(string(r[i+1 : j]))
			if j < len(r) {
				j++ // closing quote
			}
			markRange(roles, i, j, rQuote)
			i = j
		case c == '"':
			roles[i] = rQuote
			i++
			for i < len(r) && r[i] != '"' {
				switch {
				case r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("\"\\$`", r[i+1]):
					markRange(roles, i, i+2, rEscape)
					lit.WriteRune(r[i+1])
					i += 2
				case substLen(r, i) > 0:
					n := substLen(r, i)
					markRange(roles, i, i+n, rOperator)
					dynamic = true
					i += n
				case r[i] == '$' && varLen(r, i) > 0:
					n := varLen(r, i)
					markRange(roles, i, i+n, rOperator)
					dynamic = true
					i += n
				default:
					roles[i] = rQuote
					lit.WriteRune(r[i])
					i++
				}
			}
			if i < len(r) {
				roles[i] = rQuote
				i++
			}
		case c == '\\':
			if i+1 < len(r) {
				markRange(roles, i, i+2, rEscape)
				lit.WriteRune(r[i+1])
				i += 2
			} else {
				roles[i] = rEscape
				i++
			}
		case substLen(r, i) > 0:
			n := substLen(r, i)
			markRange(roles, i, i+n, rOperator)
			dynamic = true
			i += n
		case c == '$' && varLen(r, i) > 0:
			n := varLen(r, i)
			markRange(roles, i, i+n, rOperator)
			dynamic = true
			i += n
		case c == '~' && i == start && (i+1 == len(r) || r[i+1] == '/' || isWordBreak(r[i+1])):
			roles[i] = rOperator
			lit.WriteString(s.home)
			i++
		case c == '*' || c == '?' || c == '[':
			roles[i] = rOperator
			dynamic = true
			lit.WriteRune(c)
			i++
		default:
			plain = append(plain, i)
			lit.WriteRune(c)
			i++
		}
	}
	end := i
	word := lit.String()

	var ro role
	switch {
	case redirTarget:
		ro = rRedirect
		markRange(roles, start, end, rRedirect)
	case cmdPos && isAssignmentAt(r, start):
		ro = rParam
	case cmdPos:
		if dynamic || s.commandExists(word) || strings.HasSuffix(word, "()") {
			ro = rCommand
		} else {
			ro = rError
			markRange(roles, start, end, rError)
		}
	case len(plain) > 0 && plain[0] == start && r[start] == '-':
		ro = rOption
	default:
		ro = rParam
	}
	for _, k := range plain {
		roles[k] = ro
	}
	if !cmdPos && !dynamic && word != "" && s.isValidPath(word, end == len(r)) {
		for k := start; k < end; k++ {
			roles[k] |= underline
		}
	}
	return end
}

func markRange(roles []role, from, to int, ro role) {
	for k := from; k < to && k < len(roles); k++ {
		roles[k] = ro
	}
}

// substLen returns the length of a $(...) or `...` substitution at r[i],
// running to the end of the line while it is still being typed, or 0.
func substLen(r []rune, i int) int {
	switch {
	case r[i] == '`':
		for k := i + 1; k < len(r); k++ {
			if r[k] == '\\' {
				k++
			} else if r[k] == '`' {
				return k - i + 1
			}
		}
		return len(r) - i
	case r[i] == '$' && i+1 < len(r) && r[i+1] == '(':
		depth := 0
		for k := i + 1; k < len(r); k++ {
			switch r[k] {
			case '\\':
				k++
			case '(':
				depth++
			case ')':
				if depth--; depth == 0 {
					return k - i + 1
				}
			}
		}
		return len(r) - i
	}
	return 0
}

// varLen returns the length of the variable reference at r[i] == '$', or 0.
func varLen(r []rune, i int) int {
	j := i + 1
	if j >= len(r) {
		return 0
	}
	switch c := r[j]; {
	case strings.ContainsRune("?!$#@*0123456789", c):
		return 2
	case c == '{':
		for k := j + 1; k < len(r); k++ {
			if r[k] == '}' {
				return k - i + 1
			}
		}
		return len(r) - i // still typing ${...
	case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		k := j
		for k < len(r) && (r[k] == '_' || r[k] >= 'a' && r[k] <= 'z' || r[k] >= 'A' && r[k] <= 'Z' || r[k] >= '0' && r[k] <= '9') {
			k++
		}
		return k - i
	}
	return 0
}

// isValidPath reports whether p exists. For the word being typed at the end
// of the line, a prefix of an existing name also counts (like fish).
func (s *Shell) isValidPath(p string, prefixOK bool) bool {
	if _, err := os.Stat(p); err == nil {
		return true
	}
	if !prefixOK {
		return false
	}
	dir, base := filepath.Split(p)
	if base == "" {
		return false
	}
	if dir == "" {
		dir = "."
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), base) {
			return true
		}
	}
	return false
}
