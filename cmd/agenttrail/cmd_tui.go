package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/redact"
	"github.com/kundan121/agenttrail/internal/render"
	"github.com/kundan121/agenttrail/internal/tui"
)

func (a *app) tui(args []string) int {
	fs := newFlags("tui", `agenttrail tui [flags] [words...]: browse and search sessions interactively.

Type to search. agent:codex, project:NAME and since:7d in the search box
filter the list. Enter opens a session, ctrl+e exports it as Markdown
(secrets redacted) to the current directory. The index is updated first.

The preview and reader show text as it is, like "show"; only exports are
redacted. Keep that in mind before sharing your screen.`, a.stderr)
	db := dbFlag(fs)
	rf := addRootFlags(fs)
	noIndex := fs.Bool("no-index", false, "don't update the index before starting")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return usageErr(err)
	}
	if !isTerminal(os.Stdout) || !isTerminal(os.Stdin) {
		return a.errorf("tui needs a terminal; use \"agenttrail search\" in scripts")
	}
	ix, _, err := openIndex(*db)
	if err != nil {
		return a.errorf("%v", err)
	}
	defer func() { _ = ix.Close() }()
	if !*noIndex {
		roots, err := rf.roots()
		if err != nil {
			return a.errorf("%v", err)
		}
		if _, err := ix.Update(roots); err != nil {
			return a.errorf("index: %v", err)
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return a.errorf("%v", err)
	}
	m := tui.New(tui.Backend{
		Search: ix.Search,
		Load:   parseHit,
		Export: func(s *model.Session) (string, error) { return exportToDir(s, dir) },
	}, strings.Join(words, " "))
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return a.errorf("tui: %v", err)
	}
	return 0
}

// exportToDir writes a redacted Markdown copy of s into dir and returns a
// status message. It never overwrites an existing file.
func exportToDir(s *model.Session, dir string) (string, error) {
	var rep redact.Report
	md := render.Markdown(redact.Session(s, &rep), render.DefaultOptions)
	name := "agenttrail-" + safeName(s.ID) + ".md"
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%s already exists", name)
	}
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(md)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(path) // only the file this call just created
		return "", fmt.Errorf("write %s: %w", name, err)
	}
	msg := "exported " + name
	if n := rep.Total(); n > 0 {
		msg += fmt.Sprintf(" (redacted %d secrets)", n)
	}
	return msg, nil
}

// safeName makes a session id usable as a file name on every OS.
func safeName(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), ".-")
	if len(s) > 80 {
		s = s[:80]
	}
	if s == "" {
		s = "session"
	}
	return s
}
