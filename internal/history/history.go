// Package history keeps command history in memory and appends every entry
// to a file, so concurrent sessions don't overwrite each other.
package history

import (
	"os"
	"path/filepath"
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
		os.WriteFile(path, []byte(strings.Join(h.Lines, "\n")+"\n"), 0o600)
	}
	return h
}

// Add records a line, moving an earlier duplicate to the end.
func (h *History) Add(line string) {
	if strings.TrimSpace(line) == "" || strings.Contains(line, "\n") {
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
		f.WriteString(line + "\n")
		f.Close()
	}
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
