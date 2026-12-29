package shell

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/s501094/SaraShell/internal/fishcomp"
	"github.com/s501094/SaraShell/internal/parser"
)

var subcommands = map[string][]string{
	"git":    {"add", "branch", "checkout", "clone", "commit", "diff", "fetch", "log", "merge", "pull", "push", "rebase", "reset", "restore", "stash", "status", "switch"},
	"docker": {"build", "compose", "exec", "images", "logs", "ps", "pull", "push", "rm", "rmi", "run", "start", "stop"},
	"go":     {"build", "doc", "env", "fmt", "get", "install", "mod", "run", "test", "vet"},
}

// Completion is one Tab candidate; Desc is shown beside it in the menu.
type Completion struct{ Text, Desc string }

// Complete returns the rune index where the word before the cursor starts
// and the candidates for it.
func (s *Shell) Complete(before string) (int, []Completion) {
	start := wordStart(before)
	partial := unescape(before[start:])

	// Only look at the command after the last | ; or &.
	head := before[:start]
	if i := strings.LastIndexAny(head, "|;&"); i >= 0 {
		head = head[i+1:]
	}
	words := strings.Fields(head)
	// Skip keywords, so "if git che<Tab>" completes git.
	for len(words) > 0 && parser.IsReserved(words[0]) {
		words = words[1:]
	}

	var cands []Completion
	switch {
	case len(words) == 0 && !strings.Contains(partial, "/"):
		cands = s.commandCandidates(partial)
	case len(words) == 0:
		// A path typed as the command, like ./script or /usr/bin/x.
		cands = plain(s.fileCandidates(partial, false))
	case words[0] == "cd":
		cands = plain(s.fileCandidates(partial, true))
	case words[0] == "z" && !strings.HasPrefix(partial, "-"):
		cands = s.zCandidates(words, partial)
		if len(cands) == 0 {
			cands = plain(s.fileCandidates(partial, true))
		}
	default:
		fish, filesOK, found := s.fishCandidates(words, partial)
		cands = fish
		if !found && len(words) == 1 && subcommands[words[0]] != nil {
			cands = plain(prefixed(subcommands[words[0]], partial))
			filesOK = len(cands) == 0
		}
		if filesOK {
			cands = append(cands, plain(s.fileCandidates(partial, false))...)
		}
	}
	for i := range cands {
		cands[i].Text = escape(cands[i].Text)
	}
	return utf8.RuneCountInString(before[:start]), cands
}

func plain(texts []string) []Completion {
	out := make([]Completion, len(texts))
	for i, t := range texts {
		out[i] = Completion{Text: t}
	}
	return out
}

// fishCandidates completes options and arguments from fish's completion
// files. found is false if fish has nothing for the command; filesOK says
// whether file names should be offered too.
func (s *Shell) fishCandidates(words []string, partial string) (cands []Completion, filesOK, found bool) {
	cmd := words[0]
	if a, ok := s.aliases[cmd]; ok { // complete an alias like its command
		if f := strings.Fields(a); len(f) > 0 {
			cmd = f[0]
		}
	}
	if s.fish == nil {
		return nil, true, false
	}
	sp := s.fish.Get(filepath.Base(cmd))
	if sp == nil {
		return nil, true, false
	}

	// The subcommand typed so far: the first non-option word, if it's one
	// of the top-level arguments (or any word if the spec doesn't list them).
	top := map[string]bool{}
	for _, e := range sp.Entries {
		if e.Cond == fishcomp.TopLevel && isPositional(e) {
			for _, a := range e.Args {
				top[a.Text] = true
			}
		}
	}
	seen := ""
	for _, w := range words[1:] {
		if strings.HasPrefix(w, "-") {
			continue
		}
		if len(top) == 0 || top[w] {
			seen = w
		}
		break
	}
	applies := func(e fishcomp.Entry, option bool) bool {
		switch e.Cond {
		case fishcomp.TopLevel:
			return seen == ""
		case fishcomp.Seen:
			for _, sub := range e.Subs {
				if sub == seen {
					return true
				}
			}
			return false
		case fishcomp.Unknown:
			return option // can't tell; options are still useful
		}
		return true
	}

	have := map[string]int{} // text -> index in cands
	add := func(text, desc string) {
		if !strings.HasPrefix(text, partial) {
			return
		}
		if i, dup := have[text]; dup {
			if cands[i].Desc == "" { // a later entry may describe it
				cands[i].Desc = desc
			}
			return
		}
		have[text] = len(cands)
		cands = append(cands, Completion{text, desc})
	}
	if strings.HasPrefix(partial, "-") {
		for _, e := range sp.Entries {
			if !applies(e, true) {
				continue
			}
			for _, l := range e.Long {
				add("--"+l, e.Desc)
			}
			if !strings.HasPrefix(partial, "--") {
				for _, o := range e.Short {
					add("-"+o, e.Desc)
				}
				for _, o := range e.Old {
					add("-"+o, e.Desc)
				}
			}
		}
		sortCompletions(cands)
		return cands, false, true
	}

	// The argument of an option, e.g. "git -C <Tab>".
	if prev := words[len(words)-1]; len(words) > 1 && strings.HasPrefix(prev, "-") {
		for _, e := range sp.Entries {
			if e.NeedsArg && applies(e, true) && namesOption(e, prev) {
				for _, a := range e.Args {
					add(a.Text, a.Desc)
				}
				sortCompletions(cands)
				return cands, !e.NoFiles, true
			}
		}
	}
	noFiles := false
	for _, e := range sp.Entries {
		if !isPositional(e) || !applies(e, false) {
			continue
		}
		noFiles = noFiles || e.NoFiles
		for _, a := range e.Args {
			desc := a.Desc
			if desc == "" {
				desc = e.Desc
			}
			add(a.Text, desc)
		}
	}
	sortCompletions(cands)
	return cands, !noFiles, true
}

func isPositional(e fishcomp.Entry) bool {
	return len(e.Short)+len(e.Long)+len(e.Old) == 0
}

func namesOption(e fishcomp.Entry, opt string) bool {
	for _, l := range e.Long {
		if opt == "--"+l {
			return true
		}
	}
	for _, o := range append(append([]string(nil), e.Short...), e.Old...) {
		if opt == "-"+o {
			return true
		}
	}
	return false
}

func sortCompletions(c []Completion) {
	sort.SliceStable(c, func(i, j int) bool { return c[i].Text < c[j].Text })
}

func (s *Shell) commandCandidates(prefix string) []Completion {
	seen := map[string]string{} // name -> description
	for _, b := range BuiltinNames() {
		if strings.HasPrefix(b, prefix) {
			seen[b] = "builtin"
		}
	}
	for a, v := range s.aliases {
		if strings.HasPrefix(a, prefix) {
			seen[a] = "alias " + v
		}
	}
	for f := range s.funcs {
		if strings.HasPrefix(f, prefix) {
			seen[f] = "function"
		}
	}
	// First Tab may have to wait for the background index to finish.
	s.cmds.ensure(os.Getenv("PATH"), 0)
	s.cmds.wait()
	for n, full := range s.cmds.withPrefix(prefix) {
		if _, dup := seen[n]; !dup && s.cmds.isExec(full) {
			seen[n] = ""
		}
	}
	out := make([]Completion, 0, len(seen))
	for n, d := range seen {
		out = append(out, Completion{n, d})
	}
	sortCompletions(out)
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
