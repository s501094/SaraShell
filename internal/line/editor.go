// Package line is a small raw-mode line editor: cursor movement, history,
// emacs-style shortcuts and tab completion. It owns rendering so later stages
// can add syntax highlighting and autosuggestions.
package line

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// ErrInterrupt is returned when the user presses Ctrl+C.
var ErrInterrupt = errors.New("interrupt")

// Completer receives the text before the cursor and returns the rune index
// where the word being completed starts, plus the candidates for it.
type Completer func(before string) (start int, cands []string)

type Editor struct {
	Complete Completer
	History  []string

	in  *bufio.Reader
	out *bufio.Writer
	fd  int

	// per-ReadLine state
	prompt    string
	promptW   int
	buf       []rune
	pos       int
	cursorRow int // rows between the prompt's first row and the cursor
}

func New() *Editor {
	return &Editor{
		in:  bufio.NewReader(os.Stdin),
		out: bufio.NewWriter(os.Stdout),
		fd:  int(os.Stdin.Fd()),
	}
}

// AddHistory records a line, skipping blanks and immediate repeats.
func (e *Editor) AddHistory(s string) {
	if strings.TrimSpace(s) == "" {
		return
	}
	if n := len(e.History); n > 0 && e.History[n-1] == s {
		return
	}
	e.History = append(e.History, s)
}

// ReadLine shows prompt and returns the edited line. It returns io.EOF on
// Ctrl+D at an empty line and ErrInterrupt on Ctrl+C.
func (e *Editor) ReadLine(prompt string) (string, error) {
	old, err := term.MakeRaw(e.fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(e.fd, old)

	e.prompt, e.promptW = prompt, visibleWidth(prompt)
	e.buf, e.pos, e.cursorRow = e.buf[:0], 0, 0
	histIdx, draft := len(e.History), ""

	e.refresh()
	for {
		r, _, err := e.in.ReadRune()
		if err != nil {
			return "", err
		}
		switch r {
		case '\r', '\n':
			e.pos = len(e.buf)
			e.refresh()
			e.write("\r\n")
			return string(e.buf), nil
		case 3: // Ctrl+C
			e.pos = len(e.buf)
			e.refresh()
			e.write("^C\r\n")
			return "", ErrInterrupt
		case 4: // Ctrl+D
			if len(e.buf) == 0 {
				e.write("\r\n")
				return "", io.EOF
			}
			e.deleteAt(e.pos)
		case 127, 8: // Backspace
			if e.pos > 0 {
				e.pos--
				e.deleteAt(e.pos)
			}
		case 1: // Ctrl+A
			e.pos = 0
		case 5: // Ctrl+E
			e.pos = len(e.buf)
		case 2: // Ctrl+B
			e.move(-1)
		case 6: // Ctrl+F
			e.move(1)
		case 11: // Ctrl+K
			e.buf = e.buf[:e.pos]
		case 21: // Ctrl+U
			e.buf = append(e.buf[:0], e.buf[e.pos:]...)
			e.pos = 0
		case 23: // Ctrl+W
			e.deleteWordBack()
		case 12: // Ctrl+L
			e.write("\x1b[H\x1b[2J")
			e.cursorRow = 0
		case 16: // Ctrl+P
			histIdx, draft = e.history(histIdx, draft, -1)
		case 14: // Ctrl+N
			histIdx, draft = e.history(histIdx, draft, 1)
		case '\t':
			e.complete()
		case 27: // escape sequence
			switch e.readEscape() {
			case "A":
				histIdx, draft = e.history(histIdx, draft, -1)
			case "B":
				histIdx, draft = e.history(histIdx, draft, 1)
			case "C":
				e.move(1)
			case "D":
				e.move(-1)
			case "H", "1~", "7~":
				e.pos = 0
			case "F", "4~", "8~":
				e.pos = len(e.buf)
			case "3~":
				e.deleteAt(e.pos)
			}
		default:
			if r >= 32 {
				e.buf = append(e.buf, 0)
				copy(e.buf[e.pos+1:], e.buf[e.pos:])
				e.buf[e.pos] = r
				e.pos++
			}
		}
		e.refresh()
	}
}

// readEscape reads the rest of an ESC sequence like "[A" or "[3~" and returns
// the part after the bracket.
func (e *Editor) readEscape() string {
	b, _, err := e.in.ReadRune()
	if err != nil || (b != '[' && b != 'O') {
		return ""
	}
	var seq strings.Builder
	for {
		c, _, err := e.in.ReadRune()
		if err != nil {
			return ""
		}
		seq.WriteRune(c)
		if c >= 0x40 && c <= 0x7e { // final byte
			return seq.String()
		}
	}
}

func (e *Editor) move(d int) {
	e.pos = max(0, min(len(e.buf), e.pos+d))
}

func (e *Editor) deleteAt(i int) {
	if i < len(e.buf) {
		e.buf = append(e.buf[:i], e.buf[i+1:]...)
	}
}

func (e *Editor) deleteWordBack() {
	i := e.pos
	for i > 0 && e.buf[i-1] == ' ' {
		i--
	}
	for i > 0 && e.buf[i-1] != ' ' {
		i--
	}
	e.buf = append(e.buf[:i], e.buf[e.pos:]...)
	e.pos = i
}

func (e *Editor) history(idx int, draft string, d int) (int, string) {
	n := idx + d
	if n < 0 || n > len(e.History) {
		return idx, draft
	}
	if idx == len(e.History) {
		draft = string(e.buf)
	}
	if n == len(e.History) {
		e.buf = []rune(draft)
	} else {
		e.buf = []rune(e.History[n])
	}
	e.pos = len(e.buf)
	return n, draft
}

func (e *Editor) complete() {
	if e.Complete == nil {
		return
	}
	start, cands := e.Complete(string(e.buf[:e.pos]))
	if len(cands) == 0 {
		return
	}
	word := string(e.buf[start:e.pos])
	var insert string
	switch {
	case len(cands) == 1:
		insert = cands[0]
		if !strings.HasSuffix(insert, "/") {
			insert += " "
		}
	default:
		insert = commonPrefix(cands)
		if insert == word { // no progress: show the options
			e.listCandidates(cands)
			return
		}
	}
	rest := append([]rune(insert), e.buf[e.pos:]...)
	e.buf = append(e.buf[:start], rest...)
	e.pos = start + utf8.RuneCountInString(insert)
}

func (e *Editor) listCandidates(cands []string) {
	w := e.width()
	colW := 0
	for _, c := range cands {
		colW = max(colW, utf8.RuneCountInString(c)+2)
	}
	cols := max(1, w/colW)
	rows := (len(cands) + cols - 1) / cols
	// move cursor to the end of the input, then below it
	end := e.pos
	e.pos = len(e.buf)
	e.refresh()
	e.pos = end
	e.write("\r\n")
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			i := c*rows + r
			if i >= len(cands) {
				break
			}
			e.write(cands[i] + strings.Repeat(" ", colW-utf8.RuneCountInString(cands[i])))
		}
		e.write("\r\n")
	}
	e.cursorRow = 0
}

