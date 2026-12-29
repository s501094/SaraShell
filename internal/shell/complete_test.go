package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/s501094/SaraShell/internal/fishcomp"
)

const fakeTool = `
set -l commands start stop status
complete -c tool -f
complete -c tool -n "not __fish_seen_subcommand_from $commands" -a "$commands"
complete -c tool -n "not __fish_seen_subcommand_from $commands" -a status -d 'Show status'
complete -c tool -s v -l verbose -d 'Talk more'
complete -c tool -n '__fish_seen_subcommand_from start' -l now -d 'Start immediately'
complete -c tool -n '__fish_seen_subcommand_from stop' -l force -d 'Kill it'
complete -c tool -x -l level -a 'low\tquiet high\tloud' -d 'Log level'
complete -c tool -l output -r -d 'Write to file'
complete -c tool -n '__fish_tool_mystery' -a '(dynamic stuff)'
complete tool -o old -d 'Old style'
`

func fishShell(t *testing.T) *Shell {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tool.fish"), []byte(fakeTool), 0o644)
	os.WriteFile(filepath.Join(dir, "tl.fish"), []byte("complete -c tl -w tool\n"), 0o644)
	s := New()
	s.fish = &fishcomp.Loader{Dirs: []string{dir}}
	return s
}

func TestFishCompletion(t *testing.T) {
	inTempDir(t)
	os.WriteFile("notes.txt", nil, 0o644)
	s := fishShell(t)
	check := func(before string, want ...string) {
		t.Helper()
		_, got := s.Complete(before)
		if strings.Join(texts(got), " ") != strings.Join(want, " ") {
			t.Errorf("Complete(%q) = %v, want %v", before, texts(got), want)
		}
	}
	check("tool ", "start", "status", "stop")            // subcommands; -f: no files
	check("tool st", "start", "status", "stop")          //
	check("tool --", "--level", "--output", "--verbose") // top level: no --now/--force
	check("tool -", "--level", "--output", "--verbose", "-old", "-v")
	check("tool start --", "--level", "--now", "--output", "--verbose")
	check("tool stop --f", "--force")
	check("tool --level ", "high", "low")     // option argument, -x: no files
	check("tool --output no", "notes.txt")    // -r without args: files
	check("tl st", "start", "status", "stop") // wraps tool
	s.aliases["t"] = "tool -v"
	check("t sto", "stop") // alias completes like its command

	_, got := s.Complete("tool --lev")
	if len(got) != 1 || got[0].Desc != "Log level" {
		t.Errorf("description: %+v", got)
	}
	_, got = s.Complete("tool --level l")
	if len(got) != 1 || got[0].Desc != "quiet" {
		t.Errorf("argument description: %+v", got)
	}
	_, got = s.Complete("tool stat")
	if len(got) != 1 || got[0].Desc != "Show status" {
		t.Errorf("subcommand description: %+v", got)
	}
	// Commands without fish completions still complete files.
	check("cat no", "notes.txt")
}

func TestFishRealFilesParse(t *testing.T) {
	// Every installed completion file should parse without panicking.
	l := fishcomp.NewLoader()
	n := 0
	for _, d := range l.Dirs {
		files, _ := filepath.Glob(filepath.Join(d, "*.fish"))
		for _, f := range files {
			l.Get(strings.TrimSuffix(filepath.Base(f), ".fish"))
			n++
		}
	}
	t.Logf("parsed %d fish completion files", n)
}

// A path typed as the command used to index an empty word list and panic.
func TestCompletePathAsCommand(t *testing.T) {
	inTempDir(t)
	os.WriteFile(".env.sh", nil, 0o755)
	s := New()
	for _, before := range []string{"./.en", "echo hi; ./.en", "if ./.en"} {
		_, got := s.Complete(before)
		if strings.Join(texts(got), " ") != "./.env.sh" {
			t.Errorf("Complete(%q) = %v, want [./.env.sh]", before, texts(got))
		}
	}
}
