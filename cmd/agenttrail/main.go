// Command agenttrail searches, exports and syncs coding-agent sessions.
package main

import (
	"fmt"
	"io"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `agenttrail: search, export and sync coding-agent sessions

Usage:
  agenttrail <command> [flags]

Commands:
  version    print the version
  help       show this help

More commands (index, search, tui, show, export, sync, doctor) are coming.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "agenttrail %s\n", version)
		return 0
	case "help", "--help", "-h":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "agenttrail: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
