// Package lexer turns a command line into words and operators. Words keep
// their structure (literal / variable / ~, quoted or not) so expansion and
// globbing can happen later, right before each command runs.
package lexer

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type Kind int

const (
	WordToken       Kind = iota
	Pipe                 // |
	And                  // &&
	Or                   // ||
	Semi                 // ; or newline
	Amp                  // &
	ArithCmd             // (( expr )) at the start of a command; Text is expr
	RedirOut             // >   1>
	RedirAppend          // >>  1>>
	RedirIn              // <
	RedirErr             // 2>
	RedirErrAppend       // 2>>
	RedirBoth            // &>
	RedirBothAppend      // &>>
	ErrToOut             // 2>&1
	OutToErr             // >&2  1>&2
)

var kindNames = [...]string{"word", "|", "&&", "||", ";", "&", "((", ">", ">>", "<", "2>", "2>>", "&>", "&>>", "2>&1", ">&2"}

func (k Kind) String() string { return kindNames[k] }

// IsRedirect reports whether k is any redirection operator.
func (k Kind) IsRedirect() bool { return k >= RedirOut }

// NeedsTarget reports whether the redirection is followed by a file name.
func (k Kind) NeedsTarget() bool { return k >= RedirOut && k <= RedirBothAppend }

type PartKind int

const (
	Lit   PartKind = iota // literal text
	Var                   // $NAME, ${NAME}, $?, $!, $$, $#, $@, $*, $0-$9
	Tilde                 // leading ~
	Cmd                   // $(...) or `...`; Text is the inner script
	Arith                 // $((...)); Text is the expression
)

type Part struct {
	Kind   PartKind
	Text   string // literal text, or the variable name
	Quoted bool   // came from '...', "..." or a backslash escape
}

// Word is one shell word made of adjacent parts, e.g. "$HOME"/src'*'.
type Word []Part

// Literal returns the word's text if it is a single unquoted literal.
func (w Word) Literal() (string, bool) {
	if len(w) == 1 && w[0].Kind == Lit && !w[0].Quoted {
		return w[0].Text, true
	}
	return "", false
}

// String renders the word back into shell syntax that lexes to the same parts.
func (w Word) String() string {
	var b strings.Builder
	for _, p := range w {
		switch p.Kind {
		case Tilde:
			b.WriteByte('~')
		case Arith:
			b.WriteString("$((" + p.Text + "))")
		case Cmd:
			if p.Quoted {
				b.WriteString(`"` + cmdString(p.Text) + `"`)
			} else {
				b.WriteString(cmdString(p.Text))
			}
		case Var:
			if p.Quoted {
				b.WriteString(`"${` + p.Text + `}"`)
			} else {
				b.WriteString("${" + p.Text + "}")
			}
		case Lit:
			if p.Quoted {
				b.WriteString("'" + strings.ReplaceAll(p.Text, "'", `'\''`) + "'")
				continue
			}
			for _, c := range toRunes(p.Text) {
				if strings.ContainsRune(" \t\n;&|<>()'\"\\$#~", c) {
					b.WriteByte('\\')
				}
				writeRune(&b, c)
			}
		}
	}
	return b.String()
}

// cmdString renders a command substitution. $(...) is used when it lexes
// back to the same text; otherwise (unbalanced parentheses or quotes, as
// can come from `...`) backticks with \ ` $ escaped, which always do.
func cmdString(text string) string {
	r := toRunes("$(" + text + ")")
	isArith := len(r) > 3 && r[2] == '(' && matchParen(r, 2) == len(r)-2
	if matchParen(r, 1) == len(r)-1 && !isArith {
		return str(r)
	}
	var b strings.Builder
	b.WriteByte('`')
	for _, c := range toRunes(text) {
		if c == '\\' || c == '`' || c == '$' {
			b.WriteByte('\\')
		}
		writeRune(&b, c)
	}
	b.WriteByte('`')
	return b.String()
}

type Token struct {
	Kind     Kind
	Word     Word   // for Word tokens
	Text     string // for ArithCmd
	Pos, End int    // rune offsets into the source line
}

var (
	ErrUnterminated      = errors.New("unterminated quote")
	ErrUnterminatedSubst = errors.New("unterminated command substitution")
)

