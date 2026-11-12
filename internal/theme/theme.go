// Package theme reads fish's color settings (fish_color_* universal
// variables) and turns them into ANSI escape sequences, so sara highlights
// commands exactly like the user's fish does.
package theme

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Theme holds ready-to-print ANSI sequences ("" means default style).
type Theme struct {
	Normal, Command, Keyword, Error, Param, Option, Quote, Escape,
	Operator, Redirection, End, Comment, ValidPath, Autosuggestion string
}

// fish's built-in defaults, used for anything the user hasn't set.
var defaults = map[string][]string{
	"fish_color_normal":         {"normal"},
	"fish_color_command":        {"blue"},
	"fish_color_error":          {"brred"},
	"fish_color_param":          {"cyan"},
	"fish_color_quote":          {"yellow"},
	"fish_color_escape":         {"brcyan"},
	"fish_color_operator":       {"brcyan"},
	"fish_color_redirection":    {"cyan", "--bold"},
	"fish_color_end":            {"green"},
	"fish_color_comment":        {"red"},
	"fish_color_valid_path":     {"--underline"},
	"fish_color_autosuggestion": {"brblack"},
}

// FishVariablesPath is where fish keeps universal variables.
func FishVariablesPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "fish", "fish_variables")
}

// LoadFish builds a theme from fish's universal variables, falling back to
// fish defaults when the file or a variable is missing.
func LoadFish() *Theme {
	vars, _ := ReadFishVariables(FishVariablesPath())
	return FromVars(vars, TrueColor())
}

// FromVars builds a theme from fish variable values.
func FromVars(vars map[string][]string, truecolor bool) *Theme {
	get := func(name, fallback string) string {
		v, ok := vars[name]
		if !ok || len(v) == 0 {
			if fallback != "" {
				if fv, ok := vars[fallback]; ok && len(fv) > 0 {
					v = fv
				}
			}
			if len(v) == 0 {
				v = defaults[name]
				if len(v) == 0 && fallback != "" {
					v = defaults[fallback]
				}
			}
		}
		return Spec(v, truecolor)
	}
	return &Theme{
		Normal:         get("fish_color_normal", ""),
		Command:        get("fish_color_command", ""),
		Keyword:        get("fish_color_keyword", "fish_color_command"),
		Error:          get("fish_color_error", ""),
		Param:          get("fish_color_param", ""),
		Option:         get("fish_color_option", "fish_color_param"),
		Quote:          get("fish_color_quote", ""),
		Escape:         get("fish_color_escape", ""),
		Operator:       get("fish_color_operator", ""),
		Redirection:    get("fish_color_redirection", ""),
		End:            get("fish_color_end", ""),
		Comment:        get("fish_color_comment", ""),
		ValidPath:      get("fish_color_valid_path", ""),
		Autosuggestion: get("fish_color_autosuggestion", ""),
	}
}

// ReadFishVariables parses fish's fish_variables file, returning only the
// fish_color_* and fish_pager_color_* entries.
func ReadFishVariables(path string) (map[string][]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vars := map[string][]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		rest, ok := strings.CutPrefix(line, "SETUVAR ")
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "--export ")
		name, val, ok := strings.Cut(rest, ":")
		if !ok || !(strings.HasPrefix(name, "fish_color_") || strings.HasPrefix(name, "fish_pager_color_")) {
			continue
		}
		vars[name] = strings.Split(unescape(val), "\x1e")
	}
	return vars, sc.Err()
}

