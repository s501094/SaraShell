package shell

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/s501094/SaraShell/internal/lexer"
)

// arith evaluates a $((...)) / ((...)) expression with 64-bit integers.
// Supported, highest precedence first:
//
//	x++ x--   ++x --x + - ! ~   **   * / %   + -   << >>   < <= > >=
//	== !=   &   ^   |   &&   ||   ?:   = += -= *= /= %= <<= >>= &= ^= |=   ,
//
// Bare names and $names are variables (unset or empty = 0); numbers can be
// decimal, 0x hex or 0 octal.
func (s *Shell) arith(expr string) (int64, error) {
	// Like bash, expand $(...), `...` and $vars first, as in "...".
	if strings.ContainsAny(expr, "$`") && !strings.Contains(expr, `"`) {
		toks, err := lexer.Lex(`"` + expr + `"`)
		if err != nil || len(toks) != 1 {
			return 0, fmt.Errorf("bad expression")
		}
		expr = s.expandString(toks[0].Word)
	}
	p := &arithParser{s: s, src: expr}
	p.next()
	v, err := p.comma()
	if err == nil && p.tok != "" {
		err = fmt.Errorf("syntax error near `%s'", p.tok)
	}
	return v, err
}

type arithParser struct {
	s     *Shell
	src   string
	pos   int
	tok   string // current token; "" at end
	skip  int    // >0 while parsing a branch that isn't evaluated
	depth int    // nesting of ( and unary operators
}

const maxArithDepth = 1000 // deeper would risk overflowing the stack

var arithOps = []string{
	"<<=", ">>=", "**", "++", "--", "<<", ">>", "<=", ">=", "==", "!=", "&&", "||",
	"+=", "-=", "*=", "/=", "%=", "&=", "^=", "|=",
	"+", "-", "*", "/", "%", "<", ">", "=", "!", "~", "&", "^", "|", "?", ":", "(", ")", ",",
}

func (p *arithParser) next() {
	for p.pos < len(p.src) && strings.ContainsRune(" \t\n", rune(p.src[p.pos])) {
		p.pos++
	}
	if p.pos >= len(p.src) {
		p.tok = ""
		return
	}
	start := p.pos
	c := p.src[p.pos]
	switch {
	case c >= '0' && c <= '9':
		for p.pos < len(p.src) && isAlnum(p.src[p.pos]) {
			p.pos++
		}
	case c == '$' || c == '_' || isAlpha(c):
		if c == '$' {
			p.pos++
			if p.pos < len(p.src) && p.src[p.pos] == '{' {
				if end := strings.IndexByte(p.src[p.pos:], '}'); end > 0 {
					p.pos += end + 1
					p.tok = p.src[start:p.pos]
					return
				}
			}
		}
		for p.pos < len(p.src) && (isAlnum(p.src[p.pos]) || p.src[p.pos] == '_') {
			p.pos++
		}
	default:
		for _, op := range arithOps {
			if strings.HasPrefix(p.src[p.pos:], op) {
				p.pos += len(op)
				p.tok = op
				return
			}
		}
		p.pos++
	}
	p.tok = p.src[start:p.pos]
}

func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isAlnum(c byte) bool { return isAlpha(c) || c >= '0' && c <= '9' }

// varName returns the variable a token names: x, $x or ${x}.
func varName(tok string) (string, bool) {
	name := strings.TrimPrefix(tok, "$")
	if strings.HasPrefix(name, "{") && strings.HasSuffix(name, "}") {
		name = name[1 : len(name)-1]
	}
	if validName(name) || tok[0] == '$' && len(name) == 1 && strings.Contains("0123456789#?$!", name) {
		return name, true
	}
	return "", false
}

func (p *arithParser) getVar(name string) (int64, error) {
	v := strings.TrimSpace(p.s.lookupVar(name))
	if v == "" {
		return 0, nil
	}
	n, err := parseArithNum(v)
	if err != nil {
		return 0, fmt.Errorf("%s: value %q is not a number", name, v)
	}
	return n, nil
}

