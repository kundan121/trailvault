// Package filter turns what people type (agent names, ages, inline
// "agent:codex since:7d" tokens) into an index query. The CLI flags and the
// TUI search box share it.
package filter

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kundan121/agenttrail/internal/index"
	"github.com/kundan121/agenttrail/internal/model"
)

// Agent accepts the agent names people are likely to type.
func Agent(s string) (model.Agent, error) {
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

// Since accepts a relative age (30m, 24h, 7d, 2w) or a date (2026-11-01,
// local time) and returns the earliest time it allows.
func Since(s string, now time.Time) (time.Time, error) {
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
	return time.Time{}, errors.New("bad since " + strconv.Quote(s) + " (use e.g. 24h, 7d, 2w or 2026-11-01)")
}

// Parse splits a search box line into a query. Tokens of the form
// agent:NAME, project:TEXT and since:AGE set filters; everything else is
// search text. A token whose value doesn't parse is an error, and the rest
// of the query is still returned so callers can keep showing results.
func Parse(line string, now time.Time) (index.Query, error) {
	var q index.Query
	var words []string
	var errs []error
	for _, f := range strings.Fields(line) {
		key, val, ok := strings.Cut(f, ":")
		if !ok || val == "" {
			words = append(words, f)
			continue
		}
		switch strings.ToLower(key) {
		case "agent":
			a, err := Agent(val)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			q.Agent = a
		case "project":
			q.Project = val
		case "since":
			t, err := Since(val, now)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			q.Since = t
		default:
			words = append(words, f)
		}
	}
	q.Text = strings.Join(words, " ")
	return q, errors.Join(errs...)
}
