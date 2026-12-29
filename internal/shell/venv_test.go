package shell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Files without #! that exec refuses (ENOEXEC).
func TestNoShebang(t *testing.T) {
	dir := inTempDir(t)
	write := func(name, body string, mode os.FileMode) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("plain", "echo \"ran $0 [$1]\"\n", 0o755)
	write("x.fish", "echo hi\n", 0o755)
	write("bin/activate.fish", "set -gx VIRTUAL_ENV x\n", 0o755)
	write("blob", "\x00\x01\x02junk", 0o755)

	s := New()
	// Text files run as sara scripts, like bash runs them as bash scripts.
	if out, errOut, st := run(t, s, "./plain arg"); out != "ran ./plain [arg]\n" || st != 0 {
		t.Errorf("plain: out %q err %q status %d", out, errOut, st)
	}
	for cmd, want := range map[string]string{
		"./x.fish":            "fish './x.fish'",
		"./bin/activate.fish": "must be sourced",
		"./blob":              "cannot execute binary file",
	} {
		out, errOut, st := run(t, s, cmd)
		if out != "" || st != 126 || !strings.Contains(errOut, want) {
			t.Errorf("%s: out %q err %q status %d, want 126 and %q", cmd, out, errOut, st, want)
		}
	}
}

func TestVenvActivate(t *testing.T) {
	dir := inTempDir(t)
	os.MkdirAll(filepath.Join(dir, ".venv/bin"), 0o755)
	os.WriteFile(filepath.Join(dir, ".venv/bin/activate.fish"), []byte("set -gx X 1\n"), 0o644)
	t.Setenv("VIRTUAL_ENV", "")
	t.Setenv("VIRTUAL_ENV_PROMPT", "")

	s := New()
	// No activate.sara: a clear error, and the fish file is not run.
	if _, errOut, st := run(t, s, "source .venv/bin/activate.fish"); st == 0 || !strings.Contains(errOut, "activate.sara") {
		t.Errorf("missing activate.sara: err %q status %d", errOut, st)
	}
	os.WriteFile(filepath.Join(dir, ".venv/bin/activate.sara"), []byte(
		"deactivate() { unset VIRTUAL_ENV VIRTUAL_ENV_PROMPT; unset -f deactivate; }\n"+
			"export VIRTUAL_ENV="+dir+"/.venv VIRTUAL_ENV_PROMPT=.venv\n"), 0o644)
	for _, name := range []string{"activate", "activate.fish", "activate.sara"} {
		out, errOut, _ := run(t, s, "source .venv/bin/"+name+"; echo $VIRTUAL_ENV_PROMPT; deactivate; echo [$VIRTUAL_ENV]; type deactivate")
		if out != ".venv\n[]\n" || !strings.Contains(errOut, "deactivate: not found") {
			t.Errorf("source %s: out %q err %q", name, out, errOut)
		}
	}
}

func TestVenvName(t *testing.T) {
	for _, tt := range []struct{ env, prompt, disable, want string }{
		{"", "", "", ""},
		{"/p/proj/.venv", ".venv", "", ".venv"},
		{"/p/proj/.venv", "(proj) ", "", "proj"},
		{"/p/proj/.venv", "", "", "proj"},
		{"/p/myenv", "", "", "myenv"},
		{"/p/proj/.venv", ".venv", "1", ""},
	} {
		t.Setenv("VIRTUAL_ENV", tt.env)
		t.Setenv("VIRTUAL_ENV_PROMPT", tt.prompt)
		t.Setenv("VIRTUAL_ENV_DISABLE_PROMPT", tt.disable)
		if got := venvName(); got != tt.want {
			t.Errorf("%+v: got %q", tt, got)
		}
	}
}

func TestSaraSource(t *testing.T) {
	dir := inTempDir(t)
	os.WriteFile(filepath.Join(dir, "inner.sh"), []byte("echo in=$SARA_SOURCE\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "outer.sh"), []byte("echo out=$SARA_SOURCE; . ./inner.sh; echo back=$SARA_SOURCE\n"), 0o644)
	out, _, _ := run(t, New(), "source outer.sh; echo after=[$SARA_SOURCE]")
	want := "out=" + dir + "/outer.sh\nin=" + dir + "/inner.sh\nback=" + dir + "/outer.sh\nafter=[]\n"
	if out != want {
		t.Errorf("got %q\nwant %q", out, want)
	}
}

// A venv without activate.sara is activated by sara's built-in copy.
func TestBuiltinActivate(t *testing.T) {
	dir := inTempDir(t)
	for _, name := range []string{"plain", "named"} {
		os.MkdirAll(filepath.Join(dir, name, "bin"), 0o755)
		os.WriteFile(filepath.Join(dir, name, "bin", "activate"), []byte("deactivate () { :; }\n"), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "plain/pyvenv.cfg"), []byte("home = /usr/bin\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "named/pyvenv.cfg"), []byte("home = /usr/bin\nprompt = 'proj'\n"), 0o644)
	t.Setenv("VIRTUAL_ENV", "")
	t.Setenv("PYTHONHOME", "/ph")
	path := os.Getenv("PATH")

	s := New()
	for _, tt := range []struct{ src, venv, prompt string }{
		{"plain/bin/activate", dir + "/plain", "plain"},
		{"named/bin/activate.fish", dir + "/named", "proj"},
		{"plain/bin/activate.sara", dir + "/plain", "plain"},
	} {
		out, errOut, _ := run(t, s, `source `+tt.src+`; echo "$VIRTUAL_ENV|$VIRTUAL_ENV_PROMPT|$PATH|$PYTHONHOME"; deactivate; echo "$VIRTUAL_ENV|$PATH|$PYTHONHOME"`)
		want := tt.venv + "|" + tt.prompt + "|" + tt.venv + "/bin:" + path + "|\n|" + path + "|/ph\n"
		if out != want {
			t.Errorf("%s:\n got  %q (err %q)\n want %q", tt.src, out, errOut, want)
		}
	}
}
