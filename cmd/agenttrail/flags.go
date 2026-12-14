package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kundan121/agenttrail/internal/index"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources/claudecode"
	"github.com/kundan121/agenttrail/internal/sources/codex"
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

func (r rootFlags) roots() ([]index.Root, error) {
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

// parseAgent accepts the agent names people are likely to type.
func parseAgent(s string) (model.Agent, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case "claude", "claude-code", "claudecode", "cc":
		return model.ClaudeCode, nil
	case "codex":
		return model.Codex, nil
	}
	return "", fmt.Errorf("unknown agent %q (use claude or codex)", s)
}

// parseSince accepts a relative age (30m, 24h, 7d, 2w) or a date
// (2026-11-01, local time).
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if n := len(s); n > 1 && (s[n-1] == 'd' || s[n-1] == 'w') {
		num, err := strconv.Atoi(s[:n-1])
		if err == nil && num >= 0 {
			days := num
			if s[n-1] == 'w' {
				days *= 7
			}
			return now.AddDate(0, 0, -days), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, errors.New("bad --since " + strconv.Quote(s) + " (use e.g. 24h, 7d, 2w or 2026-11-01)")
}
