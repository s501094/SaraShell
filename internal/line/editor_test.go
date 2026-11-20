package line

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func testEditor(input string) (*Editor, *bytes.Buffer) {
	var out bytes.Buffer
	return &Editor{
		in:     bufio.NewReader(strings.NewReader(input)),
		out:    bufio.NewWriter(&out),
		fd:     -1, // not a terminal: width falls back to 80
		winchR: -1,
	}, &out
}

func TestWidths(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"abc", 3},
		{"日本語", 6},
		{"é", 1}, // e + combining acute
		{"a\nb\tc", 5},
		{"\x1b[31mred\x1b[0m $ ", 6},
	}
	for _, tt := range tests {
		if got := visibleWidth(tt.in); got != tt.want {
			t.Errorf("visibleWidth(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

func TestReadPaste(t *testing.T) {
	e, _ := testEditor("ls\r\nrm -rf x\x07\ttab\n\n\x1b[201~after")
	got := string(e.readPaste())
	if got != "ls\nrm -rf x\ttab" {
		t.Fatalf("got %q", got)
	}
	if r, _, _ := e.readRune(); r != 'a' {
		t.Fatalf("paste consumed text after the end marker: %q", r)
	}
}

// Pasting several lines must insert them, not run the first one.
func TestPasteDoesNotSubmit(t *testing.T) {
	e, _ := testEditor("\x1b[200~echo one\necho two\x1b[201~")
	e.prompt = "$ "
	r, _, _ := e.readRune()
	if r != 27 || e.readEscape() != "200~" {
		t.Fatal("paste start not recognised")
	}
	e.insert(e.readPaste())
	if string(e.buf) != "echo one\necho two" || e.pos != len(e.buf) {
		t.Fatalf("buf %q pos %d", string(e.buf), e.pos)
	}
}

func TestRefreshCursorWithWideChars(t *testing.T) {
	e, out := testEditor("")
	e.prompt, e.promptW = "$ ", 2
	e.buf = []rune("日本 x")
	e.pos = 2 // after 日本 = 4 columns
	e.refresh()
	// Cursor goes to column 2 + 4 = 6 on the first row.
	if s := out.String(); !strings.HasSuffix(s, "\r\x1b[6C") {
		t.Fatalf("got %q", s)
	}
	if !strings.Contains(out.String(), "日本 x") {
		t.Fatal("text not drawn")
	}
}

func TestRefreshShowsNewlinesAsOneColumn(t *testing.T) {
	e, out := testEditor("")
	e.prompt, e.promptW = "$ ", 2
	e.buf = []rune("a\nb")
	e.pos = 3
	e.refresh()
	if s := out.String(); !strings.Contains(s, "a↵b") || !strings.HasSuffix(s, "\r\x1b[5C") {
		t.Fatalf("got %q", s)
	}
}

func suggestEditor() (*Editor, *bytes.Buffer) {
	e, out := testEditor("")
	e.prompt, e.promptW = "$ ", 2
	e.Suggest = func(l string) string {
		if strings.HasPrefix("git commit -m fix", l) {
			return "git commit -m fix"
		}
		return ""
	}
	return e, out
}

func TestSuggestionDrawnDimAfterCursor(t *testing.T) {
	e, out := suggestEditor()
	e.buf, e.pos = []rune("git c"), 5
	e.refresh()
	s := out.String()
	if !strings.Contains(s, "git c\x1b[2mommit -m fix\x1b[0m") {
		t.Fatalf("suggestion not drawn: %q", s)
	}
	// Cursor stays after "git c": column 2+5.
	if !strings.HasSuffix(s, "\r\x1b[7C") {
		t.Fatalf("cursor moved into the suggestion: %q", s)
	}
}

func TestSuggestionAccept(t *testing.T) {
	e, _ := suggestEditor()
	e.buf, e.pos = []rune("git"), 3
	e.refresh()
	e.acceptSuggestionWord()
	if string(e.buf) != "git commit" {
		t.Fatalf("word accept: %q", string(e.buf))
	}
	e.refresh()
	e.forward()
	if string(e.buf) != "git commit -m fix" || e.pos != len(e.buf) {
		t.Fatalf("full accept: %q", string(e.buf))
	}
}

func TestNoSuggestionMidLine(t *testing.T) {
	e, out := suggestEditor()
	e.buf, e.pos = []rune("git c"), 2
	e.refresh()
	if strings.Contains(out.String(), "ommit") {
		t.Fatal("suggestion shown with cursor mid-line")
	}
	e.forward() // plain cursor move, no accept
	if string(e.buf) != "git c" || e.pos != 3 {
		t.Fatalf("buf %q pos %d", string(e.buf), e.pos)
	}
}

func menuEditor() (*Editor, *bytes.Buffer) {
	e, out := testEditor("")
	e.prompt, e.promptW = "$ ", 2
	e.Complete = func(string) (int, []Candidate) {
		return 4, []Candidate{{"--all", "show all"}, {"--almost", "almost all"}, {"--block", ""}}
	}
	e.buf, e.pos = []rune("cmd --"), 6
	return e, out
}

func TestMenuOpensAndCycles(t *testing.T) {
	e, out := menuEditor()
	e.complete() // common prefix "--" == word: no progress, menu opens
	if e.menu == nil {
		t.Fatal("menu not opened")
	}
	e.refresh()
	if s := out.String(); !strings.Contains(s, "--almost") || !strings.Contains(s, "almost all") {
		t.Fatalf("menu not drawn: %q", s)
	}
	e.menuKey('\t', "")
	if string(e.buf) != "cmd --all" {
		t.Fatalf("first Tab: %q", string(e.buf))
	}
	e.menuKey('\t', "")
	e.menuKey('\t', "")
	if string(e.buf) != "cmd --block" {
		t.Fatalf("third Tab: %q", string(e.buf))
	}
	e.menuKey(27, "Z") // Shift+Tab back
	if string(e.buf) != "cmd --almost" {
		t.Fatalf("Shift+Tab: %q", string(e.buf))
	}
	if !e.menuKey('\r', "") || string(e.buf) != "cmd --almost " || e.menu != nil {
		t.Fatalf("Enter should accept without running: %q", string(e.buf))
	}
}

func TestMenuEscRestores(t *testing.T) {
	e, _ := menuEditor()
	e.complete()
	e.menuKey(27, "B")
	e.menuKey(27, "esc")
	if string(e.buf) != "cmd --" || e.menu != nil {
		t.Fatalf("Esc: %q", string(e.buf))
	}
}

func TestMenuOtherKeyCloses(t *testing.T) {
	e, _ := menuEditor()
	e.complete()
	e.menuKey('\t', "")
	if e.menuKey('x', "") || e.menu != nil || string(e.buf) != "cmd --all" {
		t.Fatalf("typing should close the menu and keep the choice: %q", string(e.buf))
	}
	// Enter with nothing selected runs the line.
	e.buf, e.pos = []rune("cmd --"), 6
	e.complete()
	if e.menuKey('\r', "") {
		t.Fatal("Enter with no selection should fall through")
	}
}

func TestMenuLinesFitWidth(t *testing.T) {
	e, _ := testEditor("")
	var cands []Candidate
	for i := 0; i < 50; i++ {
		cands = append(cands, Candidate{Text: strings.Repeat("x", i%30) + "file", Desc: strings.Repeat("d", 200)})
	}
	e.buf, e.pos = []rune("ls "), 3
	e.openMenu(3, cands)
	lines := e.menuLines(40)
	if len(lines) != menuRows+1 {
		t.Fatalf("got %d lines", len(lines))
	}
	for _, l := range lines {
		if w := visibleWidth(l); w >= 40 {
			t.Fatalf("line too wide (%d): %q", w, l)
		}
	}
}

// Control characters in the buffer (pastes, completed file names) and in
// menu entries are drawn as symbols, never sent to the terminal raw.
func TestControlCharsNotSentRaw(t *testing.T) {
	e, out := testEditor("")
	e.prompt, e.promptW = "$ ", 2
	evil := "\x1b]0;pwned\x07\x1b[2J\u009b31m\x7f"
	e.Complete = func(string) (int, []Candidate) {
		return 4, []Candidate{{"x" + evil, "desc" + evil}, {"x2" + evil, ""}}
	}
	e.buf = []rune("cat " + evil + " x")
	e.pos = len(e.buf)
	e.complete()
	e.refresh()
	got := out.String()
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\u009b", "\x7f"} {
		if strings.Contains(got, bad) {
			t.Errorf("output contains %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "␛]0;pwned␇") {
		t.Errorf("control characters not shown as symbols: %q", got)
	}
	if w, want := bufWidth(e.buf), len(e.buf); w != want {
		t.Errorf("bufWidth = %d, want %d (one column per symbol)", w, want)
	}
}