// unescape decodes fish's \xHH and \\ escapes.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			if s[i+1] == 'x' && i+3 < len(s) {
				if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
					b.WriteByte(byte(n))
					i += 3
					continue
				}
			}
			if s[i+1] == '\\' {
				b.WriteByte('\\')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// TrueColor guesses whether the terminal supports 24-bit color.
func TrueColor() bool {
	ct := os.Getenv("COLORTERM")
	if ct == "truecolor" || ct == "24bit" {
		return true
	}
	if os.Getenv("WT_SESSION") != "" { // Windows Terminal
		return true
	}
	switch os.Getenv("TERM_PROGRAM") {
	case "iTerm.app", "vscode", "WezTerm", "ghostty":
		return true
	}
	t := os.Getenv("TERM")
	return strings.Contains(t, "truecolor") || strings.Contains(t, "direct")
}

var named = map[string]int{
	"black": 0, "red": 1, "green": 2, "yellow": 3, "blue": 4, "magenta": 5, "cyan": 6, "white": 7,
	"brblack": 8, "brred": 9, "brgreen": 10, "bryellow": 11, "brblue": 12, "brmagenta": 13, "brcyan": 14, "brwhite": 15,
	"grey": 8, "brgrey": 7,
}

// Spec converts a fish color spec (e.g. ["cyan", "--bold"] or
// ["5f87af", "--background=brblack"]) into an ANSI escape sequence.
func Spec(spec []string, truecolor bool) string {
	var fields []string
	for _, s := range spec {
		fields = append(fields, strings.Fields(s)...)
	}
	var (
		codes  []string
		fgs    []string
		bg     string
		nextBg bool
	)
	for _, f := range fields {
		switch {
		case nextBg:
			bg, nextBg = f, false
		case f == "--bold" || f == "-o":
			codes = append(codes, "1")
		case f == "--dim" || f == "-d":
			codes = append(codes, "2")
		case f == "--italics" || f == "-i":
			codes = append(codes, "3")
		case f == "--underline" || f == "-u":
			codes = append(codes, "4")
		case f == "--reverse" || f == "-r":
			codes = append(codes, "7")
		case f == "--background" || f == "-b":
			nextBg = true
		case strings.HasPrefix(f, "--background="):
			bg = strings.TrimPrefix(f, "--background=")
		case strings.HasPrefix(f, "-b") && len(f) > 2:
			bg = f[2:]
		case f == "normal" || f == "reset":
			// default foreground: nothing to emit
		case strings.HasPrefix(f, "-"):
			// unknown option (e.g. --theme=): ignore
		default:
			fgs = append(fgs, f)
		}
	}
	if fg := colorCode(pick(fgs, truecolor), false, truecolor); fg != "" {
		codes = append(codes, fg)
	}
	if bc := colorCode(bg, true, truecolor); bc != "" {
		codes = append(codes, bc)
	}
	if len(codes) == 0 { // e.g. "normal": default style
		return ""
	}
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

// pick chooses among several foreground colors the way fish does: an RGB
// color when the terminal supports it, otherwise the first named color.
func pick(colors []string, truecolor bool) string {
	if len(colors) == 0 {
		return ""
	}
	for _, c := range colors {
		_, isRGB := parseHex(c)
		if isRGB == truecolor {
			return c
		}
	}
	return colors[0]
}

func colorCode(c string, bg bool, truecolor bool) string {
	if c == "" || c == "normal" || c == "reset" {
		return ""
	}
	base := 30
	if bg {
		base = 40
	}
	if n, ok := named[strings.ToLower(c)]; ok {
		if n < 8 {
			return strconv.Itoa(base + n)
		}
		return strconv.Itoa(base + 60 + n - 8)
	}
	if rgb, ok := parseHex(c); ok {
		kind := 38
		if bg {
			kind = 48
		}
		if truecolor {
			return fmt.Sprintf("%d;2;%d;%d;%d", kind, rgb[0], rgb[1], rgb[2])
		}
		return fmt.Sprintf("%d;5;%d", kind, to256(rgb))
	}
	return ""
}

func parseHex(c string) ([3]int, bool) {
	c = strings.TrimPrefix(c, "#")
	if len(c) == 3 {
		c = string([]byte{c[0], c[0], c[1], c[1], c[2], c[2]})
	}
	if len(c) != 6 {
		return [3]int{}, false
	}
	n, err := strconv.ParseUint(c, 16, 32)
	if err != nil {
		return [3]int{}, false
	}
	return [3]int{int(n >> 16 & 0xff), int(n >> 8 & 0xff), int(n & 0xff)}, true
}

// to256 maps an RGB color to the nearest xterm-256 color cube/grey entry.
func to256(rgb [3]int) int {
	idx := func(v int) int {
		if v < 48 {
			return 0
		}
		if v < 115 {
			return 1
		}
		return (v - 35) / 40
	}
	r, g, b := idx(rgb[0]), idx(rgb[1]), idx(rgb[2])
	cube := 16 + 36*r + 6*g + b
	levels := []int{0, 95, 135, 175, 215, 255}
	cd := sq(levels[r]-rgb[0]) + sq(levels[g]-rgb[1]) + sq(levels[b]-rgb[2])
	avg := (rgb[0] + rgb[1] + rgb[2]) / 3
	gi := max(0, min(23, (avg-3)/10))
	gv := 8 + 10*gi
	gd := sq(gv-rgb[0]) + sq(gv-rgb[1]) + sq(gv-rgb[2])
	if gd < cd {
		return 232 + gi
	}
	return cube
}

func sq(x int) int { return x * x }
