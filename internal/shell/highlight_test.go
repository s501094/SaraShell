package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s501094/SaraShell/internal/theme"
)

// roleString encodes roles one letter per rune so expectations line up
// under the input:
//
//	c command  E error  p param  o option  q quote  e escape
//	$ operator r redirect ; end  # comment  k keyword . none   (uppercase U = underlined)
func roleString(roles []role) string {
	letters := map[role]byte{rNone: '.', rCommand: 'c', rError: 'E', rParam: 'p', rOption: 'o',
		rQuote: 'q', rEscape: 'e', rOperator: '$', rRedirect: 'r', rEnd: ';', rComment: '#', rKeyword: 'k'}
	var b strings.Builder
	for _, ro := range roles {
		if ro&underline != 0 {
			b.WriteByte('U')
			continue
		}
		b.WriteByte(letters[ro])
	}
	return b.String()
}

func TestHighlightRoles(t *testing.T) {
	inTempDir(t)
	os.WriteFile("file.txt", nil, 0o644)
	s := New()
	s.aliases["ll"] = "ls -l"

	tests := []struct{ in, want string }{
		{`ls -la`, `cc.ooo`},
		{`echo hi`, `cccc.pp`},
		{`nosuchcmdxyz arg`, `EEEEEEEEEEEE.ppp`},
		{`ll`, `cc`},
		{`echo "hi $HOME"`, `cccc.qqqq$$$$$q`},
		{`echo 'a b'`, `cccc.qqqqq`},
		{`echo a\ b`, `cccc.peep`},
		{`ls *.go ~`, `cc.$ppp.U`}, // ~ exists, so it's underlined like fish
		{`ls | wc -l`, `cc.;.cc.oo`},
		{`true && echo ok || false`, `cccc.$$.cccc.pp.$$.ccccc`},
		{`make 2>&1 > out.log`, `cccc.rrrr.r.rrrrrrr`},
		{`sleep 5 &`, `ccccc.p.;`},
		{`echo a; ls`, `cccc.p;.cc`},
		{`echo hi # note`, `cccc.pp.######`},
		{`FOO=1 env`, `ppppp.ccc`},
		{`echo "unterminated`, `cccc.qqqqqqqqqqqqq`},
		{`cat file.txt`, `ccc.UUUUUUUU`},
		{`cat fil`, `ccc.UUU`}, // prefix of a file, at end of line
		{`cat fil x`, `ccc.ppp.p`},
		{`echo $(ls -l) $1`, `cccc.$$$$$$$$.$$`},
		{"echo `date`", "cccc.$$$$$$"},
		{`echo "a$(pwd)"`, `cccc.qq$$$$$$q`},
		{`$(which ls) x`, `$$$$$$$$$$$.p`}, // dynamic command: never an error
		{`echo $(unterminated`, `cccc.$$$$$$$$$$$$$$`},
		{`if true; then ls; fi`, `kk.cccc;.kkkk.cc;.kk`},
		{`for x in a b; do echo $x; done`, `kkk.p.kk.p.p;.kk.cccc.$$;.kkkk`},
		{`while ! false; do :; done`, `kkkkk.k.ccccc;.kk.c;.kkkk`},
		{`greet() { echo hi; }`, `ccccccc.k.cccc.pp;.k`},
		{`((i++))`, `$$$$$$$`},
		{`echo if`, `cccc.pp`}, // only a keyword in command position
	}
	for _, tt := range tests {
		if got := roleString(s.highlightRoles(tt.in)); got != tt.want {
			t.Errorf("%q\n  got  %s\n  want %s", tt.in, got, tt.want)
		}
	}
}

func TestHighlightKeepsText(t *testing.T) {
	s := New()
	s.Theme = theme.FromVars(nil, false)
	for _, in := range []string{`ls -la | grep "x $Y" > out &`, `echo héllo`, `'open`, ``, `echo $(ls "x" | wc) ` + "`a`"} {
		out := s.Highlight(in)
		if stripANSI(out) != in {
			t.Errorf("Highlight changed visible text: %q -> %q", in, stripANSI(out))
		}
	}
	if !strings.Contains(s.Highlight("ls"), "\x1b[34m") {
		t.Errorf("command not colored blue: %q", s.Highlight("ls"))
	}
}

func TestCommandIndex(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "my-tool")
	os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "not-exec"), nil, 0o644)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s := New()
	s.cmds.ensure(os.Getenv("PATH"), 0)
	s.cmds.wait()
	if !s.commandExists("my-tool") || s.commandExists("not-exec") || s.commandExists("definitely-missing-zz") {
		t.Fatal("index lookups wrong")
	}
	if !s.commandExists("cd") || !s.commandExists("/bin/sh") {
		t.Fatal("builtin or path lookup wrong")
	}
	// A PATH change triggers a rebuild that sees new directories.
	dir2 := t.TempDir()
	os.WriteFile(filepath.Join(dir2, "newer-tool"), nil, 0o755)
	t.Setenv("PATH", dir2+string(os.PathListSeparator)+os.Getenv("PATH"))
	s.commandExists("x")
	s.cmds.wait()
	if !s.commandExists("newer-tool") {
		t.Fatal("index not rebuilt after PATH change")
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
