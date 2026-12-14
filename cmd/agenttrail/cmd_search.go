package main

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/kundan121/agenttrail/internal/index"
)

func (a *app) search(args []string) int {
	fs := newFlags("search", `agenttrail search [flags] <words...>: full-text search across indexed sessions.

Words are ANDed. Use "quotes" for a phrase and a trailing * for a prefix.
With no words, lists sessions newest first. Run "agenttrail index" first.`, a.stderr)
	db := dbFlag(fs)
	agent := fs.String("agent", "", "only this agent: claude or codex")
	project := fs.String("project", "", "only sessions whose project name or directory contains this")
	since := fs.String("since", "", "only sessions active since: 24h, 7d, 2w or 2026-11-01 (sessions with no timestamps are left out)")
	limit := fs.Int("limit", 20, "maximum results")
	raw := fs.Bool("raw", false, "pass the query to SQLite FTS5 as is (OR, NOT, NEAR, column:term)")
	asJSON := fs.Bool("json", false, "print results as JSON")
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return usageErr(err)
	}
	ag, err := parseAgent(*agent)
	if err != nil {
		return a.errorf("%v", err)
	}
	sinceT, err := parseSince(*since, time.Now())
	if err != nil {
		return a.errorf("%v", err)
	}
	ix, _, err := openIndex(*db)
	if err != nil {
		return a.errorf("%v", err)
	}
	defer func() { _ = ix.Close() }()

	hits, err := ix.Search(index.Query{
		Text:    strings.Join(words, " "),
		Raw:     *raw,
		Agent:   ag,
		Project: *project,
		Since:   sinceT,
		Limit:   *limit,
	})
	if err != nil {
		return a.errorf("search: %v", err)
	}

	if *asJSON {
		if hits == nil {
			hits = []index.Hit{}
		}
		for i := range hits {
			hits[i].Snippet = plainSnippet(hits[i].Snippet)
		}
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(hits); err != nil {
			return a.errorf("%v", err)
		}
		return 0
	}

	if len(hits) == 0 {
		if st, err := ix.Stats(); err == nil && st.Sessions == 0 {
			_, _ = a.stderr.Write([]byte("The index is empty. Run \"agenttrail index\" first.\n"))
		} else {
			_, _ = a.stderr.Write([]byte("No matches.\n"))
		}
		return 1
	}
	for i, h := range hits {
		if i > 0 {
			a.printf("\n")
		}
		title := h.Title
		if title == "" {
			title = "(untitled)"
		}
		a.printf("%s\n", a.bold(title))
		a.printf("  %s · %s · %s · %s\n", h.Agent, orDash(h.Project), h.Started.Local().Format("2006-01-02 15:04"), h.ID)
		if h.Snippet != "" {
			a.printf("  %s\n", a.highlight(h.Snippet))
		}
	}
	return 0
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func plainSnippet(s string) string {
	return strings.NewReplacer(index.SnippetStart, "", index.SnippetEnd, "").Replace(s)
}

const (
	ansiBold   = "\x1b[1m"
	ansiYellow = "\x1b[1;33m"
	ansiReset  = "\x1b[0m"
)

func (a *app) bold(s string) string {
	if !a.color {
		return s
	}
	return ansiBold + s + ansiReset
}

func (a *app) highlight(s string) string {
	if !a.color {
		return plainSnippet(s)
	}
	return strings.NewReplacer(index.SnippetStart, ansiYellow, index.SnippetEnd, ansiReset).Replace(s)
}
