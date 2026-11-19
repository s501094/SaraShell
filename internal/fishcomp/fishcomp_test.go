package fishcomp

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	sp := Parse("git", strings.NewReader(`
set -l subs add commit
complete git -f -n __fish_git_needs_command -a "$subs"
complete -c git -n '__fish_git_using_command rebase' -n __fish_git_is_rebasing -l edit-todo -d 'Edit'
complete -c git -n '__fish_git_using_command diff show; and true' -l check
complete -c git -xs C -a '(__fish_complete_directories)' -d 'dir'
complete -c git -l "$unknown_var" -l real
complete -c git -e -l erased
complete -c other -l nope
complete -c git -l multi \
    -d 'continued line'
`))
	byLong := map[string]Entry{}
	for _, e := range sp.Entries {
		for _, l := range e.Long {
			byLong[l] = e
		}
	}
	if e := sp.Entries[0]; e.Cond != TopLevel || len(e.Args) != 2 || e.Args[1].Text != "commit" || !e.NoFiles {
		t.Errorf("subcommands: %+v", e)
	}
	if e := byLong["edit-todo"]; e.Cond != Seen || !reflect.DeepEqual(e.Subs, []string{"rebase"}) {
		t.Errorf("multiple -n: %+v", e)
	}
	if e := byLong["check"]; !reflect.DeepEqual(e.Subs, []string{"diff", "show"}) {
		t.Errorf("'; and' separator: %+v", e.Subs)
	}
	if _, ok := byLong["$unknown_var"]; ok {
		t.Error("unexpanded variable kept as an option name")
	}
	if _, ok := byLong["real"]; !ok {
		t.Error("static name next to a dynamic one was dropped")
	}
	if _, ok := byLong["erased"]; ok {
		t.Error("complete -e should not add an entry")
	}
	if _, ok := byLong["nope"]; ok {
		t.Error("entry for another command was kept")
	}
	if e := byLong["multi"]; e.Desc != "continued line" {
		t.Errorf("backslash continuation: %+v", e)
	}
	for _, e := range sp.Entries {
		if len(e.Short) == 1 && e.Short[0] == "C" && (!e.NeedsArg || !e.NoFiles || len(e.Args) != 0) {
			t.Errorf("-xs C with dynamic args: %+v", e)
		}
	}
}
