// Command trailvault searches, exports and syncs coding-agent sessions.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// resolveVersion prefers the -ldflags version (release builds), then the
// module version Go records for `go install ...@vX.Y.Z`, then "dev".
func resolveVersion(ldflag string, info *debug.BuildInfo, ok bool) string {
	if ldflag != "dev" && ldflag != "" {
		return ldflag
	}
	if ok && info != nil {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return strings.TrimPrefix(v, "v")
		}
	}
	return "dev"
}

const usage = `trailvault: search, export and sync coding-agent sessions

Usage:
  trailvault <command> [flags]

Commands:
  index      scan Claude Code and Codex session files and update the search index
  search     full-text search across indexed sessions
  show       print a session in the terminal
  export     write a session as Markdown, with secrets redacted
  tui        browse and search sessions interactively
  sync       copy sessions between your machines, encrypted (init, push, pull, status)
  version    print the version
  help       show this help

Run "trailvault <command> -h" for a command's flags.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// app carries what commands need from the outside world, so tests can
// swap it.
type app struct {
	stdout, stderr io.Writer
	color          bool
}

func run(args []string, stdout, stderr io.Writer) int {
	a := &app{stdout: stdout, stderr: stderr, color: isTerminal(stdout) && os.Getenv("NO_COLOR") == ""}
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "index":
		return a.index(args[1:])
	case "search":
		return a.search(args[1:])
	case "show":
		return a.show(args[1:])
	case "export":
		return a.export(args[1:])
	case "tui":
		return a.tui(args[1:])
	case "sync":
		return a.sync(args[1:])
	case "version", "--version", "-v":
		info, ok := debug.ReadBuildInfo()
		_, _ = fmt.Fprintf(stdout, "trailvault %s\n", resolveVersion(version, info, ok))
		return 0
	case "help", "--help", "-h":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "trailvault: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func (a *app) errorf(format string, args ...any) int {
	_, _ = fmt.Fprintf(a.stderr, "trailvault: "+format+"\n", args...)
	return 1
}

func (a *app) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.stdout, format, args...)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
