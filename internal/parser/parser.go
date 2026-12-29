// Package parser turns lexer tokens into a syntax tree:
//
//	list     = and-or { (";" | "&" | newline) and-or }
//	and-or   = ["!"] pipeline { ("&&" | "||") ["!"] pipeline }
//	pipeline = command { "|" command }
//	command  = simple | compound [redirects]
//	compound = if | while | until | for | "{" list "}" | function | "((" expr "))"
package parser

import (
	"errors"
	"fmt"
	"strings"

	"github.com/s501094/SaraShell/internal/lexer"
)

// ErrIncomplete means the input ended inside a construct (an open if,
// a trailing |, ...). An interactive shell reads another line.
var ErrIncomplete = errors.New("syntax error: unexpected end of input")

type Redirect struct {
	Kind   lexer.Kind
	Target lexer.Word // nil for 2>&1 and >&2
}

// Command is a simple command (Words) or a compound one (Compound).
// Redirects apply to either.
type Command struct {
	Words    []lexer.Word
	Redirs   []Redirect
	Compound *Compound
}

// Pipeline is one or more commands joined by |.
type Pipeline []Command

// AndOr is pipelines joined by && / ||, optionally run in the background.
type AndOr struct {
	Pipes      []Pipeline
	Ops        []lexer.Kind // len(Pipes)-1 entries, each And or Or
	Bang       []bool       // per pipeline: negated with !
	Background bool
	Pos, End   int // rune span in the source line
}

type List []AndOr

type CompoundKind int

const (
	If CompoundKind = iota
	While
	Until
	For
	Group   // { list; }
	FuncDef // name() compound
	Arith   // (( expr ))
)

type Compound struct {
	Kind    CompoundKind
	Conds   []List // If: one per if/elif. While/Until: the condition
	Bodies  []List // If: one per if/elif. Others: the body
	Else    List
	HasElse bool

	Var   string       // For
	Words []lexer.Word // For: the words after "in"
	HasIn bool         // For: false means iterate over "$@"

	Name string   // FuncDef
	Func *Command // FuncDef: the body (a compound command)

	Expr string // Arith
}

// reserved words, recognised only as the first word of a command.
var reserved = map[string]bool{
	"if": true, "then": true, "elif": true, "else": true, "fi": true,
	"while": true, "until": true, "do": true, "done": true, "for": true,
	"{": true, "}": true, "function": true, "!": true,
}

// IsReserved reports whether w is a reserved word.
func IsReserved(w string) bool { return reserved[w] }

func Parse(toks []lexer.Token) (List, error) {
	p := &parser{toks: toks}
	list, err := p.list()
	if err != nil {
		return nil, err
	}
	if p.i < len(p.toks) { // e.g. a stray "fi"
		return nil, p.errNear()
	}
	return list, nil
}

type parser struct {
	toks  []lexer.Token
	i     int
	depth int
}

// MaxDepth limits how deeply commands can nest. Recursing deeper would
// overflow the stack, and Go aborts the whole process when that happens.
const MaxDepth = 1000

var ErrTooDeep = errors.New("commands nested too deeply")

func (p *parser) peek() *lexer.Token {
	if p.i < len(p.toks) {
		return &p.toks[p.i]
	}
	return nil
}

// keyword returns the current token if it's an unquoted reserved word.
func (p *parser) keyword() string {
	if t := p.peek(); t != nil && t.Kind == lexer.WordToken {
		if s, ok := t.Word.Literal(); ok && reserved[s] {
			return s
		}
	}
	return ""
}

func (p *parser) skipSemis() {
	for p.i < len(p.toks) && p.toks[p.i].Kind == lexer.Semi {
		p.i++
	}
}

func (p *parser) errNear() error {
	t := p.peek()
	if t == nil {
		return ErrIncomplete
	}
	near := t.Kind.String()
	if t.Kind == lexer.WordToken {
		near = t.Word.String()
	}
	return fmt.Errorf("syntax error near `%s'", near)
}