// refresh redraws prompt + buffer, handling lines that wrap the terminal.
func (e *Editor) refresh() {
	w := e.width()
	if e.cursorRow > 0 {
		fmt.Fprintf(e.out, "\x1b[%dA", e.cursorRow)
	}
	e.out.WriteString("\r\x1b[J")
	e.out.WriteString(e.prompt)
	e.out.WriteString(string(e.buf))

	total := e.promptW + len(e.buf)
	if total > 0 && total%w == 0 {
		e.out.WriteString("\r\n") // force the pending wrap so the math holds
	}
	endRow := total / w
	cur := e.promptW + e.pos
	curRow, curCol := cur/w, cur%w
	if up := endRow - curRow; up > 0 {
		fmt.Fprintf(e.out, "\x1b[%dA", up)
	}
	e.out.WriteString("\r")
	if curCol > 0 {
		fmt.Fprintf(e.out, "\x1b[%dC", curCol)
	}
	e.cursorRow = curRow
	e.out.Flush()
}

func (e *Editor) write(s string) {
	e.out.WriteString(s)
	e.out.Flush()
}

func (e *Editor) width() int {
	if w, _, err := term.GetSize(e.fd); err == nil && w > 0 {
		return w
	}
	return 80
}

// visibleWidth counts runes, skipping ANSI escape sequences.
func visibleWidth(s string) int {
	n, inEsc := 0, false
	for _, r := range s {
		switch {
		case inEsc:
			if r >= 0x40 && r <= 0x7e && r != '[' {
				inEsc = false
			}
		case r == 0x1b:
			inEsc = true
		default:
			n++
		}
	}
	return n
}

func commonPrefix(ss []string) string {
	p := ss[0]
	for _, s := range ss[1:] {
		for !strings.HasPrefix(s, p) {
			_, size := utf8.DecodeLastRuneInString(p)
			p = p[:len(p)-size]
		}
	}
	return p
}
