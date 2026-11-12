package theme

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Lines copied from a real fish_variables file.
const sample = `# This file contains fish universal variable definitions.
# VERSION: 3.0
SETUVAR __fish_initialized:3400
SETUVAR fish_color_command:blue
SETUVAR fish_color_error:brred
SETUVAR fish_color_redirection:cyan\x1e\x2d\x2dbold
SETUVAR fish_color_valid_path:\x2d\x2dunderline
SETUVAR fish_color_search_match:bryellow\x1e\x2d\x2dbackground\x3dbrblack
SETUVAR --export fish_color_quote:5f87af
SETUVAR fish_key_bindings:fish_default_key_bindings
`

func TestReadFishVariables(t *testing.T) {
	p := filepath.Join(t.TempDir(), "fish_variables")
	os.WriteFile(p, []byte(sample), 0o644)
	vars, err := ReadFishVariables(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"fish_color_command":      {"blue"},
		"fish_color_error":        {"brred"},
		"fish_color_redirection":  {"cyan", "--bold"},
		"fish_color_valid_path":   {"--underline"},
		"fish_color_search_match": {"bryellow", "--background=brblack"},
		"fish_color_quote":        {"5f87af"},
	}
	if !reflect.DeepEqual(vars, want) {
		t.Fatalf("got  %q\nwant %q", vars, want)
	}
}

func TestSpec(t *testing.T) {
	tests := []struct {
		spec      []string
		truecolor bool
		want      string
	}{
		{[]string{"blue"}, false, "\x1b[34m"},
		{[]string{"brred"}, false, "\x1b[91m"},
		{[]string{"cyan", "--bold"}, false, "\x1b[1;36m"},
		{[]string{"--underline"}, false, "\x1b[4m"},
		{[]string{"normal"}, false, ""},
		{[]string{"yellow", "-i"}, false, "\x1b[3;33m"},
		{[]string{"bryellow", "--background=brblack"}, false, "\x1b[93;100m"},
		{[]string{"white", "-b", "blue"}, false, "\x1b[37;44m"},
		{[]string{"5f87af"}, true, "\x1b[38;2;95;135;175m"},
		{[]string{"5f87af"}, false, "\x1b[38;5;67m"},
		{[]string{"#fff"}, true, "\x1b[38;2;255;255;255m"},
		// several colors: RGB on truecolor terminals, else the named one
		{[]string{"5f87af", "blue"}, true, "\x1b[38;2;95;135;175m"},
		{[]string{"5f87af", "blue"}, false, "\x1b[34m"},
		{[]string{"cyan --bold"}, false, "\x1b[1;36m"}, // one element with spaces
	}
	for _, tt := range tests {
		if got := Spec(tt.spec, tt.truecolor); got != tt.want {
			t.Errorf("Spec(%q, %v) = %q, want %q", tt.spec, tt.truecolor, got, tt.want)
		}
	}
}

func TestFromVarsDefaultsAndFallbacks(t *testing.T) {
	th := FromVars(map[string][]string{"fish_color_param": {"green"}}, false)
	if th.Command != "\x1b[34m" { // fish default: blue
		t.Errorf("default command = %q", th.Command)
	}
	if th.Option != "\x1b[32m" { // unset option falls back to param
		t.Errorf("option fallback = %q", th.Option)
	}
	if th.Redirection != "\x1b[1;36m" {
		t.Errorf("default redirection = %q", th.Redirection)
	}
}
