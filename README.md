# sara

A small, fast interactive shell written in Go. Rewrite of an earlier Python
shell (kept in `legacy/` for reference).

## Build & run

```sh
go build -o sara ./cmd/sara
./sara                 # interactive
./sara -c 'ls | wc -l' # one command
echo 'pwd' | ./sara    # script from stdin
./sara -lc 'ls'        # -l and -i work too, so sara can be $SHELL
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
- Executable text files with no `#!` line run as sara scripts, like bash.
  Ones that can't (`activate*`, `*.fish`, binaries for another platform)
  get an explanation instead of a bare "exec format error"
- **Python venvs:** `source .venv/bin/activate` (or `activate.fish`, or
  `activate.sara`) works in any venv; `deactivate` undoes it. sara reads
  the venv's own `activate.sara` if it has one, else a built-in copy of
  [`internal/shell/activate.sara`](internal/shell/activate.sara), which
  finds the venv from its own location and so can be copied into any
  venv unchanged. The prompt shows `(name)` while a venv is active
  (`python -m venv --prompt` is honored); set
  `VIRTUAL_ENV_DISABLE_PROMPT=1` to hide it
- `$SARA_SOURCE` is the absolute path of the file being sourced, like
  bash's `$BASH_SOURCE`
- `unset -f name` removes a function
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
- ✅ **Autosuggestions:** the newest matching history entry appears dimmed
  after the cursor. → / Ctrl+F / End accept it, Alt+F / Ctrl+→ one word
- ✅ **Scripting:**
  - `if … then … elif … else … fi`, `while`, `until`,
    `for x in …; do … done` (`for x; do` loops over `"$@"`), `{ …; }`,
    `!`, `break [n]`, `continue [n]`
  - Functions: `name() { …; }` or `function name { …; }`, with `$1…`,
    `local`, `return [n]`. They work in pipelines and background jobs
  - Arithmetic: `$((…))` and `((…))` with the usual C operators,
    `++`/`--`, `+=` etc., `?:`
  - Builtins: `test` / `[`, `read [-r] [-p prompt] [names]`, `shift`, `:`
  - Redirects on whole blocks: `while read l; do …; done < file`,
    `for …; done | sort`
  - Unfinished input (open `if`, trailing `|`, open quote) continues on a
    `> ` prompt. Multi-line commands are saved to history as one entry
  - Ctrl+C stops a running loop, not just the current command
- ✅ **Prompt:** `user@host:~/dir (branch*) 4.2s $`
  - The branch is read from `.git` directly (worktrees and submodules
    included), with `|rebase` / `|merge` during those
  - `*` means uncommitted or untracked changes. It comes from a background
    `git status`, so the prompt never waits on a slow repo, and it redraws
    itself when the answer arrives
  - Commands that take 3s or more show their duration; `$CMD_DURATION`
    holds the last one in ms
  - Define a `sara_prompt` function to replace the prompt entirely
    (`prompt_git` prints the git part)
- ✅ **Completions from fish:** sara reads fish's completion files
  (`~/.config/fish/completions`, vendor and built-in, about 960 here), so
  options, subcommands and fixed arguments complete for most commands,
  with descriptions. Subcommand-specific options only show after their
  subcommand (`git commit --am<Tab>`); aliases complete like the command
  they run. Anything fish computes with code is skipped
- ✅ **Completion menu:** when Tab can't extend the word, a menu opens under
  the line. Tab / ↓ / → select the next candidate, Shift+Tab / ↑ / ←
  the previous, Enter keeps the choice, Esc puts back what you typed
- ✅ **`z` (frecency jumping):** every directory you `cd` into is recorded
  in `~/.local/share/sara/z` (rupa/z format). `z foo` jumps to the most
  frequently and recently used directory matching foo; `z work api`
  matches terms in order, with the last in the final path component;
  lowercase is case-insensitive. `z` lists the top entries, `z -l foo`
  lists matches, `z -x` forgets the current directory, `z -` is `cd -`,
  and `z <Tab>` completes matching directories. Deleted directories
  drop out automatically

## Layout

```
cmd/sara/          entry point, signal setup, REPL loop
internal/lexer/    quoting, escapes, operators (no expansion)
internal/parser/   tokens -> lists of && / || chains of pipelines
internal/shell/    execution, jobs, expansion/globbing, builtins, completion
internal/line/     raw-mode line editor, history search
internal/history/  persistent history file
internal/theme/    fish color variables -> ANSI
internal/fishcomp/ fish completion files -> option/subcommand specs
legacy/            original Python version
```
