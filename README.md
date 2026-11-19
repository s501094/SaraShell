# sara

A small, fast interactive shell written in Go. Rewrite of an earlier Python
shell (kept in `legacy/` for reference).

## Build & run

```sh
go build -o sara ./cmd/sara
./sara                 # interactive
./sara -c 'ls | wc -l' # one command
echo 'pwd' | ./sara    # script from stdin
```

## Stage 1 — Basic ✅

- Quoting: `"double $VARS"`, `'single literal'`, `back\ slash` escapes
- Expansion: `$VAR`, `${VAR}`, `$?`, `~`
- Pipes `|` and redirects `>`, `>>`, `<`, `2>`, `2>>`
- Builtins: `cd` (incl. `cd -`), `echo [-n]`, `exit [n]`, `export`, `unset`, `pwd`, `type`
- Line editing: arrows, Home/End, Delete, Ctrl+A/E/B/F/K/U/W/L/P/N
- In-session history (Up/Down)
- Tab completion: commands, files, dirs after `cd`, subcommands for git/docker/go
- Ctrl+C cancels the line or kills the running command — never the shell
- Prompt `user@host:~/dir$`, with `$` red after a failing command

## Stage 2 — Daily-usable ✅

- **Chaining:** `a; b`, `a && b`, `a || b`
- **Globbing:** `*.go`, `?.txt`, `[ab]*`, `**/*.go` (recursive). Dotfiles only
  match patterns that start with `.`; quoted patterns stay literal; no match
  passes the word through unchanged (like bash)
- **Job control:** `cmd &`, Ctrl+Z, `jobs [-l]`, `fg [%n]`, `bg [%n]`,
  `kill [-SIG] %n|pid`, `wait`, `disown`, `$!`. Background chains like
  `make && ./run &` work as a single job
- **History** saved to `~/.local/share/sara/history`, shared between sessions,
  deduplicated. Up/Down filters by what you've typed (fish-style), Ctrl+R
  searches. Start a command with a space to keep it out of history.
  `history [n]`, `history -c`
- **Aliases:** `alias ll='ls -la'`, `unalias`, `type ll`
- **Variables:** `NAME=value` makes a shell variable that child processes
  don't see; `export NAME` (or `export NAME=value`) passes it on. `set`
  lists shell variables. Scripts get `$0`, `$1`–`$9`, `${10}`, `$#`, `$*`,
  `$@` / `"$@"`; `set -- a b` replaces them
- **Command substitution:** `$(cmd)` and `` `cmd` ``, nestable. Unquoted
  output splits into separate arguments; `"$(cmd)"` stays one
- Builtins in a pipeline that would change the shell (`cd`, `exit`,
  `export x=1`, ...) run in a subshell, like bash
- **Config:** `~/.sararc` runs at startup (see `examples/sararc`);
  `source file` / `. file`
- **More redirects:** `2>&1`, `>&2`, `&>`, `&>>`
- `FOO=bar cmd` sets a variable for one command; `FOO=bar` alone sets it
- Run scripts: `sara script.sh`, or a `#!/path/to/sara` shebang
- Builtins added: `exec`, `true`, `false`
- Word movement: Ctrl/Alt+Left/Right, Alt+D, Alt+Backspace
- Exiting hangs up stopped jobs; closing the terminal hangs up all jobs
  (except disowned ones)
- Bracketed paste: pasted newlines are inserted (shown as ↵), never run
  until you press Enter. Wide characters (CJK, emoji) and terminal
  resizes are handled
- Terminal modes are restored after every program, so a crashed TUI app
  can't leave the prompt broken

## Stage 3 — Fish-like (in progress)

- ✅ **Syntax highlighting as you type, using your fish colors.** sara reads
  the `fish_color_*` universal variables from `~/.config/fish/fish_variables`,
  so changing colors in fish (`fish_config`, `set -U fish_color_command ...`)
  changes them in sara too. Unknown commands show in `fish_color_error`,
  existing paths are underlined. Set `NO_COLOR=1` to turn it off.
- Command lookups use an index of `$PATH` built in the background, so
  highlighting stays instant even with slow `/mnt/c` directories under WSL.
- ⬜ autosuggestions, richer completions, scripting (`if`/`for`/`function`),
  git-aware prompt

## Layout

```
cmd/sara/          entry point, signal setup, REPL loop
internal/lexer/    quoting, escapes, operators (no expansion)
internal/parser/   tokens -> lists of && / || chains of pipelines
internal/shell/    execution, jobs, expansion/globbing, builtins, completion
internal/line/     raw-mode line editor, history search
internal/history/  persistent history file
internal/theme/    fish color variables -> ANSI
legacy/            original Python version
```
