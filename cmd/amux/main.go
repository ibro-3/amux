// Command amux is an agent-aware terminal multiplexer.
package main

import (
	"os"

	"github.com/ibro-3/amux/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
