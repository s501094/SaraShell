// sara is a small, fast interactive shell.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"

	"github.com/s501094/sara/internal/line"
	"github.com/s501094/sara/internal/shell"
)

func main() {
	sh := shell.New()

	// sara -c "command"
	if len(os.Args) > 2 && os.Args[1] == "-c" {
		sh.RunLine(os.Args[2])
		os.Exit(sh.LastStatus)
	}

	// The shell must survive Ctrl+C / Ctrl+\ while a child runs; the child
	// still gets the default behaviour because handlers reset on exec.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGQUIT)
	go func() {
		for range sigs {
		}
	}()
	// No job control yet (stage 2): keep Ctrl+Z from stopping the shell.
	signal.Ignore(syscall.SIGTSTP, syscall.SIGTTIN, syscall.SIGTTOU)

	if !term.IsTerminal(int(os.Stdin.Fd())) {
		runScript(sh, os.Stdin)
		os.Exit(sh.LastStatus)
	}

	ed := line.New()
	ed.Complete = sh.Complete
	for !sh.Exited {
		input, err := ed.ReadLine(sh.Prompt())
		switch {
		case errors.Is(err, line.ErrInterrupt):
			sh.LastStatus = 130
			continue
		case errors.Is(err, io.EOF):
			os.Exit(sh.LastStatus)
		case err != nil:
			fmt.Fprintln(os.Stderr, "sara:", err)
			os.Exit(1)
		}
		ed.AddHistory(input)
		sh.RunLine(input)
	}
	os.Exit(sh.ExitCode)
}

// runScript executes lines from a non-terminal stdin (pipes, files).
func runScript(sh *shell.Shell, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() && !sh.Exited {
		sh.RunLine(sc.Text())
	}
	if sh.Exited {
		os.Exit(sh.ExitCode)
	}
}
