package shell

import (
	"os"
	"testing"
)

// Subshells re-execute os.Executable(), which under `go test` is the test
// binary. When re-executed with SARA_TEST_AS_SHELL=1 it behaves like
// `sara -c [--] script [$0 args...]` instead of running the tests.
func TestMain(m *testing.M) {
	// (Fuzzing workers are re-executed too, with -test.* flags: they must
	// still run tests.)
	if os.Getenv("SARA_TEST_AS_SHELL") == "1" && len(os.Args) > 2 && os.Args[1] == "-c" {
		args := os.Args[2:]
		if args[0] == "--" {
			args = args[1:]
		}
		s := New()
		s.SetArgs(args[1:])
		s.RunLine(args[0])
		os.Exit(s.Status())
	}
	os.Setenv("SARA_TEST_AS_SHELL", "1")
	os.Exit(m.Run())
}
