// Package lexer turns a command line into words and operators, handling
// quoting, escapes, ~ and $VAR expansion.
package lexer

import (
	"errors"
	"strings"
)

type Kind int

const (
	Word           Kind = iota
	Pipe                // |
	RedirOut            // >
	RedirAppend         // >>
	RedirIn             // <
	RedirErr            // 2>
	RedirErrAppend      // 2>>
)

func (k Kind) String() string {
	return [...]string{"word", "|", ">", ">>", "<", "2>", "2>>"}[k]
}

type Token struct {
	Kind Kind
	Val  string
}

// Env supplies values for expansion.
type Env struct {
	Get        func(name string) string
	Home       string
	LastStatus string
}

var ErrUnterminated = errors.New("unterminated quote")

// Lex splits line into tokens, performing expansion as it goes.
func Lex(line string, env Env) ([]Token, error) {
	var (
		toks   []Token
		buf    strings.Builder
		inWord bool // true once the current word has any content (even "")
		r      = []rune(line)
	)
	flush := func() {
		if inWord {
			toks = append(toks, Token{Word, buf.String()})
			buf.Reset()
			inWord = false
		}
	}
	op := func(k Kind) { flush(); toks = append(toks, Token{Kind: k}) }

	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		case c == '#' && !inWord:
			flush()
			return toks, nil
		case c == '|':
			op(Pipe)
		case c == '<':
			op(RedirIn)
		case c == '>':
			if i+1 < len(r) && r[i+1] == '>' {
				i++
				op(RedirAppend)
			} else {
				op(RedirOut)
			}
		case c == '2' && !inWord && i+1 < len(r) && r[i+1] == '>':
			i++
			if i+1 < len(r) && r[i+1] == '>' {
				i++
				op(RedirErrAppend)
			} else {
				op(RedirErr)
			}
		case c == '\'':
			end := indexRune(r, i+1, '\'')
			if end < 0 {
				return nil, ErrUnterminated
			}
			buf.WriteString(string(r[i+1 : end]))
			inWord = true
			i = end
		case c == '"':
			inWord = true
			i++
			for ; i < len(r) && r[i] != '"'; i++ {
				switch {
				case r[i] == '\\' && i+1 < len(r) && strings.ContainsRune(`"\$`+"`", r[i+1]):
					i++
					buf.WriteRune(r[i])
				case r[i] == '$':
					val, next := expandVar(r, i, env)
					buf.WriteString(val)
					i = next - 1
				default:
					buf.WriteRune(r[i])
				}
			}
			if i >= len(r) {
				return nil, ErrUnterminated
			}
		case c == '\\':
			if i+1 < len(r) {
				i++
				buf.WriteRune(r[i])
			}
			inWord = true
		case c == '$':
			val, next := expandVar(r, i, env)
			buf.WriteString(val)
			i = next - 1
			if val != "" { // unquoted empty vars vanish, like bash
				inWord = true
			}
		case c == '~' && !inWord && (i+1 == len(r) || r[i+1] == '/' || isSpace(r[i+1])):
			buf.WriteString(env.Home)
			inWord = true
		default:
			buf.WriteRune(c)
			inWord = true
		}
	}
	flush()
	return toks, nil
}

// expandVar expands the variable starting at r[i] == '$'. It returns the
// value and the index just past the variable reference.
func expandVar(r []rune, i int, env Env) (string, int) {
	j := i + 1
	if j >= len(r) {
		return "$", j
	}
	switch {
	case r[j] == '?':
		return env.LastStatus, j + 1
	case r[j] == '{':
		end := indexRune(r, j+1, '}')
		if end < 0 {
			return "$", j
		}
		return env.Get(string(r[j+1 : end])), end + 1
	case isNameStart(r[j]):
		k := j
		for k < len(r) && isNameChar(r[k]) {
			k++
		}
		return env.Get(string(r[j:k])), k
	}
	return "$", j
}

func indexRune(r []rune, from int, c rune) int {
	for i := from; i < len(r); i++ {
		if r[i] == c {
			return i
		}
	}
	return -1
}

func isSpace(c rune) bool     { return c == ' ' || c == '\t' || c == '\n' }
func isNameStart(c rune) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isNameChar(c rune) bool  { return isNameStart(c) || c >= '0' && c <= '9' }
