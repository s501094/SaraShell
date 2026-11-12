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

## Roadmap

- **Stage 2 — Daily-usable:** persistent history, globbing (`*.go`), `&&` `||` `;`,
  job control (`&`, `fg`, `bg`, Ctrl+Z), aliases, `~/.sararc`
- **Stage 3 — Fish-like:** syntax highlighting, autosuggestions, richer
  completions, scripting (`if`/`for`/`function`), git-aware prompt

## Layout

```
cmd/sara/          entry point, signal setup, REPL loop
internal/lexer/    quoting, escapes, expansion, operators
internal/parser/   tokens -> pipeline of commands + redirects
internal/shell/    execution, builtins, prompt, completion
internal/line/     raw-mode line editor
legacy/            original Python version
```
