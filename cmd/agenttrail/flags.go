package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/kundan121/agenttrail/internal/filter"
	"github.com/kundan121/agenttrail/internal/index"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources/claudecode"
	"github.com/kundan121/agenttrail/internal/sources/codex"
	"github.com/kundan121/agenttrail/internal/sources/synced"
	tsync "github.com/kundan121/agenttrail/internal/sync"
)

// newFlags makes a flag set that reports errors to stderr instead of
// exiting.
func newFlags(name, summary string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "%s\n\nFlags:\n", summary)
		fs.PrintDefaults()
	}
	return fs
}

// parseInterspersed parses flags that may come before, between or after
// positional arguments ("search auth bug --agent codex"), and returns the
// positional ones. "--" ends flag parsing.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		// flag stops at "--" and drops it; everything after is positional.
		if len(args) > len(rest) && args[len(args)-len(rest)-1] == "--" {
			return append(pos, rest...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// dbFlag registers --db.
func dbFlag(fs *flag.FlagSet) *string {
	return fs.String("db", "", "index database path (default: $AGENTTRAIL_DB or the OS cache dir)")
}

func openIndex(path string) (*index.Index, string, error) {
	if path == "" {
		p, err := index.DefaultPath()
		if err != nil {
			return nil, "", err
		}
		path = p
	}
	ix, err := index.Open(path)
	return ix, path, err
}

type rootFlags struct{ claude, codex *string }

func addRootFlags(fs *flag.FlagSet) rootFlags {
	return rootFlags{
		claude: fs.String("claude-dir", "", "Claude Code data dir (default: $CLAUDE_CONFIG_DIR or ~/.claude)"),
		codex:  fs.String("codex-dir", "", "Codex data dir (default: $CODEX_HOME or ~/.codex)"),
	}
}

// roots is what gets indexed: this machine's agent dirs plus sessions
// pulled from other machines.
func (r rootFlags) roots() ([]index.Root, error) {
	roots, err := r.agentRoots()
	if err != nil {
		return nil, err
	}
	home, err := tsync.Home()
	if err != nil {
		return nil, err
	}
	dir := tsync.SyncedDir(home)
	return append(roots, index.Root{Source: synced.Source{Root: dir}, Dir: dir}), nil
}

// agentRoots is this machine's own agent data, which is what sync push
// sends. Pulled sessions are never pushed on.
func (r rootFlags) agentRoots() ([]index.Root, error) {
	cc, cx := claudecode.Source{}, codex.Source{}
	claudeDir, codexDir := *r.claude, *r.codex
	var err error
	if claudeDir == "" {
		if claudeDir, err = cc.DefaultRoot(); err != nil {
			return nil, err
		}
	}
	if codexDir == "" {
		if codexDir, err = cx.DefaultRoot(); err != nil {
			return nil, err
		}
	}
	// Absolute paths, so the index entries match no matter where agenttrail
	// is run from.
	if claudeDir, err = filepath.Abs(claudeDir); err != nil {
		return nil, err
	}
	if codexDir, err = filepath.Abs(codexDir); err != nil {
		return nil, err
	}
	return []index.Root{{Source: cc, Dir: claudeDir}, {Source: cx, Dir: codexDir}}, nil
}

// parseAgent and parseSince are the CLI flag versions of the filter
// package's parsers.
func parseAgent(s string) (model.Agent, error) { return filter.Agent(s) }

func parseSince(s string, now time.Time) (time.Time, error) {
	t, err := filter.Since(s, now)
	if err != nil {
		return t, errors.New(strings.Replace(err.Error(), "bad since", "bad --since", 1))
	}
	return t, nil
}