func (p *arithParser) setVar(name string, v int64) {
	if p.skip == 0 {
		p.s.setVar(name, strconv.FormatInt(v, 10))
	}
}

// parseArithNum reads a decimal, 0x hex or 0 octal integer with an
// optional sign (C syntax, as in bash; not Go's 1_000, 0b1 or 0o7).
func parseArithNum(s string) (int64, error) {
	digits := s
	if s != "" && (s[0] == '-' || s[0] == '+') {
		digits = s[1:]
	}
	base := 10
	switch {
	case len(digits) > 1 && (digits[:2] == "0x" || digits[:2] == "0X"):
		base, digits = 16, digits[2:]
	case len(digits) > 1 && digits[0] == '0':
		base, digits = 8, digits[1:]
	}
	// An explicit base makes ParseUint reject signs, prefixes and "_".
	u, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, err
	}
	if s[0] == '-' {
		if u > 1<<63 {
			return 0, strconv.ErrRange
		}
		return int64(-u), nil
	}
	if u > 1<<63-1 {
		return 0, strconv.ErrRange
	}
	return int64(u), nil
}

func (p *arithParser) expect(tok string) error {
	if p.tok != tok {
		if p.tok == "" {
			return fmt.Errorf("missing `%s'", tok)
		}
		return fmt.Errorf("syntax error near `%s'", p.tok)
	}
	p.next()
	return nil
}

func (p *arithParser) comma() (int64, error) {
	v, err := p.assign()
	for err == nil && p.tok == "," {
		p.next()
		v, err = p.assign()
	}
	return v, err
}

var assignOps = map[string]string{
	"=": "", "+=": "+", "-=": "-", "*=": "*", "/=": "/", "%=": "%",
	"<<=": "<<", ">>=": ">>", "&=": "&", "^=": "^", "|=": "|",
}

func (p *arithParser) assign() (int64, error) {
	// Look ahead for NAME op= ...
	if name, ok := varName(p.tok); ok && p.tok[0] != '$' {
		save, savePos := p.tok, p.pos
		p.next()
		if op, isAssign := assignOps[p.tok]; isAssign {
			p.next()
			rhs, err := p.assign()
			if err != nil {
				return 0, err
			}
			v := rhs
			if op != "" {
				cur, err := p.getVar(name)
				if err != nil {
					return 0, err
				}
				if v, err = p.binop(op, cur, rhs); err != nil {
					return 0, err
				}
			}
			p.setVar(name, v)
			return v, nil
		}
		p.tok, p.pos = save, savePos
	}
	return p.ternary()
}

func (p *arithParser) ternary() (int64, error) {
	cond, err := p.binary(0)
	if err != nil || p.tok != "?" {
		return cond, err
	}
	p.next()
	if cond == 0 {
		p.skip++
	}
	a, err := p.assign()
	if cond == 0 {
		p.skip--
	}
	if err != nil {
		return 0, err
	}
	if err := p.expect(":"); err != nil {
		return 0, err
	}
	if cond != 0 {
		p.skip++
	}
	b, err := p.ternary()
	if cond != 0 {
		p.skip--
	}
	if cond != 0 {
		return a, err
	}
	return b, err
}

// binary precedence levels, lowest first.
var binLevels = [][]string{
	{"||"}, {"&&"}, {"|"}, {"^"}, {"&"}, {"==", "!="}, {"<", "<=", ">", ">="},
	{"<<", ">>"}, {"+", "-"}, {"*", "/", "%"},
}

func (p *arithParser) binary(level int) (int64, error) {
	if level == len(binLevels) {
		return p.power()
	}
	left, err := p.binary(level + 1)
	for err == nil && contains(binLevels[level], p.tok) {
		op := p.tok
		p.next()
		// Short-circuit: the right side is parsed but not evaluated.
		short := (op == "&&" && left == 0) || (op == "||" && left != 0)
		if short {
			p.skip++
		}
		var right int64
		right, err = p.binary(level + 1)
		if short {
			p.skip--
		}
		if err == nil {
			left, err = p.binop(op, left, right)
		}
	}
	return left, err
}

