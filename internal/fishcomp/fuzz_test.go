package fishcomp

import (
	"strings"
	"testing"
)

// Completion files are parsed on Tab: no input may panic.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"complete -c git -n '__fish_use_subcommand' -xa 'add\\tAdd commit\\tRecord'",
		"set -l cmds a b c\ncomplete -c x -n \"__fish_seen_subcommand_from $cmds\" -s v -l verbose -d Verbose",
		"complete -c x -w y\ncomplete x -l help \\\n -d 'Show help'", "complete -c x -fs h", "complete --command=x --long-option",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		Parse("x", strings.NewReader(src))
	})
}
