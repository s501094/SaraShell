// Package parser groups lexer tokens into a pipeline of commands.
package parser

import (
	"fmt"

	"github.com/s501094/sara/internal/lexer"
)

type Redirect struct {
	Kind   lexer.Kind
	Target string
}

type Command struct {
	Args   []string
	Redirs []Redirect
}

// Pipeline is one or more commands joined by |.
type Pipeline []Command

func Parse(toks []lexer.Token) (Pipeline, error) {
	if len(toks) == 0 {
		return nil, nil
	}
	var (
		p   Pipeline
		cur Command
	)
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch t.Kind {
		case lexer.Word:
			cur.Args = append(cur.Args, t.Val)
		case lexer.Pipe:
			if len(cur.Args) == 0 {
				return nil, fmt.Errorf("syntax error near unexpected token `|'")
			}
			p = append(p, cur)
			cur = Command{}
		default: // redirection
			if i+1 >= len(toks) || toks[i+1].Kind != lexer.Word {
				return nil, fmt.Errorf("syntax error: %s needs a file name", t.Kind)
			}
			i++
			cur.Redirs = append(cur.Redirs, Redirect{t.Kind, toks[i].Val})
		}
	}
	if len(cur.Args) == 0 {
		if len(p) > 0 {
			return nil, fmt.Errorf("syntax error: pipe with no command after it")
		}
		if len(cur.Redirs) > 0 {
			return nil, fmt.Errorf("syntax error: redirection with no command")
		}
		return nil, nil
	}
	return append(p, cur), nil
}
