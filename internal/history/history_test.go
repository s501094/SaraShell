package history

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "history")
	h := Load(path, 3)
	for _, l := range []string{"a", "b", "a", "  ", "c", "d"} {
		h.Add(l)
	}
	if want := []string{"a", "c", "d"}; !reflect.DeepEqual(h.Lines, want) {
		t.Fatalf("in memory %q, want %q", h.Lines, want)
	}
	// A second session sees the same history, deduped, capped at max.
	h2 := Load(path, 3)
	if want := []string{"a", "c", "d"}; !reflect.DeepEqual(h2.Lines, want) {
		t.Fatalf("reloaded %q, want %q", h2.Lines, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("history file mode %v, want 0600", fi.Mode().Perm())
	}
	h2.Clear()
	if h3 := Load(path, 3); len(h3.Lines) != 0 {
		t.Fatalf("after clear: %q", h3.Lines)
	}
}

func TestSuggest(t *testing.T) {
	h := &History{Max: 10}
	for _, l := range []string{"git status", "git commit", "ls"} {
		h.Add(l)
	}
	if got := h.Suggest("git"); got != "git commit" {
		t.Fatalf("newest match: %q", got)
	}
	if got := h.Suggest("ls"); got != "" {
		t.Fatalf("exact match should not suggest: %q", got)
	}
	if got := h.Suggest(""); got != "" {
		t.Fatalf("empty prefix: %q", got)
	}
}

func TestMultiLineEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h")
	h := Load(path, 100)
	h.Add("if true\nthen echo hi\nfi")
	h.Add(`printf 'a\nb'`) // a literal backslash-n stays as typed
	again := Load(path, 100)
	if len(again.Lines) != 2 || again.Lines[0] != "if true\nthen echo hi\nfi" || again.Lines[1] != `printf 'a\nb'` {
		t.Fatalf("got %q", again.Lines)
	}
	data, _ := os.ReadFile(path)
	if strings.Count(string(data), "\n") != 2 {
		t.Fatalf("each entry should be one line in the file: %q", data)
	}
}
