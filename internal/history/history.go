// Package history keeps command history in memory and appends every entry
// to a file, so concurrent sessions don't overwrite each other.
package history

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type History struct {
	Lines []string // oldest first, no duplicates
	Max   int
	path  string
}

// DefaultPath is $XDG_DATA_HOME/sara/history (~/.local/share/sara/history).
func DefaultPath() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "sara", "history")
}

// Load reads the history file. A missing file is not an error.
func Load(path string, max int) *History {
	h := &History{Max: max, path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		return h
	}
	raw := strings.Split(string(data), "\n")
	for i, l := range raw {
		raw[i] = decode(l)
	}
	// Keep the most recent occurrence of each line.
	seen := make(map[string]bool, len(raw))
	var rev []string
	for i := len(raw) - 1; i >= 0 && len(rev) < max; i-- {
		if l := raw[i]; l != "" && !seen[l] {
			seen[l] = true
			rev = append(rev, l)
		}
	}
	h.Lines = make([]string, len(rev))
	for i, l := range rev {
		h.Lines[len(rev)-1-i] = l
	}
	if len(raw) > 2*max { // compact a file that has grown far past max
		enc := make([]string, len(h.Lines))
		for i, l := range h.Lines {
			enc[i] = encode(l)
		}
		writeAtomic(path, []byte(strings.Join(enc, "\n")+"\n"))
	}
	return h
}

// writeAtomic replaces path via a temporary file and rename, so a crash or
// a second shell starting at the same moment never sees a half-written
// history.
func writeAtomic(path string, data []byte) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".history-*")
	if err != nil {
		return
	}
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil || os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
	}
}

// Add records a line, moving an earlier duplicate to the end.
func (h *History) Add(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	for i := len(h.Lines) - 1; i >= 0; i-- {
		if h.Lines[i] == line {
			h.Lines = append(h.Lines[:i], h.Lines[i+1:]...)
			break
		}
	}
	h.Lines = append(h.Lines, line)
	if len(h.Lines) > h.Max {
		h.Lines = h.Lines[len(h.Lines)-h.Max:]
	}
	if h.path == "" {
		return
	}
	os.MkdirAll(filepath.Dir(h.path), 0o700)
	if f, err := os.OpenFile(h.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		f.WriteString(encode(line) + "\n")
		f.Close()
	}
}

// Multi-line entries (if ... fi typed over several lines, pastes) are
// stored on one line as multiPrefix + a Go-quoted string. A plain command
// can't start with this (it would be a comment), so old files still load.
const multiPrefix = "#sara-ml:"

func encode(line string) string {
	if !strings.ContainsAny(line, "\n\r") && !strings.HasPrefix(line, multiPrefix) {
		return line
	}
	return multiPrefix + strconv.Quote(line)
}

func decode(l string) string {
	if q, ok := strings.CutPrefix(l, multiPrefix); ok {
		if s, err := strconv.Unquote(q); err == nil {
			return s
		}
	}
	return l
}

// Suggest returns the newest entry that starts with prefix and is longer
// than it, or "".
func (h *History) Suggest(prefix string) string {
	if prefix == "" {
		return ""
	}
	for i := len(h.Lines) - 1; i >= 0; i-- {
		if l := h.Lines[i]; len(l) > len(prefix) && strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

// Clear empties the history and its file.
func (h *History) Clear() {
	h.Lines = nil
	if h.path != "" {
		os.WriteFile(h.path, nil, 0o600)
	}
}