// Lex splits line into tokens. No expansion happens here.
func Lex(line string) ([]Token, error) {
	var (
		r     = toRunes(line)
		toks  []Token
		word  Word
		start int
	)
	lit := func(s string, quoted bool) {
		if n := len(word); n > 0 && word[n-1].Kind == Lit && word[n-1].Quoted == quoted {
			word[n-1].Text += s
			return
		}
		word = append(word, Part{Kind: Lit, Text: s, Quoted: quoted})
	}
	flush := func(end int) {
		if word != nil {
			toks = append(toks, Token{Kind: WordToken, Word: word, Pos: start, End: end})
			word = nil
		}
	}
	op := func(k Kind, pos, n int) {
		flush(pos)
		toks = append(toks, Token{Kind: k, Pos: pos, End: pos + n})
	}
	at := func(i int, s string) bool {
		for j := 0; j < len(s); j++ {
			if i+j >= len(r) || r[i+j] != rune(s[j]) {
				return false
			}
		}
		return true
	}

	for i := 0; i < len(r); i++ {
		c := r[i]
		if word == nil {
			start = i
		}
		atStart := word == nil
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			flush(i)
		case c == '\n' || c == ';':
			op(Semi, i, 1)
		case c == '#' && atStart:
			for i+1 < len(r) && r[i+1] != '\n' {
				i++
			}
		case at(i, "||"):
			op(Or, i, 2)
			i++
		case c == '|':
			op(Pipe, i, 1)
		case at(i, "&&"):
			op(And, i, 2)
			i++
		case at(i, "&>>"):
			op(RedirBothAppend, i, 3)
			i += 2
		case at(i, "&>"):
			op(RedirBoth, i, 2)
			i++
		case c == '&':
			op(Amp, i, 1)
		case atStart && at(i, "2>&1"):
			op(ErrToOut, i, 4)
			i += 3
		case atStart && at(i, "2>>"):
			op(RedirErrAppend, i, 3)
			i += 2
		case atStart && at(i, "2>"):
			op(RedirErr, i, 2)
			i++
		case atStart && at(i, "1>&2"):
			op(OutToErr, i, 4)
			i += 3
		case at(i, ">&2"):
			op(OutToErr, i, 3)
			i += 2
		case atStart && at(i, "1>>"):
			op(RedirAppend, i, 3)
			i += 2
		case atStart && at(i, "1>"):
			op(RedirOut, i, 2)
			i++
		case at(i, ">>"):
			op(RedirAppend, i, 2)
			i++
		case c == '>':
			op(RedirOut, i, 1)
		case c == '<':
			op(RedirIn, i, 1)
		case c == '\'':
			end := indexRune(r, i+1, '\'')
			if end < 0 {
				return nil, ErrUnterminated
			}
			lit(str(r[i+1:end]), true)
			i = end
		case c == '"':
			lit("", true)
			for i++; i < len(r) && r[i] != '"'; i++ {
				switch {
				case r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("\"\\$`", r[i+1]):
					i++
					lit(str1(r[i]), true)
				case r[i] == '$' && i+1 < len(r) && r[i+1] == '(':
					p, end := dollarParen(r, i)
					if end < 0 {
						return nil, ErrUnterminatedSubst
					}
					p.Quoted = true
					word = append(word, p)
					i = end
				case r[i] == '`':
					text, end := backtick(r, i)
					if end < 0 {
						return nil, ErrUnterminatedSubst
					}
					word = append(word, Part{Kind: Cmd, Text: text, Quoted: true})
					i = end
				case r[i] == '$':
					if p, next, ok := varRef(r, i); ok {
						p.Quoted = true
						word = append(word, p)
						i = next - 1
					} else {
						lit("$", true)
					}
				default:
					lit(str1(r[i]), true)
				}
			}
			if i >= len(r) {
				return nil, ErrUnterminated
			}
		case c == '\\':
			if i+1 < len(r) {
				i++
				if r[i] == '\n' { // line continuation
					continue
				}
				lit(str1(r[i]), true)
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			p, end := dollarParen(r, i)
			if end < 0 {
				return nil, ErrUnterminatedSubst
			}
			word = append(word, p)
			i = end
		case atStart && at(i, "(("):
			end := matchParen(r, i)
			if end < 0 {
				return nil, ErrUnterminatedSubst
			}
			if matchParen(r, i+1) != end-1 { // ( (a) ): not arithmetic
				lit("(", false)
				break
			}
			toks = append(toks, Token{Kind: ArithCmd, Text: str(r[i+2 : end-1]), Pos: i, End: end + 1})
			i = end
		case c == '`':
			text, end := backtick(r, i)
			if end < 0 {
				return nil, ErrUnterminatedSubst
			}
			word = append(word, Part{Kind: Cmd, Text: text})
			i = end
		case c == '$':
			if p, next, ok := varRef(r, i); ok {
				word = append(word, p)
				i = next - 1
			} else {
				lit("$", false)
			}
		case c == '~' && atStart && (i+1 == len(r) || r[i+1] == '/' || isBreak(r[i+1])):
			word = append(word, Part{Kind: Tilde})
		default:
			lit(str1(c), false)
		}
	}
	flush(len(r))
	return toks, nil
}

