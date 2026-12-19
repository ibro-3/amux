// Package cli implements amux's command-line interface.
package cli

import (
	"fmt"
	"io"

	"github.com/ibro-3/amux/internal/version"
)

const usage = `amux - agent-aware terminal multiplexer

usage:
  amux                       open the TUI
  amux daemon [start|stop|status|restart]
  amux ls [--json]
  amux new [--name N] [--prompt P] [--cwd DIR] [--no-worktree] [--attach] <agent>
  amux send [--queue-if-busy] [--no-enter] <target> <text>
  amux attach [--read-only] <name>
  amux close [--merge|--keep|--remove] [--yes] <name>
  amux restore [name|--all]
  amux orphans [--kill]
  amux --version
`

// Run dispatches one amux invocation and returns its exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runTUI(stdout, stderr)
	}

	switch args[0] {
	case "--version", "-v", "version":
		fmt.Fprintln(stdout, version.String())
		return 0
	case "--help", "-h", "help":
		fmt.Fprint(stdout, usage)
		return 0
	case "daemon":
		return runDaemon(args[1:], stdout, stderr)
	case "ls":
		return runLs(args[1:], stdout, stderr)
	case "new":
		return runNew(args[1:], stdout, stderr)
	case "send":
		return runSend(args[1:], stdout, stderr)
	case "attach":
		return runAttach(args[1:], stdout, stderr)
	case "close":
		return runClose(args[1:], stdout, stderr)
	case "restore":
		return runRestore(args[1:], stdout, stderr)
	case "orphans":
		return runOrphans(args[1:], stdout, stderr)
	case "hook":
		return runHook(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "amux: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
