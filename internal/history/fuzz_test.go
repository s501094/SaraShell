package history

import "testing"

// Every entry must come back from the file exactly as it was added.
func FuzzEncode(f *testing.F) {
	for _, s := range []string{"ls", "if x\nthen y\nfi", "a\rb", "#sara-ml:\"x\"", "\"\\n\""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		if got := decode(encode(line)); got != line {
			t.Fatalf("%q came back as %q", line, got)
		}
	})
}
