package shell

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// z jumps to frequently and recently used directories ("frecency").
// Every directory sara cd's into interactively is recorded in
// ~/.local/share/sara/z, in the path|rank|time format of rupa/z.
//
//	z foo bar   cd to the best directory matching foo, then bar
//	z           list the top directories
//	z -l foo    list matches with scores
//	z -x [dir]  forget a directory (default: the current one)
//	z dir       a real path (z .., z /tmp) just cd's there
//
// Matching follows zoxide: terms must appear in order, the last one in
// the final path component; lowercase terms match case-insensitively.

type zEntry struct {
	path string
	rank float64
	time int64
}

const zMaxTotal = 9000 // when ranks add up to this, everything ages

func (s *Shell) zFile() string {
	if s.zPath != "" {
		return s.zPath
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		base = filepath.Join(s.home, ".local", "share")
	}
	return filepath.Join(base, "sara", "z")
}

func zLoad(path string) []zEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []zEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20) // a bad line must not hide the rest (they'd be lost on save)
	for sc.Scan() {
		line := sc.Text()
		// Split from the right: directory names may contain '|'.
		j := strings.LastIndexByte(line, '|')
		if j < 0 {
			continue
		}
		i := strings.LastIndexByte(line[:j], '|')
		if i <= 0 {
			continue
		}
		rank, err1 := strconv.ParseFloat(line[i+1:j], 64)
		t, err2 := strconv.ParseInt(line[j+1:], 10, 64)
		if err1 != nil || err2 != nil || !(rank > 0) || math.IsInf(rank, 1) { // also NaN

			continue
		}
		out = append(out, zEntry{line[:i], rank, t})
	}
	return out
}

// zSave writes atomically (temp file + rename) so a crash or a second
// session can't leave a truncated file.
func zSave(path string, entries []zEntry) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".z-*")
	if err != nil {
		return
	}
	w := bufio.NewWriter(tmp)
	for _, e := range entries {
		fmt.Fprintf(w, "%s|%s|%d\n", e.path, strconv.FormatFloat(e.rank, 'f', -1, 64), e.time)
	}
	if w.Flush() != nil || tmp.Chmod(0o600) != nil || tmp.Close() != nil {
		os.Remove(tmp.Name())
		return
	}
	if os.Rename(tmp.Name(), path) != nil {
		os.Remove(tmp.Name())
	}
}

// zAdd records a visit to dir.
func (s *Shell) zAdd(dir string) {
	if dir == s.home || dir == "/" || strings.ContainsAny(dir, "\n\r") {
		return
	}
	path := s.zFile()
	entries := zLoad(path)
	now := time.Now().Unix()
	found, total := false, 0.0
	for i := range entries {
		if entries[i].path == dir {
			entries[i].rank++
			entries[i].time = now
			found = true
		}
		total += entries[i].rank
	}
	if !found {
		entries = append(entries, zEntry{dir, 1, now})
		total++
	}
	if total > zMaxTotal { // age: scale down to 90% of the cap; rarely used entries fall off
		factor := 0.9 * zMaxTotal / total
		kept := entries[:0]
		for _, e := range entries {
			if e.rank *= factor; e.rank >= 1 {
				kept = append(kept, e)
			}
		}
		entries = kept
	}
	zSave(path, entries)
}

func frecency(e zEntry, now int64) float64 {
	switch dt := now - e.time; {
	case dt < 3600:
		return e.rank * 4
	case dt < 86400:
		return e.rank * 2
	case dt < 604800:
		return e.rank / 2
	}
	return e.rank / 4
}

// zMatches reports whether path matches the terms in order, the last
// term within the final component.
func zMatches(path string, terms []string) bool {
	if len(terms) == 0 {
		return true
	}
	smart := true
	for _, t := range terms {
		if strings.ToLower(t) != t {
			smart = false
		}
	}
	p := path
	if smart {
		p = strings.ToLower(p)
	}
	pos := 0
	for i, t := range terms {
		j := strings.Index(p[pos:], t)
		if j < 0 {
			return false
		}
		pos += j + len(t)
		if i == len(terms)-1 {
			base := strings.LastIndexByte(strings.TrimSuffix(p, "/"), '/')
			return pos-len(t) > base
		}
	}
	return true
}

type zScored struct {
	zEntry
	score float64
}

// zQuery returns existing directories matching terms, best first.
// Directories that no longer exist are dropped from the database.
func (s *Shell) zQuery(terms []string) []zScored {
	path := s.zFile()
	entries := zLoad(path)
	now := time.Now().Unix()
	cwd, _ := os.Getwd()
	var out []zScored
	kept, gone := entries[:0:0], false
	for _, e := range entries {
		if fi, err := os.Stat(e.path); err != nil || !fi.IsDir() {
			gone = true
			continue
		}
		kept = append(kept, e)
		if e.path != cwd && zMatches(e.path, terms) {
			out = append(out, zScored{e, frecency(e, now)})
		}
	}
	if gone {
		zSave(path, kept)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out
}

func builtinZ(s *Shell, args []string, std stdio) int {
	args = args[1:]
	list := func(terms []string, max int) int {
		m := s.zQuery(terms)
		if len(m) == 0 {
			if len(terms) > 0 {
				fmt.Fprintln(std.err, "sara: z: no match")
				return 1
			}
			return 0
		}
		if max > 0 && len(m) > max {
			m = m[:max]
		}
		for i := len(m) - 1; i >= 0; i-- { // best last, nearest the prompt
			fmt.Fprintf(std.out, "%8.1f  %s\n", m[i].score, m[i].path)
		}
		return 0
	}
	switch {
	case len(args) == 0:
		return list(nil, 10)
	case args[0] == "-l":
		return list(args[1:], 0)
	case args[0] == "-":
		return builtinCd(s, []string{"cd", "-"}, std)
	case args[0] == "-x":
		dir, _ := os.Getwd()
		if len(args) > 1 {
			dir, _ = filepath.Abs(args[1])
		}
		path := s.zFile()
		entries := zLoad(path)
		kept := entries[:0]
		for _, e := range entries {
			if e.path != dir {
				kept = append(kept, e)
			}
		}
		zSave(path, kept)
		return 0
	case args[0] == "-h" || args[0] == "--help":
		fmt.Fprintln(std.out, "usage: z [-l] [terms...] | z - | z -x [dir]")
		return 0
	}
	// A real directory (z .., z ~/src) is a plain cd.
	if len(args) == 1 {
		if fi, err := os.Stat(args[0]); err == nil && fi.IsDir() {
			return builtinCd(s, []string{"cd", args[0]}, std)
		}
	}
	m := s.zQuery(args)
	if len(m) == 0 {
		fmt.Fprintf(std.err, "%ssara: z: no match for %s%s\n", red, strings.Join(args, " "), reset)
		return 1
	}
	return builtinCd(s, []string{"cd", m[0].path}, std)
}

// zCandidates completes z's argument with matching directories.
func (s *Shell) zCandidates(words []string, partial string) []Completion {
	terms := append(append([]string(nil), words[1:]...), partial)
	var out []Completion
	for _, m := range s.zQuery(terms) {
		out = append(out, Completion{Text: m.path, Desc: strconv.FormatFloat(m.score, 'f', 1, 64)})
		if len(out) == 20 {
			break
		}
	}
	return out
}
