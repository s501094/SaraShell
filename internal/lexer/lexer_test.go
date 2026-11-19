package lexer

import (
	"reflect"
	"testing"
)

var env = map[string]string{"HOME": "/home/t", "NAME": "sara", "?": "3"}

// render turns tokens into readable strings: words are expanded with env and
// marked with * where they contain unquoted glob characters.
func render(toks []Token) []string {
	var out []string
	for _, t := range toks {
		if t.Kind != WordToken {
			out = append(out, t.Kind.String())
			continue
		}
		s := ""
		for _, p := range t.Word {
			switch p.Kind {
			case Lit:
				s += p.Text
			case Var:
				s += env[p.Text]
			case Tilde:
				s += "/home/t"
			}
		}
		out = append(out, s)
	}
	return out
}

func TestLex(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{`echo hello world`, []string{"echo", "hello", "world"}},
		{`echo "hello world"`, []string{"echo", "hello world"}},
		{`echo 'a  b' "c  d"`, []string{"echo", "a  b", "c  d"}},
		{`cd My\ Folder`, []string{"cd", "My Folder"}},
		{`echo "" x`, []string{"echo", "", "x"}},
		{`echo a"b"'c'`, []string{"echo", "abc"}},
		{`echo $NAME ${NAME}x "$NAME!" '$NAME'`, []string{"echo", "sara", "sarax", "sara!", "$NAME"}},
		{`echo $? $ $1x`, []string{"echo", "3", "$", "x"}}, // $1 is a positional parameter
		{`echo "say \"hi\" \$5"`, []string{"echo", `say "hi" $5`}},
		{`ls ~ ~/src a~b`, []string{"ls", "/home/t", "/home/t/src", "a~b"}},
		{`echo hi # comment`, []string{"echo", "hi"}},
		{`echo a#b`, []string{"echo", "a#b"}},
		{`ls|grep go>out`, []string{"ls", "|", "grep", "go", ">", "out"}},
		{`cmd >> log 2> err 2>> e2 < in`, []string{"cmd", ">>", "log", "2>", "err", "2>>", "e2", "<", "in"}},
		{`echo 12>x`, []string{"echo", "12", ">", "x"}},
		{`make 2>&1 | less`, []string{"make", "2>&1", "|", "less"}},
		{`echo err >&2; echo x 1>&2`, []string{"echo", "err", ">&2", ";", "echo", "x", ">&2"}},
		{`cmd &> all &>> more`, []string{"cmd", "&>", "all", "&>>", "more"}},
		{`a && b || c; d & e`, []string{"a", "&&", "b", "||", "c", ";", "d", "&", "e"}},
		{"a\nb # c\nd", []string{"a", ";", "b", ";", "d"}},
		{`echo héllo`, []string{"echo", "héllo"}},
	}
	for _, tt := range tests {
		toks, err := Lex(tt.in)
		if err != nil {
			t.Errorf("Lex(%q) error: %v", tt.in, err)
			continue
		}
		if got := render(toks); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Lex(%q)\n got  %q\n want %q", tt.in, got, tt.want)
		}
	}
}

func TestQuotedFlags(t *testing.T) {
	toks, _ := Lex(`*.go "*.go" \*.go a'*'`)
	want := []Word{
		{{Kind: Lit, Text: "*.go"}},
		{{Kind: Lit, Text: "*.go", Quoted: true}},
		{{Kind: Lit, Text: "*", Quoted: true}, {Kind: Lit, Text: ".go"}},
		{{Kind: Lit, Text: "a"}, {Kind: Lit, Text: "*", Quoted: true}},
	}
	for i, w := range want {
		if !reflect.DeepEqual(toks[i].Word, w) {
			t.Errorf("word %d = %+v, want %+v", i, toks[i].Word, w)
		}
	}
}

func TestWordStringRoundTrip(t *testing.T) {
	for _, in := range []string{`a`, `"a b"`, `it\'s`, `'x'"$NAME"y`, `~/src`, `*.go`, `"*.go"`, `$HOME/a\ b`, `a\;b`} {
		toks, _ := Lex(in)
		again, err := Lex(toks[0].Word.String())
		if err != nil || len(again) != 1 || !reflect.DeepEqual(again[0].Word, toks[0].Word) {
			t.Errorf("round trip %q -> %q -> %+v", in, toks[0].Word.String(), again)
		}
	}
}

func TestLexUnterminated(t *testing.T) {
	for _, in := range []string{`echo "abc`, `echo 'abc`} {
		if _, err := Lex(in); err != ErrUnterminated {
			t.Errorf("Lex(%q) err = %v, want ErrUnterminated", in, err)
		}
	}
}

func TestLexCmdSubst(t *testing.T) {
	toks, err := Lex(`echo a$(ls "x)" | wc -l)b "q$(pwd)" ` + "`date`")
	if err != nil {
		t.Fatal(err)
	}
	w := toks[1].Word
	if len(w) != 3 || w[1].Kind != Cmd || w[1].Text != `ls "x)" | wc -l` {
		t.Fatalf("got %#v", w)
	}
	if q := toks[2].Word; q[len(q)-1].Kind != Cmd || !q[len(q)-1].Quoted {
		t.Fatalf("quoted: %#v", q)
	}
	if b := toks[3].Word; b[0].Kind != Cmd || b[0].Text != "date" {
		t.Fatalf("backtick: %#v", b)
	}
	// String() round-trips.
	again, err := Lex(toks[1].Word.String())
	if err != nil || again[0].Word[1].Text != w[1].Text {
		t.Fatalf("round trip: %v %#v", err, again)
	}
}