// list parses and-or chains until the input ends or one of terms (reserved
// words) starts a command. With terms, running out of input is incomplete.
func (p *parser) list(terms ...string) (List, error) {
	var l List
	for {
		p.skipSemis()
		if p.i >= len(p.toks) {
			if len(terms) > 0 {
				return nil, ErrIncomplete
			}
			return l, nil
		}
		if kw := p.keyword(); kw != "" && contains(terms, kw) {
			return l, nil
		}
		ao, err := p.andOr()
		if err != nil {
			return nil, err
		}
		switch t := p.peek(); {
		case t == nil:
		case t.Kind == lexer.Semi:
			p.i++
		case t.Kind == lexer.Amp:
			ao.Background = true
			p.i++
		case contains(terms, p.keyword()):
			// "fi done": a compound command can end right before a
			// terminator (a simple command would have eaten the word).
		default:
			return nil, p.errNear()
		}
		l = append(l, ao)
	}
}

func (p *parser) andOr() (AndOr, error) {
	ao := AndOr{Pos: p.toks[p.i].Pos}
	for {
		bang := false
		if p.keyword() == "!" {
			bang = true
			p.i++
		}
		pl, err := p.pipeline()
		if err != nil {
			return ao, err
		}
		ao.Pipes = append(ao.Pipes, pl)
		ao.Bang = append(ao.Bang, bang)
		ao.End = p.toks[p.i-1].End
		t := p.peek()
		if t == nil || (t.Kind != lexer.And && t.Kind != lexer.Or) {
			return ao, nil
		}
		ao.Ops = append(ao.Ops, t.Kind)
		p.i++
		p.skipSemis() // a newline may follow && / ||
		if p.i >= len(p.toks) {
			return ao, ErrIncomplete
		}
	}
}

func (p *parser) pipeline() (Pipeline, error) {
	var pl Pipeline
	for {
		c, err := p.command()
		if err != nil {
			return nil, err
		}
		pl = append(pl, c)
		if t := p.peek(); t == nil || t.Kind != lexer.Pipe {
			return pl, nil
		}
		p.i++
		p.skipSemis() // a newline may follow |
		if p.i >= len(p.toks) {
			return nil, ErrIncomplete
		}
	}
}

func (p *parser) command() (Command, error) {
	if p.depth++; p.depth > MaxDepth {
		return Command{}, ErrTooDeep
	}
	defer func() { p.depth-- }()
	t := p.peek()
	if t == nil {
		return Command{}, ErrIncomplete
	}
	var (
		comp *Compound
		err  error
	)
	switch kw := p.keyword(); kw {
	case "if":
		comp, err = p.ifCmd()
	case "while", "until":
		comp, err = p.whileCmd(kw)
	case "for":
		comp, err = p.forCmd()
	case "{":
		comp, err = p.group()
	case "function":
		p.i++
		comp, err = p.funcDef(true)
	case "":
		if t.Kind == lexer.ArithCmd {
			comp = &Compound{Kind: Arith, Expr: t.Text}
			p.i++
		} else if isFuncName(p.toks, p.i) {
			comp, err = p.funcDef(false)
		} else {
			return p.simple()
		}
	default: // then, fi, done, ... where a command should start
		return Command{}, p.errNear()
	}
	if err != nil {
		return Command{}, err
	}
	c := Command{Compound: comp}
	if comp.Kind != FuncDef {
		err = p.redirects(&c)
	}
	return c, err
}

func (p *parser) simple() (Command, error) {
	var c Command
	for p.i < len(p.toks) {
		t := p.toks[p.i]
		if t.Kind == lexer.WordToken {
			c.Words = append(c.Words, t.Word)
			p.i++
			continue
		}
		if !t.Kind.IsRedirect() {
			break
		}
		if err := p.redirects(&c); err != nil {
			return c, err
		}
	}
	if len(c.Words) == 0 {
		if len(c.Redirs) > 0 {
			return c, errors.New("syntax error: redirection with no command")
		}
		return c, p.errNear()
	}
	return c, nil
}

