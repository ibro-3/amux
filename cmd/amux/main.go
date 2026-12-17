// Command amux is an agent-aware terminal multiplexer.
package main

import (
	"os"

	"amux/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