func (p *arithParser) power() (int64, error) {
	base, err := p.unary()
	if err != nil || p.tok != "**" {
		return base, err
	}
	p.next()
	exp, err := p.power() // right-associative
	if err != nil {
		return 0, err
	}
	return p.binop("**", base, exp)
}

func (p *arithParser) unary() (int64, error) {
	if p.depth++; p.depth > maxArithDepth {
		return 0, errors.New("expression nested too deeply")
	}
	defer func() { p.depth-- }()
	switch op := p.tok; op {
	case "+", "-", "!", "~":
		p.next()
		v, err := p.unary()
		switch op {
		case "-":
			v = -v
		case "!":
			v = b2i(v == 0)
		case "~":
			v = ^v
		}
		return v, err
	case "++", "--":
		p.next()
		name, ok := varName(p.tok)
		if !ok {
			return 0, fmt.Errorf("%s needs a variable", op)
		}
		p.next()
		v, err := p.getVar(name)
		if op == "++" {
			v++
		} else {
			v--
		}
		p.setVar(name, v)
		return v, err
	}
	return p.postfix()
}

func (p *arithParser) postfix() (int64, error) {
	if name, ok := varName(p.tok); ok {
		p.next()
		v, err := p.getVar(name)
		if err != nil {
			return 0, err
		}
		if p.tok == "++" || p.tok == "--" {
			if p.tok == "++" {
				p.setVar(name, v+1)
			} else {
				p.setVar(name, v-1)
			}
			p.next()
		}
		return v, nil
	}
	return p.primary()
}

func (p *arithParser) primary() (int64, error) {
	switch tok := p.tok; {
	case tok == "":
		return 0, errors.New("expression expected")
	case tok == "(":
		p.next()
		v, err := p.comma()
		if err != nil {
			return 0, err
		}
		return v, p.expect(")")
	case tok[0] >= '0' && tok[0] <= '9':
		p.next()
		n, err := parseArithNum(tok)
		if err != nil {
			return 0, fmt.Errorf("invalid number `%s'", tok)
		}
		return n, nil
	}
	return 0, fmt.Errorf("syntax error near `%s'", p.tok)
}

func (p *arithParser) binop(op string, a, b int64) (int64, error) {
	switch op {
	case "+":
		return a + b, nil
	case "-":
		return a - b, nil
	case "*":
		return a * b, nil
	case "/", "%":
		if b == 0 {
			if p.skip > 0 {
				return 0, nil
			}
			return 0, errors.New("division by zero")
		}
		if op == "/" {
			return a / b, nil
		}
		return a % b, nil
	case "**":
		if b < 0 {
			return 0, errors.New("exponent less than 0")
		}
		r := int64(1) // by squaring: huge exponents stay fast
		for ; b > 0; b >>= 1 {
			if b&1 == 1 {
				r *= a
			}
			a *= a
		}
		return r, nil
	case "<<":
		return a << uint64(b&63), nil
	case ">>":
		return a >> uint64(b&63), nil
	case "<":
		return b2i(a < b), nil
	case "<=":
		return b2i(a <= b), nil
	case ">":
		return b2i(a > b), nil
	case ">=":
		return b2i(a >= b), nil
	case "==":
		return b2i(a == b), nil
	case "!=":
		return b2i(a != b), nil
	case "&":
		return a & b, nil
	case "^":
		return a ^ b, nil
	case "|":
		return a | b, nil
	case "&&":
		return b2i(a != 0 && b != 0), nil
	case "||":
		return b2i(a != 0 || b != 0), nil
	}
	return 0, fmt.Errorf("unknown operator %s", op)
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// clip shortens an expression for an error message.
func clip(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:57]) + "..."
	}
	return s
}
