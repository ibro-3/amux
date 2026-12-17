// Command amux is an agent-aware terminal multiplexer.
package main

import (
	"fmt"
	"io"
	"os"

	"amux/internal/version"
)

const usage = `amux - agent-aware terminal multiplexer

usage:
  amux                       open the TUI
  amux daemon [start|stop|status|restart]
  amux ls [--json]
  amux new <agent> [--name N] [--prompt P] [--cwd DIR] [--no-worktree]
  amux send <target> <text>
  amux attach <name>
  amux close <name> [--merge|--keep|--remove]
  amux restore [name|--all]
  amux orphans [--kill]
  amux --version
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches a single amux invocation and returns its exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "amux: tui not implemented yet")
		return 1
	}

	switch args[0] {
	case "--version", "-v", "version":
		fmt.Fprintln(stdout, version.String())
		return 0
	case "--help", "-h", "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "daemon", "ls", "new", "send", "attach", "close", "restore", "orphans", "hook":
		fmt.Fprintf(stderr, "amux: %s: not implemented yet\n", args[0])
		return 1
	default:
		fmt.Fprintf(stderr, "amux: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
