package line

import (
	"fmt"
	"strings"

	"github.com/mattn/go-runewidth"
)

// Candidate is one completion; Desc is shown beside it in the menu.
type Candidate struct{ Text, Desc string }

// menu is the completion menu shown under the line after a Tab that
// can't make progress. Tab / arrows select a candidate (inserting it),
// Enter keeps it, Esc puts back what was typed, other keys close the menu.
type menu struct {
	cands []Candidate
	sel   int    // -1 until something is selected
	start int    // rune index where the word starts
	orig  []rune // the word as it was typed
	cur   int    // runes the word currently occupies in buf
}

const menuRows = 8 // rows of candidates shown at once

func (e *Editor) openMenu(start int, cands []Candidate) {
	word := append([]rune(nil), e.buf[start:e.pos]...)
	e.menu = &menu{cands: cands, sel: -1, start: start, orig: word, cur: len(word)}
}

// replaceWord puts text where the word being completed is.
func (e *Editor) replaceWord(text []rune) {
	m := e.menu
	end := min(m.start+m.cur, len(e.buf))
	rest := append(append([]rune(nil), text...), e.buf[end:]...)
	e.buf = append(e.buf[:m.start], rest...)
	e.pos = m.start + len(text)
	m.cur = len(text)
}

func (e *Editor) menuSelect(i int) {
	n := len(e.menu.cands)
	e.menu.sel = (i%n + n) % n
	e.replaceWord([]rune(e.menu.cands[e.menu.sel].Text))
}

// menuKey handles a key while the menu is open. seq is the escape
// sequence for r == 27. It returns false if the key should then be
// processed normally (the menu is closed either way, except for
// navigation keys).
func (e *Editor) menuKey(r rune, seq string) bool {
	m := e.menu
	switch {
	case r == '\t' || r == 27 && (seq == "B" || seq == "C"): // Tab, Down, Right
		e.menuSelect(m.sel + 1)
		return true
	case r == 27 && (seq == "Z" || seq == "A" || seq == "D"): // Shift+Tab, Up, Left
		if m.sel < 0 {
			m.sel = 0
		}
		e.menuSelect(m.sel - 1)
		return true
	case r == '\r' || r == '\n':
		e.menu = nil
		if m.sel < 0 {
			return false // nothing chosen: Enter runs the line
		}
		if t := m.cands[m.sel].Text; !strings.HasSuffix(t, "/") {
			e.insert([]rune{' '})
		}
		return true
	case r == 27 && seq == "esc" || r == 7: // Esc, Ctrl+G: undo
		e.replaceWord(m.orig)
		e.menu = nil
		return true
	}
	e.menu = nil
	return false
}

// displayName shows only the last path element of file candidates.
func displayName(text string) string {
	trimmed := strings.TrimSuffix(text, "/")
	if i := strings.LastIndexByte(trimmed, '/'); i >= 0 {
		return text[i+1:]
	}
	return text
}

// menuLines renders the menu, each line narrower than width w.
func (e *Editor) menuLines(w int) []string {
	m := e.menu
	n := len(m.cands)
	names := make([]string, n)
	nameW, hasDesc := 0, false
	for i, c := range m.cands {
		names[i] = visibleString([]rune(displayName(c.Text)))
		nameW = max(nameW, runewidth.StringWidth(names[i]))
		hasDesc = hasDesc || c.Desc != ""
	}
	avail := max(w-1, 10)
	item := func(i, width int) string {
		s := runewidth.FillRight(runewidth.Truncate(names[i], width, "…"), width)
		if i == m.sel {
			return "\x1b[7m" + s + "\x1b[0m"
		}
		return s
	}
	var lines []string
	if hasDesc { // one per row: name, then the description dimmed
		nameW = min(nameW, avail/2)
		first := max(0, m.sel-menuRows+1)
		for i := first; i < n && i < first+menuRows; i++ {
			line := item(i, nameW)
			if d := visibleString([]rune(m.cands[i].Desc)); d != "" {
				if room := avail - nameW - 2; room > 3 {
					line += "  \x1b[2m" + runewidth.Truncate(d, room, "…") + "\x1b[0m"
				}
			}
			lines = append(lines, line)
		}
		if n > menuRows {
			lines = append(lines, e.menuStatus(n))
		}
		return lines
	}
	// Grid, filled column by column.
	colW := min(nameW+2, avail)
	cols := max(1, avail/colW)
	rows := (n + cols - 1) / cols
	first := 0
	if m.sel >= 0 {
		first = max(0, m.sel%rows-menuRows+1)
	}
	for r := first; r < rows && r < first+menuRows; r++ {
		var b strings.Builder
		for c := 0; c < cols; c++ {
			if i := c*rows + r; i < n {
				b.WriteString(item(i, colW-2) + "  ")
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	if rows > menuRows {
		lines = append(lines, e.menuStatus(n))
	}
	return lines
}

func (e *Editor) menuStatus(n int) string {
	if e.menu.sel < 0 {
		return fmt.Sprintf("\x1b[2m%d candidates — Tab to select\x1b[0m", n)
	}
	return fmt.Sprintf("\x1b[2m%d of %d\x1b[0m", e.menu.sel+1, n)
}
