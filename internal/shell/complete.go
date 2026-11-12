package shell

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

var subcommands = map[string][]string{
	"git":    {"add", "branch", "checkout", "clone", "commit", "diff", "fetch", "log", "merge", "pull", "push", "rebase", "reset", "restore", "stash", "status", "switch"},
	"docker": {"build", "compose", "exec", "images", "logs", "ps", "pull", "push", "rm", "rmi", "run", "start", "stop"},
	"go":     {"build", "doc", "env", "fmt", "get", "install", "mod", "run", "test", "vet"},
}

// pathCache holds directory listings for $PATH. Listings are read lazily on
// the first completion, never at startup: under WSL $PATH includes /mnt/c
// directories that are slow to scan.
type pathCache struct {
	path string
	dirs map[string][]string
}

// Complete implements line.Completer.
func (s *Shell) Complete(before string) (int, []string) {
	start := wordStart(before)
	partial := unescape(before[start:])

	// Only look at the command after the last | ; or &.
	head := before[:start]
	if i := strings.LastIndexAny(head, "|;&"); i >= 0 {
		head = head[i+1:]
	}
	words := strings.Fields(head)

	var cands []string
	switch {
	case len(words) == 0 && !strings.Contains(partial, "/"):
		cands = s.commandCandidates(partial)
	case len(words) > 0 && words[0] == "cd":
		cands = s.fileCandidates(partial, true)
	case len(words) == 1 && subcommands[words[0]] != nil:
		cands = prefixed(subcommands[words[0]], partial)
		if len(cands) == 0 {
			cands = s.fileCandidates(partial, false)
		}
	default:
		cands = s.fileCandidates(partial, false)
	}
	for i, c := range cands {
		cands[i] = escape(c)
	}
	return utf8.RuneCountInString(before[:start]), cands
}

func (s *Shell) commandCandidates(prefix string) []string {
	seen := map[string]bool{}
	for _, b := range BuiltinNames() {
		if strings.HasPrefix(b, prefix) {
			seen[b] = true
		}
	}
	for a := range s.aliases {
		if strings.HasPrefix(a, prefix) {
			seen[a] = true
		}
	}
	path := os.Getenv("PATH")
	if s.pathCache.path != path || s.pathCache.dirs == nil {
		s.pathCache = pathCache{path: path, dirs: map[string][]string{}}
	}
	for _, dir := range filepath.SplitList(path) {
		names, ok := s.pathCache.dirs[dir]
		if !ok {
			entries, _ := os.ReadDir(dir)
			names = make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			s.pathCache.dirs[dir] = names
		}
		for _, n := range names {
			if seen[n] || !strings.HasPrefix(n, prefix) {
				continue
			}
			// Only stat names that matched, keeping completion fast.
			if fi, err := os.Stat(filepath.Join(dir, n)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
				seen[n] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (s *Shell) fileCandidates(partial string, dirsOnly bool) []string {
	dirPart, base := "", partial
	if i := strings.LastIndexByte(partial, '/'); i >= 0 {
		dirPart, base = partial[:i+1], partial[i+1:]
	}
	listDir := dirPart
	if strings.HasPrefix(listDir, "~/") || listDir == "~" {
		listDir = s.home + listDir[1:]
	}
	if listDir == "" {
		listDir = "."
	}
	entries, err := os.ReadDir(listDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		isDir := e.IsDir()
		if e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(listDir, name)); err == nil {
				isDir = fi.IsDir()
			}
		}
		if dirsOnly && !isDir {
			continue
		}
		c := dirPart + name
		if isDir {
			c += "/"
		}
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func prefixed(list []string, p string) []string {
	var out []string
	for _, x := range list {
		if strings.HasPrefix(x, p) {
			out = append(out, x)
		}
	}
	return out
}

// wordStart returns the byte offset where the last word begins, treating
// backslash-escaped spaces as part of the word.
func wordStart(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if strings.IndexByte(" |;&<>", s[i]) >= 0 && (i == 0 || s[i-1] != '\\') {
			return i + 1
		}
	}
	return 0
}

func escape(s string) string   { return strings.ReplaceAll(s, " ", `\ `) }
func unescape(s string) string { return strings.ReplaceAll(s, `\ `, " ") }
