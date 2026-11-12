// Package parser groups lexer tokens into lists of and-or chains of pipelines:
//
//	a | b && c || d ; e &
package parser

import (
	"errors"
	"fmt"
	"strings"

	"github.com/s501094/sara/internal/lexer"
)

type Redirect struct {
	Kind   lexer.Kind
	Target lexer.Word // nil for 2>&1 and >&2
}

type Command struct {
	Words  []lexer.Word
	Redirs []Redirect
}

// Pipeline is one or more commands joined by |.
type Pipeline []Command

// AndOr is pipelines joined by && / ||, optionally run in the background.
type AndOr struct {
	Pipes      []Pipeline
	Ops        []lexer.Kind // len(Pipes)-1 entries, each And or Or
	Background bool
	Pos, End   int // rune span in the source line
}

type List []AndOr

func Parse(toks []lexer.Token) (List, error) {
	var (
		list    List
		cur     AndOr
		pipe    Pipeline
		cmd     Command
		started bool
	)
	endCmd := func(near string) error {
		if len(cmd.Words) == 0 {
			if len(cmd.Redirs) > 0 {
				return errors.New("syntax error: redirection with no command")
			}
			return fmt.Errorf("syntax error near `%s'", near)
		}
		pipe = append(pipe, cmd)
		cmd = Command{}
		return nil
	}
	endPipe := func(near string) error {
		if err := endCmd(near); err != nil {
			return err
		}
		cur.Pipes = append(cur.Pipes, pipe)
		pipe = nil
		return nil
	}

	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if !started && t.Kind != lexer.Semi {
			cur.Pos, started = t.Pos, true
		}
		switch {
		case t.Kind == lexer.WordToken:
			cmd.Words = append(cmd.Words, t.Word)
			cur.End = t.End
		case t.Kind.NeedsTarget():
			if i+1 >= len(toks) || toks[i+1].Kind != lexer.WordToken {
				return nil, fmt.Errorf("syntax error: %s needs a file name", t.Kind)
			}
			i++
			cmd.Redirs = append(cmd.Redirs, Redirect{t.Kind, toks[i].Word})
			cur.End = toks[i].End
		case t.Kind.IsRedirect():
			cmd.Redirs = append(cmd.Redirs, Redirect{Kind: t.Kind})
			cur.End = t.End
		case t.Kind == lexer.Pipe:
			if err := endCmd("|"); err != nil {
				return nil, err
			}
		case t.Kind == lexer.And || t.Kind == lexer.Or:
			if err := endPipe(t.Kind.String()); err != nil {
				return nil, err
			}
			cur.Ops = append(cur.Ops, t.Kind)
		case t.Kind == lexer.Semi || t.Kind == lexer.Amp:
			if !started {
				continue // blank statement, e.g. trailing ;
			}
			if err := endPipe(t.Kind.String()); err != nil {
				return nil, err
			}
			cur.Background = t.Kind == lexer.Amp
			list = append(list, cur)
			cur, started = AndOr{}, false
		}
	}
	if started {
		if err := endPipe("newline"); err != nil {
			return nil, err
		}
		list = append(list, cur)
	}
	return list, nil
}

// String renders the chain back into shell syntax (without a trailing &).
func (a AndOr) String() string {
	var b strings.Builder
	for i, p := range a.Pipes {
		if i > 0 {
			b.WriteString(" " + a.Ops[i-1].String() + " ")
		}
		for j, c := range p {
			if j > 0 {
				b.WriteString(" | ")
			}
			for k, w := range c.Words {
				if k > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(w.String())
			}
			for _, r := range c.Redirs {
				b.WriteString(" " + r.Kind.String())
				if r.Target != nil {
					b.WriteString(" " + r.Target.String())
				}
			}
		}
	}
	return b.String()
}
