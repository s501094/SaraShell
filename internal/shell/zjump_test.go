package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func zShell(t *testing.T) (*Shell, string) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"work/sara", "work/sara/internal", "play/Sara-old", "work/notes"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	old, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(old) })
	s := New()
	s.Interactive = true
	s.zPath = filepath.Join(t.TempDir(), "z")
	return s, root
}

func TestZRecordsAndJumps(t *testing.T) {
	s, root := zShell(t)
	for i := 0; i < 3; i++ {
		run(t, s, "cd "+filepath.Join(root, "work/sara"))
		run(t, s, "cd "+root)
	}
	run(t, s, "cd "+filepath.Join(root, "play/Sara-old"))
	run(t, s, "cd "+root)

	if _, e, st := run(t, s, "z sara"); st != 0 {
		t.Fatalf("z sara failed: %q", e)
	}
	if wd, _ := os.Getwd(); wd != filepath.Join(root, "work/sara") {
		t.Fatalf("z sara went to %s (frecency should prefer work/sara)", wd)
	}
	run(t, s, "cd "+root)
	run(t, s, "z Sara") // uppercase: case-sensitive, only Sara-old matches
	if wd, _ := os.Getwd(); wd != filepath.Join(root, "play/Sara-old") {
		t.Fatalf("z Sara went to %s", wd)
	}
	run(t, s, "cd "+root)
	// Last term must match the final component: "wor" alone doesn't
	// match work/sara. (Not "work": that's a real directory here.)
	if _, _, st := run(t, s, "z wor"); st != 1 {
		t.Fatalf("z wor should not match work/sara, status %d", st)
	}
	run(t, s, "z work sa") // terms in order
	if wd, _ := os.Getwd(); wd != filepath.Join(root, "work/sara") {
		t.Fatalf("z work sa went to %s", wd)
	}
	// A real path is a plain cd.
	run(t, s, "z ..")
	if wd, _ := os.Getwd(); wd != filepath.Join(root, "work") {
		t.Fatalf("z .. went to %s", wd)
	}
	out, _, _ := run(t, s, "z -l sara")
	if !strings.Contains(out, "work/sara") || !strings.Contains(out, "Sara-old") {
		t.Fatalf("z -l: %q", out)
	}
}

func TestZForgetsMissingAndRemoved(t *testing.T) {
	s, root := zShell(t)
	gone := filepath.Join(root, "work/notes")
	run(t, s, "cd "+gone)
	run(t, s, "cd "+root)
	os.Remove(gone)
	if _, _, st := run(t, s, "z notes"); st != 1 {
		t.Fatal("matched a directory that no longer exists")
	}
	if data, _ := os.ReadFile(s.zPath); strings.Contains(string(data), "notes") {
		t.Fatal("missing directory not pruned from the database")
	}
	run(t, s, "cd "+filepath.Join(root, "work/sara"))
	run(t, s, "z -x")
	if data, _ := os.ReadFile(s.zPath); strings.Contains(string(data), "work/sara") {
		t.Fatal("z -x did not forget the current directory")
	}
}

func TestZFileFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "z")
	weird := filepath.Join(dir, "a|b")
	os.Mkdir(weird, 0o755)
	zSave(path, []zEntry{{weird, 2.5, 100}})
	got := zLoad(path)
	if len(got) != 1 || got[0].path != weird || got[0].rank != 2.5 || got[0].time != 100 {
		t.Fatalf("round trip: %+v", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %v", fi.Mode().Perm())
	}
	os.WriteFile(path, []byte("garbage\n|1|2\n/x|nan-ish|3\n/ok|1|5\n"), 0o600)
	if got := zLoad(path); len(got) != 1 || got[0].path != "/ok" {
		t.Fatalf("bad lines not skipped: %+v", got)
	}
}

func TestZAging(t *testing.T) {
	s, root := zShell(t)
	var entries []zEntry
	now := time.Now().Unix()
	for i := 0; i < 100; i++ {
		entries = append(entries, zEntry{filepath.Join(root, "d", strings.Repeat("x", i+1)), 95, now})
	}
	entries = append(entries, zEntry{filepath.Join(root, "rare"), 1, now})
	zSave(s.zPath, entries)
	s.zAdd(filepath.Join(root, "work/sara"))
	total := 0.0
	for _, e := range zLoad(s.zPath) {
		total += e.rank
		if strings.HasSuffix(e.path, "/rare") {
			t.Fatal("rank-1 entry should age out")
		}
	}
	if total > zMaxTotal {
		t.Fatalf("total rank %v not aged", total)
	}
}

func TestZCompletion(t *testing.T) {
	s, root := zShell(t)
	run(t, s, "cd "+filepath.Join(root, "work/sara/internal"))
	run(t, s, "cd "+root)
	_, got := s.Complete("z inte")
	if len(got) != 1 || got[0].Text != filepath.Join(root, "work/sara/internal") {
		t.Fatalf("got %+v", got)
	}
}
