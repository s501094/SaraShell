package shell

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

type builtin func(s *Shell, args []string, std stdio) int

var builtins map[string]builtin

func init() {
	builtins = map[string]builtin{
		"cd":     builtinCd,
		"echo":   builtinEcho,
		"exit":   builtinExit,
		"export": builtinExport,
		"pwd":    builtinPwd,
		"type":   builtinType,
		"unset":  builtinUnset,
	}
}

// BuiltinNames is used for completion.
func BuiltinNames() []string {
	names := make([]string, 0, len(builtins))
	for n := range builtins {
		names = append(names, n)
	}
	return names
}

func builtinEcho(_ *Shell, args []string, std stdio) int {
	args = args[1:]
	newline := true
	if len(args) > 0 && args[0] == "-n" {
		newline, args = false, args[1:]
	}
	out := strings.Join(args, " ")
	if newline {
		out += "\n"
	}
	fmt.Fprint(std.out, out)
	return 0
}

func builtinExit(s *Shell, args []string, std stdio) int {
	code := s.LastStatus
	if len(args) > 1 {
		n, err := strconv.Atoi(args[1])
		if err != nil {
			fmt.Fprintf(std.err, "sara: exit: %s: numeric argument required\n", args[1])
			n = 2
		}
		code = n
	}
	s.Exited, s.ExitCode = true, code&0xff
	return s.ExitCode
}

func builtinPwd(_ *Shell, _ []string, std stdio) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(std.err, "sara: pwd: %v\n", err)
		return 1
	}
	fmt.Fprintln(std.out, wd)
	return 0
}

func builtinCd(s *Shell, args []string, std stdio) int {
	var target string
	switch {
	case len(args) < 2:
		target = s.home
	case len(args) > 2:
		fmt.Fprintln(std.err, "sara: cd: too many arguments")
		return 1
	case args[1] == "-":
		if s.prevDir == "" {
			fmt.Fprintln(std.err, "sara: cd: OLDPWD not set")
			return 1
		}
		target = s.prevDir
		fmt.Fprintln(std.out, target)
	default:
		target = args[1]
	}
	old, _ := os.Getwd()
	if err := os.Chdir(target); err != nil {
		fmt.Fprintf(std.err, "%ssara: cd: %s: %v%s\n", red, target, unwrapPathErr(err), reset)
		return 1
	}
	s.prevDir = old
	wd, _ := os.Getwd()
	os.Setenv("OLDPWD", old)
	os.Setenv("PWD", wd)
	return 0
}

func builtinExport(_ *Shell, args []string, std stdio) int {
	if len(args) == 1 {
		env := os.Environ()
		sort.Strings(env)
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			fmt.Fprintf(std.out, "export %s=%q\n", k, v)
		}
		return 0
	}
	status := 0
	for _, a := range args[1:] {
		k, v, hasVal := strings.Cut(a, "=")
		if !validName(k) {
			fmt.Fprintf(std.err, "sara: export: `%s': not a valid identifier\n", a)
			status = 1
			continue
		}
		if hasVal {
			os.Setenv(k, v)
		} else if _, ok := os.LookupEnv(k); !ok {
			os.Setenv(k, "")
		}
	}
	return status
}

func builtinUnset(_ *Shell, args []string, _ stdio) int {
	for _, k := range args[1:] {
		os.Unsetenv(k)
	}
	return 0
}

func builtinType(_ *Shell, args []string, std stdio) int {
	if len(args) < 2 {
		fmt.Fprintln(std.err, "sara: type: missing operand")
		return 1
	}
	status := 0
	for _, name := range args[1:] {
		if _, ok := builtins[name]; ok {
			fmt.Fprintf(std.out, "%s is a shell builtin\n", name)
		} else if p, err := exec.LookPath(name); err == nil {
			fmt.Fprintf(std.out, "%s is %s\n", name, p)
		} else {
			fmt.Fprintf(std.err, "%ssara: type: %s: not found%s\n", red, name, reset)
			status = 1
		}
	}
	return status
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