// redirects parses any redirections at the current position into c.
func (p *parser) redirects(c *Command) error {
	for p.i < len(p.toks) {
		t := p.toks[p.i]
		switch {
		case t.Kind.NeedsTarget():
			if p.i+1 >= len(p.toks) || p.toks[p.i+1].Kind != lexer.WordToken {
				return fmt.Errorf("syntax error: %s needs a file name", t.Kind)
			}
			c.Redirs = append(c.Redirs, Redirect{t.Kind, p.toks[p.i+1].Word})
			p.i += 2
		case t.Kind.IsRedirect():
			c.Redirs = append(c.Redirs, Redirect{Kind: t.Kind})
			p.i++
		default:
			return nil
		}
	}
	return nil
}

// expect consumes the reserved word kw.
func (p *parser) expect(kw string) error {
	if p.keyword() != kw {
		return p.errNear()
	}
	p.i++
	return nil
}

// nonEmpty parses a list that must contain at least one command.
func (p *parser) nonEmpty(terms ...string) (List, error) {
	l, err := p.list(terms...)
	if err == nil && len(l) == 0 {
		err = p.errNear()
	}
	return l, err
}

func (p *parser) ifCmd() (*Compound, error) {
	p.i++ // if
	c := &Compound{Kind: If}
	for {
		cond, err := p.nonEmpty("then")
		if err != nil {
			return nil, err
		}
		p.i++ // then
		body, err := p.nonEmpty("elif", "else", "fi")
		if err != nil {
			return nil, err
		}
		c.Conds, c.Bodies = append(c.Conds, cond), append(c.Bodies, body)
		kw := p.keyword()
		p.i++
		switch kw {
		case "elif":
			continue
		case "else":
			if c.Else, err = p.nonEmpty("fi"); err != nil {
				return nil, err
			}
			c.HasElse = true
			p.i++ // fi
		}
		return c, nil
	}
}

func (p *parser) whileCmd(kw string) (*Compound, error) {
	p.i++
	c := &Compound{Kind: While}
	if kw == "until" {
		c.Kind = Until
	}
	cond, err := p.nonEmpty("do")
	if err != nil {
		return nil, err
	}
	p.i++ // do
	body, err := p.nonEmpty("done")
	if err != nil {
		return nil, err
	}
	p.i++ // done
	c.Conds, c.Bodies = []List{cond}, []List{body}
	return c, nil
}

func (p *parser) forCmd() (*Compound, error) {
	p.i++ // for
	t := p.peek()
	if t == nil {
		return nil, ErrIncomplete
	}
	name, ok := t.Word.Literal()
	if t.Kind != lexer.WordToken || !ok || !validName(name) {
		return nil, fmt.Errorf("syntax error: bad for loop variable")
	}
	p.i++
	c := &Compound{Kind: For, Var: name}
	if t := p.peek(); t != nil && t.Kind == lexer.WordToken {
		if w, ok := t.Word.Literal(); ok && w == "in" {
			c.HasIn = true
			for p.i++; p.i < len(p.toks) && p.toks[p.i].Kind == lexer.WordToken; p.i++ {
				c.Words = append(c.Words, p.toks[p.i].Word)
			}
		}
	}
	p.skipSemis()
	if p.i >= len(p.toks) {
		return nil, ErrIncomplete
	}
	if err := p.expect("do"); err != nil {
		return nil, err
	}
	body, err := p.nonEmpty("done")
	if err != nil {
		return nil, err
	}
	p.i++ // done
	c.Bodies = []List{body}
	return c, nil
}

func (p *parser) group() (*Compound, error) {
	p.i++ // {
	body, err := p.nonEmpty("}")
	if err != nil {
		return nil, err
	}
	p.i++ // }
	return &Compound{Kind: Group, Bodies: []List{body}}, nil
}

// isFuncName reports whether toks[i] starts a "name() ..." or "name () ..."
// function definition.
func isFuncName(toks []lexer.Token, i int) bool {
	w, ok := toks[i].Word.Literal()
	if toks[i].Kind != lexer.WordToken || !ok {
		return false
	}
	if name, found := strings.CutSuffix(w, "()"); found {
		return validFuncName(name)
	}
	if i+1 < len(toks) && toks[i+1].Kind == lexer.WordToken {
		if next, ok := toks[i+1].Word.Literal(); ok && next == "()" {
			return validFuncName(w)
		}
	}
	return false
}

