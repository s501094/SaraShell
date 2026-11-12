package lexer

import (
	"reflect"
	"testing"
)

var env = Env{
	Get: func(k string) string {
		return map[string]string{"HOME": "/home/t", "NAME": "sara", "EMPTY": ""}[k]
	},
	Home:       "/home/t",
	LastStatus: "3",
}

func words(ss ...string) []Token {
	out := make([]Token, len(ss))
	for i, s := range ss {
		out[i] = Token{Word, s}
	}
	return out
}

func TestLex(t *testing.T) {
	tests := []struct {
		in   string
		want []Token
	}{
		{`echo hello world`, words("echo", "hello", "world")},
		{`echo "hello world"`, words("echo", "hello world")},
		{`echo 'a  b' "c  d"`, words("echo", "a  b", "c  d")},
		{`cd My\ Folder`, words("cd", "My Folder")},
		{`echo "" x`, words("echo", "", "x")},
		{`echo a"b"'c'`, words("echo", "abc")},
		{`echo $NAME ${NAME}x "$NAME!" '$NAME'`, words("echo", "sara", "sarax", "sara!", "$NAME")},
		{`echo $? $ $1x`, words("echo", "3", "$", "$1x")},
		{`echo "say \"hi\" \$5"`, words("echo", `say "hi" $5`)},
		{`ls ~ ~/src a~b`, words("ls", "/home/t", "/home/t/src", "a~b")},
		{`echo hi # comment`, words("echo", "hi")},
		{`echo a#b`, words("echo", "a#b")},
		{`echo $EMPTY`, words("echo")},
		{`ls|grep go>out`, []Token{{Word, "ls"}, {Kind: Pipe}, {Word, "grep"}, {Word, "go"}, {Kind: RedirOut}, {Word, "out"}}},
		{`cmd >> log 2> err 2>> err2 < in`, []Token{{Word, "cmd"}, {Kind: RedirAppend}, {Word, "log"}, {Kind: RedirErr}, {Word, "err"}, {Kind: RedirErrAppend}, {Word, "err2"}, {Kind: RedirIn}, {Word, "in"}}},
		{`echo 12>x`, []Token{{Word, "echo"}, {Word, "12"}, {Kind: RedirOut}, {Word, "x"}}},
		{`echo héllo`, words("echo", "héllo")},
	}
	for _, tt := range tests {
		got, err := Lex(tt.in, env)
		if err != nil {
			t.Errorf("Lex(%q) error: %v", tt.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Lex(%q)\n got  %v\n want %v", tt.in, got, tt.want)
		}
	}
}

func TestLexUnterminated(t *testing.T) {
	for _, in := range []string{`echo "abc`, `echo 'abc`} {
		if _, err := Lex(in, env); err != ErrUnterminated {
			t.Errorf("Lex(%q) err = %v, want ErrUnterminated", in, err)
		}
	}
}
