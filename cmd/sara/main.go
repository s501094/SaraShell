// sara is a small, fast interactive shell.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/s501094/SaraShell/internal/history"
	"github.com/s501094/SaraShell/internal/line"
	"github.com/s501094/SaraShell/internal/shell"
	"github.com/s501094/SaraShell/internal/theme"
)

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "sara:", err)
		os.Exit(2)
	}
	sh := shell.New()
	sh.SetArgs(opts.args) // before ~/.sararc, which may read or change them
	atPrompt := !opts.hasCommand && len(opts.args) == 0 && term.IsTerminal(int(os.Stdin.Fd()))
	if opts.interactive && !atPrompt { // interactive() loads ~/.sararc itself
		sh.SourceRC()
		sh.ClearInterrupt() // Ctrl+C in ~/.sararc must not skip the command
		if sh.Exited {      // ~/.sararc ran exit
			os.Exit(sh.Status())
		}
	}
	switch {
	case opts.hasCommand: // sara -c 'command' [$0 args...]
		sh.RunLine(opts.command)
	case len(opts.args) > 0: // sara script.sh [args...]
		f, err := os.Open(opts.args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "sara:", err)
			os.Exit(127)
		}
		sh.RunScript(f)
	case !atPrompt: // echo 'ls' | sara
		sh.RunScript(os.Stdin)
	default:
		interactive(sh)
	}
	os.Exit(sh.Status())
}

type options struct {
	interactive bool
	hasCommand  bool
	command     string
	args        []string // $0 and arguments, or the script and its arguments
}

// parseArgs reads the options other programs pass to $SHELL, alone or combined
// (-lc 'command'). -l is accepted and does nothing: sara has no login files.
func parseArgs(args []string) (options, error) {
	var opts options
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		arg := args[0]
		args = args[1:]
		if arg == "--" || arg == "-" { // both end the options
			break
		}
		if arg == "--login" {
			continue
		}
		for _, flag := range arg[1:] {
			switch flag {
			case 'c':
				opts.hasCommand = true
			case 'i':
				opts.interactive = true
			case 'l':
			default:
				return opts, fmt.Errorf("%s: invalid option", arg)
			}
		}
	}
	if opts.hasCommand {
		if len(args) == 0 {
			return opts, errors.New("-c: option requires an argument")
		}
		opts.command, args = args[0], args[1:]
	}
	opts.args = args
	return opts, nil
}

func interactive(sh *shell.Shell) {
	// Catch (and ignore) terminal signals in the shell itself. Unlike
	// signal.Ignore, caught signals reset to default in child processes,
	// so Ctrl+C / Ctrl+Z still work on the programs you run.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU, syscall.SIGHUP)
	go func() {
		for sig := range sigs {
			switch sig {
			case syscall.SIGHUP: // terminal closed: take every job with us
				sh.HangupJobs(true)
				os.Exit(128 + int(syscall.SIGHUP))
			case syscall.SIGINT: // Ctrl+C while the shell runs a loop
				sh.Interrupt()
			}
		}
	}()
	if err := sh.EnableJobControl(); err != nil {
		fmt.Fprintln(os.Stderr, "sara: job control disabled:", err)
	}

	sh.Interactive = true
	hist := history.Load(history.DefaultPath(), 10000)
	sh.History = hist
	sh.SourceRC()

	// Highlight with the user's fish colors (NO_COLOR turns it off).
	if os.Getenv("NO_COLOR") == "" {
		sh.Theme = theme.LoadFish()
	}

	ed := line.New()
	ed.Complete = func(before string) (int, []line.Candidate) {
		start, cs := sh.Complete(before)
		out := make([]line.Candidate, len(cs))
		for i, c := range cs {
			out[i] = line.Candidate{Text: c.Text, Desc: c.Desc}
		}
		return start, out
	}
	ed.History = hist
	ed.Highlight = sh.Highlight
	ed.Suggest = hist.Suggest
	sh.OnPromptChange = ed.Wake
	if sh.Theme != nil {
		ed.SuggestionStyle = sh.Theme.Autosuggestion
	}
	eioRetries := 0
	for !sh.Exited {
		sh.ReapJobs()
		sh.RefreshCommands()
		ed.Reprompt = sh.Prompt
		input, err := ed.ReadLine(sh.Prompt())
		switch {
		case errors.Is(err, line.ErrInterrupt):
			sh.LastStatus = 130
			continue
		case errors.Is(err, io.EOF):
			sh.RunLine("exit") // warns once about stopped jobs
			continue
		case errors.Is(err, syscall.EIO) && eioRetries < 3 && sh.ReclaimTerminal():
			// Something left another process group owning the terminal.
			// Take it back rather than dying; give up if that keeps failing.
			eioRetries++
			continue
		case err != nil:
			fmt.Fprintln(os.Stderr, "sara:", err)
			os.Exit(1)
		}
		eioRetries = 0
		// Keep reading while a construct is open (if ... fi, a trailing |).
		ed.Reprompt = nil // keep the "> " prompt
		for sh.Incomplete(input) {
			more, err := ed.ReadLine("> ")
			if err != nil { // Ctrl+C or Ctrl+D abandons the whole command
				if errors.Is(err, io.EOF) {
					fmt.Fprintln(os.Stderr, "sara: unexpected end of input")
				}
				input = ""
				sh.LastStatus = 130
				break
			}
			input += "\n" + more
		}
		if strings.TrimSpace(input) == "" {
			continue
		}
		// A leading space keeps a command out of history.
		if !strings.HasPrefix(input, " ") {
			hist.Add(input)
		}
		sh.ClearInterrupt()
		start := time.Now()
		sh.RunLine(input)
		sh.SetDuration(time.Since(start))
	}
	sh.HangupJobs(false)
}