// funcDef parses "name() compound", "name () compound" or (after the
// function keyword) "name [()] compound".
func (p *parser) funcDef(keyword bool) (*Compound, error) {
	t := p.peek()
	if t == nil {
		return nil, ErrIncomplete
	}
	w, ok := t.Word.Literal()
	if t.Kind != lexer.WordToken || !ok {
		return nil, p.errNear()
	}
	name, parens := strings.CutSuffix(w, "()")
	if !validFuncName(name) || (!keyword && !parens && !isFuncName(p.toks, p.i)) {
		return nil, fmt.Errorf("syntax error: `%s': not a valid function name", w)
	}
	p.i++
	if !parens {
		if t := p.peek(); t != nil && t.Kind == lexer.WordToken {
			if s, _ := t.Word.Literal(); s == "()" {
				p.i++
			}
		}
	}
	p.skipSemis()
	body, err := p.command()
	if err != nil {
		return nil, err
	}
	if body.Compound == nil || body.Compound.Kind == FuncDef {
		return nil, fmt.Errorf("syntax error: function body of `%s' must be a compound command like { ...; }", name)
	}
	return &Compound{Kind: FuncDef, Name: name, Func: &body}, nil
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// validFuncName allows the characters people use in function names
// (my-func, git.st) but nothing that would need quoting.
func validFuncName(s string) bool {
	if s == "" || reserved[s] {
		return false
	}
	for _, c := range s {
		if strings.ContainsRune(" \t\n;&|<>()'\"\\$`=/*?[]{}~#", c) {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---- rendering back to source (used to run code in subshells) ----

// String renders the list as one line of shell syntax.
func (l List) String() string {
	parts := make([]string, len(l))
	for i, ao := range l {
		parts[i] = ao.String()
		if ao.Background {
			parts[i] += " &"
		}
	}
	return strings.Join(parts, "; ")
}

// String renders the chain back into shell syntax (without a trailing &).
func (a AndOr) String() string {
	var b strings.Builder
	for i, p := range a.Pipes {
		if i > 0 {
			b.WriteString(" " + a.Ops[i-1].String() + " ")
		}
		if i < len(a.Bang) && a.Bang[i] {
			b.WriteString("! ")
		}
		for j, c := range p {
			if j > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(c.String())
		}
	}
	return b.String()
}

func (c Command) String() string {
	var b strings.Builder
	if c.Compound != nil {
		b.WriteString(c.Compound.String())
	}
	for k, w := range c.Words {
		ws := w.String()
		if k == 0 && c.Compound == nil && IsReserved(ws) {
			ws = `\` + ws // a command named "!" or "if" (after a redirect)
		}
		if k > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(ws)
	}
	for _, r := range c.Redirs {
		b.WriteString(" " + r.Kind.String())
		if r.Target != nil {
			b.WriteString(" " + r.Target.String())
		}
	}
	return b.String()
}

func (c *Compound) String() string {
	switch c.Kind {
	case If:
		var b strings.Builder
		for i := range c.Conds {
			kw := "if "
			if i > 0 {
				kw = "elif "
			}
			b.WriteString(kw + c.Conds[i].String() + "; then " + c.Bodies[i].String() + "; ")
		}
		if c.HasElse {
			b.WriteString("else " + c.Else.String() + "; ")
		}
		return b.String() + "fi"
	case While, Until:
		kw := "while "
		if c.Kind == Until {
			kw = "until "
		}
		return kw + c.Conds[0].String() + "; do " + c.Bodies[0].String() + "; done"
	case For:
		s := "for " + c.Var
		if c.HasIn {
			s += " in"
			for _, w := range c.Words {
				s += " " + w.String()
			}
		}
		return s + "; do " + c.Bodies[0].String() + "; done"
	case Group:
		return "{ " + c.Bodies[0].String() + "; }"
	case FuncDef:
		return c.Name + "() " + c.Func.String()
	case Arith:
		return "((" + c.Expr + "))"
	}
	return ""
}