// varRef parses the variable reference at r[i] == '$'.
func varRef(r []rune, i int) (Part, int, bool) {
	j := i + 1
	if j >= len(r) {
		return Part{}, 0, false
	}
	switch c := r[j]; {
	case c == '?' || c == '!' || c == '$' || c == '#' || c == '@' || c == '*' || c >= '0' && c <= '9':
		return Part{Kind: Var, Text: str1(c)}, j + 1, true
	case c == '{':
		end := indexRune(r, j+1, '}')
		if end <= j+1 {
			return Part{}, 0, false
		}
		return Part{Kind: Var, Text: str(r[j+1 : end])}, end + 1, true
	case isNameStart(c):
		k := j
		for k < len(r) && isNameChar(r[k]) {
			k++
		}
		return Part{Kind: Var, Text: str(r[j:k])}, k, true
	}
	return Part{}, 0, false
}

// dollarParen parses $((expr)) or $(script) at r[i] == '$' and returns the
// part and the index of its last ')', or -1 if it's unterminated.
func dollarParen(r []rune, i int) (Part, int) {
	end := matchParen(r, i+1)
	if end < 0 {
		return Part{}, -1
	}
	if i+2 < len(r) && r[i+2] == '(' && matchParen(r, i+2) == end-1 {
		return Part{Kind: Arith, Text: str(r[i+3 : end-1])}, end
	}
	return Part{Kind: Cmd, Text: str(r[i+2 : end])}, end
}

// matchParen returns the index of the ')' closing the '(' at r[open],
// skipping quoted text and nested parentheses, or -1.
func matchParen(r []rune, open int) int {
	depth := 0
	for i := open; i < len(r); i++ {
		switch r[i] {
		case '\\':
			i++
		case '\'':
			if i = indexRune(r, i+1, '\''); i < 0 {
				return -1
			}
		case '"':
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' {
					i++
				}
			}
			if i >= len(r) {
				return -1
			}
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// backtick parses `...` starting at r[open] and returns the inner script
// (with \` \$ \\ unescaped) and the index of the closing backtick, or -1.
func backtick(r []rune, open int) (string, int) {
	var b strings.Builder
	for i := open + 1; i < len(r); i++ {
		switch {
		case r[i] == '\\' && i+1 < len(r) && strings.ContainsRune("`$\\", r[i+1]):
			i++
			writeRune(&b, r[i])
		case r[i] == '`':
			return b.String(), i
		default:
			writeRune(&b, r[i])
		}
	}
	return "", -1
}

func indexRune(r []rune, from int, c rune) int {
	for i := from; i < len(r); i++ {
		if r[i] == c {
			return i
		}
	}
	return -1
}

func isBreak(c rune) bool     { return strings.ContainsRune(" \t\n;|&<>", c) }
func isNameStart(c rune) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isNameChar(c rune) bool  { return isNameStart(c) || c >= '0' && c <= '9' }

// The lexer works on runes, but command lines can hold bytes that aren't
// UTF-8 (Latin-1 file names, binary data in variables). Each such byte is
// carried as a lone surrogate rune, which real UTF-8 never decodes to, and
// turned back into the same byte when strings are rebuilt.
const rawByte = 0xDC00

func toRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for i := 0; i < len(s); {
		c, n := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && n == 1 {
			c = rawByte + rune(s[i])
		}
		out = append(out, c)
		i += n
	}
	return out
}

func writeRune(b *strings.Builder, c rune) {
	if c >= rawByte+0x80 && c <= rawByte+0xff {
		b.WriteByte(byte(c - rawByte))
	} else {
		b.WriteRune(c)
	}
}

func str(rs []rune) string {
	var b strings.Builder
	for _, c := range rs {
		writeRune(&b, c)
	}
	return b.String()
}

func str1(c rune) string { return str([]rune{c}) }
