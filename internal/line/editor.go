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
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/s501094/SaraShell/internal/history"
)

// ErrInterrupt is returned when the user presses Ctrl+C.
var ErrInterrupt = errors.New("interrupt")

// Completer receives the text before the cursor and returns the rune index
// where the word being completed starts, plus the candidates for it.
type Completer func(before string) (start int, cands []Candidate)

type Editor struct {
	Complete  Completer
	Highlight func(line string) string // adds colors; must not change visible text
	History   *history.History         // may be nil
	// Suggest returns a full line starting with the input (fish-style
	// autosuggestion), or "". It's shown dimmed after the cursor.
	Suggest         func(line string) string
	SuggestionStyle string // ANSI style for the suggestion; "" = dim
	// Reprompt, if set, is called after Wake to get a new prompt.
	Reprompt func() string

	in  *bufio.Reader
	out *bufio.Writer
	fd  int

	// Self-pipe that becomes readable when the terminal is resized (byte 0)
	// or Wake is called (byte 1), so a blocked read can wake up and redraw.
	// -1 if unavailable.
	winchR, winchW int
	searching      bool // Ctrl+R owns the prompt

	// per-ReadLine state
	prompt    string
	promptW   int
	buf       []rune
	pos       int
	cursorRow int    // rows between the prompt's first row and the cursor
	histIdx   int    // position while browsing history; len(lines) = editing
	draft     string // what was typed before browsing; also the search prefix
	suggest   []rune // suggested text after the end of buf, as last drawn
	noSuggest bool   // hide the suggestion (final draw, searching)
	menu      *menu  // open completion menu, or nil
}

func New() *Editor {
	e := &Editor{
		in:     bufio.NewReader(os.Stdin),
		out:    bufio.NewWriter(os.Stdout),
		fd:     int(os.Stdin.Fd()),
		winchR: -1,
		winchW: -1,
	}
	var p [2]int
	if unix.Pipe2(p[:], unix.O_NONBLOCK|unix.O_CLOEXEC) == nil {
		e.winchR, e.winchW = p[0], p[1]
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGWINCH)
		go func() {
			for range sigs {
				unix.Write(p[1], []byte{0}) // non-blocking: a full pipe is fine
			}
		}()
	}
	return e
}

// readRune reads one key, redrawing the line whenever the terminal is
// resized while waiting.
func (e *Editor) readRune() (rune, int, error) {
	for e.winchR >= 0 && e.in.Buffered() == 0 {
		fds := []unix.PollFd{
			{Fd: int32(e.fd), Events: unix.POLLIN},
			{Fd: int32(e.winchR), Events: unix.POLLIN},
		}
		if _, err := unix.Poll(fds, -1); err != nil {
			if err == unix.EINTR {
				continue
			}
			break
		}
		if fds[1].Revents&unix.POLLIN != 0 {
			var buf [64]byte
			resize, wake := false, false
			for {
				n, _ := unix.Read(e.winchR, buf[:])
				if n <= 0 {
					break
				}
				for _, b := range buf[:n] {
					resize = resize || b == 0
					wake = wake || b == 1
				}
			}
			if wake && e.Reprompt != nil && !e.searching {
				e.prompt = e.Reprompt()
				e.promptW = visibleWidth(e.prompt)
			}
			if resize || wake {
				e.resized()
			}
		}
		if fds[0].Revents != 0 {
			break
		}
	}
	return e.in.ReadRune()
}

// Wake makes a blocked ReadLine call Reprompt and redraw. Safe to call
// from any goroutine; if no ReadLine is running it happens on the next.
func (e *Editor) Wake() {
	if e.winchW >= 0 {
		unix.Write(e.winchW, []byte{1})
	}
}

// resized redraws after a terminal resize. Terminals reflow wrapped lines,
// so the cursor's row within the input is recomputed for the new width.
func (e *Editor) resized() {
	if e.prompt == "" && len(e.buf) == 0 {
		return
	}
	e.cursorRow = (e.promptW + bufWidth(e.buf[:e.pos])) / e.width()
	e.refresh()
}

func (e *Editor) histLines() []string {
	if e.History == nil {
		return nil
	}
	return e.History.Lines
}

