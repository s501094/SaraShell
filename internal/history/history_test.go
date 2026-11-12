package history

import (
	"os"
	"path/filepath"
	"reflect"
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
