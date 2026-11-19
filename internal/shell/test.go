package shell

import (
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// builtinTest implements test and [:
//
//	-e -f -d -L/-h -r -w -x -s -p -S -b -c FILE   -z -n STRING
//	S1 = S2  S1 == S2  S1 != S2  S1 < S2  S1 > S2
//	N1 -eq -ne -lt -le -gt -ge N2   F1 -nt -ot F2
//	! EXPR   EXPR -a EXPR   EXPR -o EXPR   ( EXPR )
//
// Status 0 = true, 1 = false, 2 = error.
func builtinTest(_ *Shell, args []string, std stdio) int {
	name := args[0]
	args = args[1:]
	if name == "[" {
		if len(args) == 0 || args[len(args)-1] != "]" {
			fmt.Fprintln(std.err, "sara: [: missing `]'")
			return 2
		}
		args = args[:len(args)-1]
	}
	t := &testParser{args: args}
	v, err := t.or()
	if err == nil && t.i < len(t.args) {
		err = fmt.Errorf("%s: unexpected argument", t.args[t.i])
	}
	if err != nil {
		fmt.Fprintf(std.err, "sara: %s: %v\n", name, err)
		return 2
	}
	if v {
		return 0
	}
	return 1
}

type testParser struct {
	args []string
	i    int
}

func (t *testParser) peek(k int) (string, bool) {
	if t.i+k < len(t.args) {
		return t.args[t.i+k], true
	}
	return "", false
}

func (t *testParser) left() int { return len(t.args) - t.i }

func (t *testParser) or() (bool, error) {
	v, err := t.and()
	for err == nil {
		if a, _ := t.peek(0); a != "-o" {
			break
		}
		t.i++
		var r bool
		r, err = t.and()
		v = v || r
	}
	return v, err
}

func (t *testParser) and() (bool, error) {
	v, err := t.not()
	for err == nil {
		if a, _ := t.peek(0); a != "-a" {
			break
		}
		t.i++
		var r bool
		r, err = t.not()
		v = v && r
	}
	return v, err
}

func (t *testParser) not() (bool, error) {
	// "!" negates, unless it's a lone operand or the left side of a
	// binary test like "! = x".
	if a, _ := t.peek(0); a == "!" && t.left() > 1 {
		if b, _ := t.peek(1); !(t.left() == 3 && isBinaryTest(b)) {
			t.i++
			v, err := t.not()
			return !v, err
		}
	}
	return t.primary()
}

func isBinaryTest(op string) bool {
	switch op {
	case "=", "==", "!=", "<", ">", "-eq", "-ne", "-lt", "-le", "-gt", "-ge", "-nt", "-ot", "-ef":
		return true
	}
	return false
}

func (t *testParser) primary() (bool, error) {
	a, ok := t.peek(0)
	if !ok {
		return false, fmt.Errorf("argument expected")
	}
	// Binary test: A OP B.
	if op, ok := t.peek(1); ok && isBinaryTest(op) && t.left() >= 3 {
		b, _ := t.peek(2)
		t.i += 3
		return binaryTest(a, op, b)
	}
	if a == "(" && t.left() >= 3 {
		t.i++
		v, err := t.or()
		if err != nil {
			return false, err
		}
		if c, _ := t.peek(0); c != ")" {
			return false, fmt.Errorf("missing `)'")
		}
		t.i++
		return v, nil
	}
	// Unary test: -X ARG.
	if len(a) == 2 && a[0] == '-' && t.left() >= 2 {
		if v, known := unaryTest(a[1], t.args[t.i+1]); known {
			t.i += 2
			return v, nil
		}
	}
	// A lone string is true if it's non-empty.
	t.i++
	return a != "", nil
}

func unaryTest(op byte, arg string) (result, known bool) {
	switch op {
	case 'z':
		return arg == "", true
	case 'n':
		return arg != "", true
	case 'L', 'h':
		fi, err := os.Lstat(arg)
		return err == nil && fi.Mode()&os.ModeSymlink != 0, true
	case 'r':
		return unix.Access(arg, unix.R_OK) == nil, true
	case 'w':
		return unix.Access(arg, unix.W_OK) == nil, true
	case 'x':
		return unix.Access(arg, unix.X_OK) == nil, true
	case 't':
		fd, err := strconv.Atoi(arg)
		if err != nil {
			return false, true
		}
		_, err = unix.IoctlGetTermios(fd, unix.TCGETS)
		return err == nil, true
	}
	fi, err := os.Stat(arg)
	switch op {
	case 'e':
		return err == nil, true
	case 'f':
		return err == nil && fi.Mode().IsRegular(), true
	case 'd':
		return err == nil && fi.IsDir(), true
	case 's':
		return err == nil && fi.Size() > 0, true
	case 'p':
		return err == nil && fi.Mode()&os.ModeNamedPipe != 0, true
	case 'S':
		return err == nil && fi.Mode()&os.ModeSocket != 0, true
	case 'b':
		return err == nil && fi.Mode()&os.ModeDevice != 0 && fi.Mode()&os.ModeCharDevice == 0, true
	case 'c':
		return err == nil && fi.Mode()&os.ModeCharDevice != 0, true
	}
	return false, false
}

func binaryTest(a, op, b string) (bool, error) {
	switch op {
	case "=", "==":
		return a == b, nil
	case "!=":
		return a != b, nil
	case "<":
		return a < b, nil
	case ">":
		return a > b, nil
	case "-nt", "-ot", "-ef":
		fa, errA := os.Stat(a)
		fb, errB := os.Stat(b)
		switch op {
		case "-nt":
			return errA == nil && (errB != nil || fa.ModTime().After(fb.ModTime())), nil
		case "-ot":
			return errB == nil && (errA != nil || fa.ModTime().Before(fb.ModTime())), nil
		default:
			return errA == nil && errB == nil && os.SameFile(fa, fb), nil
		}
	}
	x, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return false, fmt.Errorf("%s: integer expression expected", a)
	}
	y, err := strconv.ParseInt(b, 10, 64)
	if err != nil {
		return false, fmt.Errorf("%s: integer expression expected", b)
	}
	switch op {
	case "-eq":
		return x == y, nil
	case "-ne":
		return x != y, nil
	case "-lt":
		return x < y, nil
	case "-le":
		return x <= y, nil
	case "-gt":
		return x > y, nil
	}
	return x >= y, nil // -ge
}
