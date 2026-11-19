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