// ReadLine shows prompt and returns the edited line. It returns io.EOF on
// Ctrl+D at an empty line and ErrInterrupt on Ctrl+C.
func (e *Editor) ReadLine(prompt string) (string, error) {
	old, err := term.MakeRaw(e.fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(e.fd, old)
	// Bracketed paste: the terminal marks pasted text, so a pasted newline
	// is inserted instead of running the line.
	e.write("\x1b[?2004h")
	defer e.write("\x1b[?2004l")

	e.prompt, e.promptW = prompt, visibleWidth(prompt)
	e.buf, e.pos, e.cursorRow = e.buf[:0], 0, 0
	e.histIdx, e.draft = len(e.histLines()), ""
	e.suggest, e.noSuggest, e.menu = nil, false, nil
	defer func() { e.noSuggest, e.menu = false, nil }()

	accept := func() (string, error) {
		e.pos = len(e.buf)
		e.noSuggest = true // don't leave the suggestion on screen
		e.refresh()
		e.write("\r\n")
		return string(e.buf), nil
	}

	e.refresh()
	for {
		r, _, err := e.readRune()
		if err != nil {
			return "", err
		}
		before, browsing := string(e.buf), e.histIdx
		var seq string
		if r == 27 {
			seq = e.readEscape()
		}
		if e.menu != nil && e.menuKey(r, seq) {
			e.refresh()
			continue
		}
		switch r {
		case '\r', '\n':
			return accept()
		case 3: // Ctrl+C
			e.pos = len(e.buf)
			e.noSuggest = true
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
		case 5: // Ctrl+E: end of line, then take the suggestion
			e.end()
		case 2: // Ctrl+B
			e.move(-1)
		case 6: // Ctrl+F
			e.forward()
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
			e.histMove(-1)
		case 14: // Ctrl+N
			e.histMove(1)
		case 18: // Ctrl+R
			if e.reverseSearch() {
				return accept()
			}
		case '\t':
			e.complete()
		case 27: // escape sequence
			switch seq {
			case "A":
				e.histMove(-1)
			case "B":
				e.histMove(1)
			case "C":
				e.forward()
			case "D":
				e.move(-1)
			case "H", "1~", "7~":
				e.pos = 0
			case "F", "4~", "8~":
				e.end()
			case "3~":
				e.deleteAt(e.pos)
			case "1;5D", "1;3D", "alt-b": // Ctrl/Alt+Left
				e.pos = e.wordLeft()
			case "1;5C", "1;3C", "alt-f": // Ctrl/Alt+Right
				if e.pos == len(e.buf) && len(e.suggest) > 0 {
					e.acceptSuggestionWord()
				} else {
					e.pos = e.wordRight()
				}
			case "200~":
				e.insert(e.readPaste())
			case "esc", "Z": // lone Esc, Shift+Tab: nothing to do
			case "alt-d":
				e.buf = append(e.buf[:e.pos], e.buf[e.wordRight():]...)
			case "alt-\x7f":
				e.deleteWordBack()
			}
		default:
			if r >= 32 {
				e.insert([]rune{r})
			}
		}
		// Editing a recalled line starts a fresh prefix search on next Up.
		if e.histIdx == browsing && string(e.buf) != before {
			e.histIdx = len(e.histLines())
		}
		e.refresh()
	}
}

// readEscape reads the rest of an ESC sequence and returns the part after
// "[" / "O" (e.g. "A", "3~", "1;5C"), or "alt-x" for ESC followed by x.
func (e *Editor) readEscape() string {
	// Terminals send a whole sequence at once; ESC with nothing after it
	// is the Esc key.
	if e.in.Buffered() == 0 && e.fd >= 0 {
		fds := []unix.PollFd{{Fd: int32(e.fd), Events: unix.POLLIN}}
		if n, _ := unix.Poll(fds, 30); n <= 0 {
			return "esc"
		}
	}
	b, _, err := e.readRune()
	if err != nil {
		return ""
	}
	if b != '[' && b != 'O' {
		return "alt-" + string(b)
	}
	var seq strings.Builder
	for {
		c, _, err := e.readRune()
		if err != nil {
			return ""
		}
		seq.WriteRune(c)
		if c >= 0x40 && c <= 0x7e { // final byte
			return seq.String()
		}
	}
}

func (e *Editor) insert(rs []rune) {
	e.buf = append(e.buf[:e.pos], append(rs, e.buf[e.pos:]...)...)
	e.pos += len(rs)
}

// readPaste reads bracketed-paste text up to ESC[201~. Line endings become
// \n, other control characters are dropped, and trailing newlines are
// removed so pasting a copied line doesn't leave an empty line behind.
func (e *Editor) readPaste() []rune {
	const end = "\x1b[201~"
	var out []rune
	for {
		r, _, err := e.readRune()
		if err != nil {
			break
		}
		out = append(out, r)
		if n := len(out); n >= len(end) && string(out[n-len(end):]) == end {
			out = out[:n-len(end)]
			break
		}
	}
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimRight(text, "\n")
	clean := make([]rune, 0, len(text))
	for _, r := range text {
		if r >= 32 && r != 127 || r == '\n' || r == '\t' {
			clean = append(clean, r)
		}
	}
	return clean
}

// forward moves right, or takes the whole suggestion at the end of line.
func (e *Editor) forward() {
	if e.pos == len(e.buf) && len(e.suggest) > 0 {
		e.buf = append(e.buf, e.suggest...)
		e.pos = len(e.buf)
		return
	}
	e.move(1)
}

func (e *Editor) end() {
	e.pos = len(e.buf)
	e.forward()
}

// acceptSuggestionWord takes the suggestion up to the end of its next word.
func (e *Editor) acceptSuggestionWord() {
	i := 0
	for i < len(e.suggest) && e.suggest[i] == ' ' {
		i++
	}
	for i < len(e.suggest) && e.suggest[i] != ' ' {
		i++
	}
	e.buf = append(e.buf, e.suggest[:i]...)
	e.pos = len(e.buf)
}

// updateSuggestion recomputes the suggestion for the current input. It is
// only shown with the cursor at the end of a non-empty line.
func (e *Editor) updateSuggestion() {
	e.suggest = nil
	if e.Suggest == nil || e.noSuggest || e.menu != nil || len(e.buf) == 0 || e.pos != len(e.buf) {
		return
	}
	cur := string(e.buf)
	if s := e.Suggest(cur); len(s) > len(cur) && strings.HasPrefix(s, cur) {
		e.suggest = []rune(s[len(cur):])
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

func (e *Editor) wordLeft() int {
	i := e.pos
	for i > 0 && e.buf[i-1] == ' ' {
		i--
	}
	for i > 0 && e.buf[i-1] != ' ' {
		i--
	}
	return i
}

func (e *Editor) wordRight() int {
	i, n := e.pos, len(e.buf)
	for i < n && e.buf[i] == ' ' {
		i++
	}
	for i < n && e.buf[i] != ' ' {
		i++
	}
	return i
}

func (e *Editor) deleteWordBack() {
	i := e.wordLeft()
	e.buf = append(e.buf[:i], e.buf[e.pos:]...)
	e.pos = i
}

// histMove steps through history. Like fish, if something was typed before
// browsing, only entries starting with that text are shown.
func (e *Editor) histMove(d int) {
	lines := e.histLines()
	if e.histIdx >= len(lines) {
		e.histIdx = len(lines)
		e.draft = string(e.buf)
	}
	cur := string(e.buf)
	for i := e.histIdx + d; i >= 0 && i <= len(lines); i += d {
		if i == len(lines) {
			e.histIdx = i
			e.setBuf(e.draft)
			return
		}
		if strings.HasPrefix(lines[i], e.draft) && lines[i] != cur {
			e.histIdx = i
			e.setBuf(lines[i])
			return
		}
	}
}

func (e *Editor) setBuf(s string) {
	e.buf = []rune(s)
	e.pos = len(e.buf)
}

// reverseSearch implements Ctrl+R incremental search. It returns true if
// the user pressed Enter to run the match.
func (e *Editor) reverseSearch() bool {
	lines := e.histLines()
	origBuf, origPos := string(e.buf), e.pos
	origPrompt, origW := e.prompt, e.promptW
	e.noSuggest, e.searching = true, true
	defer func() { e.prompt, e.promptW, e.noSuggest, e.searching = origPrompt, origW, false, false }()

	var query []rune
	idx, failed := len(lines), false
	search := func(from int) {
		q := string(query)
		for i := min(from, len(lines)-1); i >= 0; i-- {
			if off := strings.Index(lines[i], q); off >= 0 {
				idx, failed = i, false
				e.buf = []rune(lines[i])
				e.pos = utf8.RuneCountInString(lines[i][:off])
				return
			}
		}
		failed = true
	}
	for {
		label := "(reverse-i-search)"
		if failed {
			label = "(failed reverse-i-search)"
		}
		e.prompt = fmt.Sprintf("%s`%s': ", label, string(query))
		e.promptW = visibleWidth(e.prompt)
		e.refresh()

		r, _, err := e.readRune()
		if err != nil {
			return false
		}
		switch {
		case r == 18: // Ctrl+R again: older match
			if len(query) > 0 {
				search(idx - 1)
			}
		case r == 127 || r == 8:
			if len(query) > 0 {
				query = query[:len(query)-1]
				search(len(lines) - 1)
			}
		case r == '\r' || r == '\n':
			return true
		case r == 27 && e.in.Buffered() > 0: // arrow etc.: keep match, stop
			e.readEscape()
			return false
		case r == 7 || r == 3 || r == 27: // Ctrl+G, Ctrl+C, Esc: cancel
			e.buf, e.pos = []rune(origBuf), origPos
			return false
		case r >= 32:
			query = append(query, r)
			search(idx)
		default: // any other control key: keep the match for editing
			return false
		}
	}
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
	if len(cands) == 1 {
		insert = cands[0].Text
		if !strings.HasSuffix(insert, "/") {
			insert += " "
		}
	} else {
		texts := make([]string, len(cands))
		for i, c := range cands {
			texts[i] = c.Text
		}
		insert = commonPrefix(texts)
		if utf8.RuneCountInString(insert) <= utf8.RuneCountInString(word) { // no progress: show the menu
			e.openMenu(start, cands)
			return
		}
	}
	rest := append([]rune(insert), e.buf[e.pos:]...)
	e.buf = append(e.buf[:start], rest...)
	e.pos = start + utf8.RuneCountInString(insert)
}

// refresh redraws prompt + buffer, handling lines that wrap the terminal.
func (e *Editor) refresh() {
	w := e.width()
	if e.cursorRow > 0 {
		fmt.Fprintf(e.out, "\x1b[%dA", e.cursorRow)
	}
	e.out.WriteString("\r\x1b[J")
	e.out.WriteString(e.prompt)
	text := visibleString(e.buf)
	if e.Highlight != nil {
		text = e.Highlight(text)
	}
	// Pasted newlines and tabs are shown as one column each.
	e.out.WriteString(displayReplacer.Replace(text))
	e.updateSuggestion()
	if len(e.suggest) > 0 {
		style := e.SuggestionStyle
		if style == "" {
			style = "\x1b[2m"
		}
		e.out.WriteString(style + displayReplacer.Replace(visibleString(e.suggest)) + "\x1b[0m")
	}

	total := e.promptW + bufWidth(e.buf) + bufWidth(e.suggest)
	if total > 0 && total%w == 0 {
		e.out.WriteString("\r\n") // force the pending wrap so the math holds
	}
	if e.menu != nil {
		lines := e.menuLines(w)
		for _, l := range lines {
			e.out.WriteString("\r\n" + l)
		}
		if len(lines) > 0 {
			fmt.Fprintf(e.out, "\x1b[%dA", len(lines)) // back to the input's last row
		}
	}
	endRow := total / w
	cur := e.promptW + bufWidth(e.buf[:e.pos])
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

var displayReplacer = strings.NewReplacer("\n", "↵", "\t", " ")

// runeCols is how many terminal columns r takes when displayed: 2 for wide
// (CJK, most emoji), 0 for combining marks, 1 for the ↵ / space that
// newline and tab are drawn as.
func runeCols(r rune) int {
	if r == '\n' || r == '\t' {
		return 1
	}
	return runewidth.RuneWidth(visibleRune(r))
}

// visibleRune maps control characters (other than newline and tab, which
// displayReplacer handles) to printable symbols: ESC is shown as ␛. Text
// from pastes or file names must never reach the terminal as escape
// sequences, which could rewrite the screen or set the window title.
func visibleRune(r rune) rune {
	switch {
	case r == '\n' || r == '\t':
		return r
	case r < 0x20:
		return 0x2400 + r // Control Pictures block
	case r == 0x7f:
		return 0x2421 // ␡
	case r >= 0x80 && r < 0xa0: // C1 controls (CSI, OSC, ...)
		return '?'
	}
	return r
}

// visibleString converts rs one rune for one rune, so highlighting
// positions still line up.
func visibleString(rs []rune) string {
	out := make([]rune, len(rs))
	for i, r := range rs {
		out[i] = visibleRune(r)
	}
	return string(out)
}

func bufWidth(rs []rune) int {
	n := 0
	for _, r := range rs {
		n += runeCols(r)
	}
	return n
}

// visibleWidth counts display columns, skipping ANSI escape sequences.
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
			n += runeCols(r)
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
