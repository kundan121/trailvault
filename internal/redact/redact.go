// Package redact finds secrets in text and replaces them before the text
// leaves the machine (Markdown export now, sync later).
//
// It is pattern based: known token formats plus "name = value" assignments
// for secret-sounding names. It will miss secrets with no recognisable
// shape, so treat it as a safety net, not a guarantee.
//
// Known gaps: an unquoted letters-only value is taken to be code (it looks
// like cfg.Password), so "DB_PASSWORD = correcthorsebattery" with spaces,
// or "client_secret: correcthorsebattery" in YAML, is left alone. Only a
// whole "NAME=value" line counts as a literal. A secret in a URL path, such
// as a webhook URL, is not caught, and neither is a password that looks
// exactly like a shell variable ($NAME).
package redact

import (
	"regexp"
	"sort"
	"strings"

	"github.com/kundan121/agenttrail/internal/model"
)

// Rule is one kind of secret.
type Rule struct {
	Name string
	re   *regexp.Regexp
	// group, if non-zero, is the submatch to replace; the rest of the match
	// (for example "password=") is kept so the text still reads.
	group int
	// keep, if set, can veto a match: val is the text that would be
	// replaced, prev and next the input before and after it.
	keep func(prev, val, next string) bool
}

// Rules are checked in order; earlier rules win where matches overlap.
var Rules = []Rule{
	{Name: "private-key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)},
	{Name: "anthropic-key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{Name: "openai-key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`)},
	{Name: "github-token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})`)},
	{Name: "gitlab-token", re: regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	{Name: "aws-access-key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{Name: "aws-secret-key", re: regexp.MustCompile(`(?i)aws_?secret_?access_?key["']?\s*[:=]\s*["']?([A-Za-z0-9/+]{40})(?:[^A-Za-z0-9/+]|$)`), group: 1},
	{Name: "slack-token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{Name: "stripe-key", re: regexp.MustCompile(`\b(?:sk|rk)_live_[A-Za-z0-9]{20,}`)},
	{Name: "google-api-key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{Name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{Name: "url-password", re: regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s:/@]+:([^\s@/]{3,})@`), group: 1},
	{Name: "bearer-token", re: regexp.MustCompile(`(?i)\bauthorization:\s*bearer\s+([A-Za-z0-9._~+/=-]{16,})`), group: 1},
	// name = "value" for names that say they hold a secret. The value must
	// look like a credential (no spaces, 8+ chars) to keep false positives
	// on prose and code down.
	{Name: "secret-assignment", re: regexp.MustCompile(`(?i)\b[A-Z0-9_.-]*(?:password|passwd|secret|api_?key|access_?token|auth_?token|private_?key|client_?secret)[A-Z0-9_]*["']?\s*[:=]\s*["']?([^\s"'` + "`" + `,;(){}\[\]]{8,})`), group: 1, keep: looksLikeValue},
}

// Finding counts redactions for one rule.
type Finding struct {
	Rule  string `json:"rule"`
	Count int    `json:"count"`
}

// Report is what one or more Redact calls removed.
type Report struct {
	counts map[string]int
}

// add counts one redaction.
func (r *Report) add(rule string) {
	if r.counts == nil {
		r.counts = map[string]int{}
	}
	r.counts[rule]++
}

// Total is the number of secrets redacted.
func (r *Report) Total() int {
	n := 0
	for _, c := range r.counts {
		n += c
	}
	return n
}

// Findings lists counts per rule, sorted by rule name.
func (r *Report) Findings() []Finding {
	out := make([]Finding, 0, len(r.counts))
	for k, v := range r.counts {
		out = append(out, Finding{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rule < out[j].Rule })
	return out
}

// Placeholder is what a secret is replaced with.
func Placeholder(rule string) string { return "[REDACTED:" + rule + "]" }

type span struct {
	start, end int
	rule       string
}

// String redacts s and records what it removed in rep (which may be nil).
func String(s string, rep *Report) string {
	if s == "" {
		return s
	}
	var spans []span
	for _, rule := range Rules {
		for _, m := range rule.re.FindAllStringSubmatchIndex(s, -1) {
			start, end := m[0], m[1]
			if rule.group > 0 && len(m) > 2*rule.group+1 && m[2*rule.group] >= 0 {
				start, end = m[2*rule.group], m[2*rule.group+1]
			}
			if rule.keep != nil && !rule.keep(s[:start], s[start:end], s[end:]) {
				continue
			}
			if strings.HasPrefix(s[start:end], "[REDACTED:") {
				continue // already redacted, e.g. a re-export
			}
			if overlaps(spans, start, end) {
				continue
			}
			spans = append(spans, span{start, end, rule.Name})
		}
	}
	if len(spans) == 0 {
		return s
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(s[last:sp.start])
		b.WriteString(Placeholder(sp.rule))
		last = sp.end
		if rep != nil {
			rep.add(sp.rule)
		}
	}
	b.WriteString(s[last:])
	return b.String()
}

var (
	// envRef is a shell variable reference such as $API_KEY.
	envRef = regexp.MustCompile(`^\$[A-Za-z_][A-Za-z0-9_]*$`)
	// urlValue is a plain URL with no query or fragment. URLs with a
	// password in them are caught by the url-password rule instead. A URL
	// with ?key=value is not skipped, since the query may hold the secret.
	urlValue = regexp.MustCompile(`^[a-z][a-z0-9+.-]*://[^?#]*$`)
	// envLine is the start of a .env or shell line, "NAME=" or
	// "export NAME=", with nothing else before it on the line.
	envLine = regexp.MustCompile(`^\s*(?:export\s+)?[A-Za-z_][A-Za-z0-9_.-]*=$`)
)

// looksLikeValue rejects assignments whose right-hand side is code rather
// than a literal: a function call (os.Getenv("X")), a variable reference
// ($API_KEY), a plain URL, or a bare identifier such as cfg.Password or
// self.secret (letters, dots and underscores, no digits).
//
// Quoted values and whole .env-style lines (DB_PASSWORD=value) are always
// treated as literals, since that is what `cat .env` prints.
func looksLikeValue(prev, val, next string) bool {
	if envRef.MatchString(val) || urlValue.MatchString(val) {
		return false
	}
	if strings.HasSuffix(prev, `"`) || strings.HasSuffix(prev, "'") {
		return true
	}
	if strings.HasPrefix(next, "(") {
		return false
	}
	line := prev[strings.LastIndexByte(prev, '\n')+1:]
	rest := next
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	if envLine.MatchString(line) && strings.TrimSpace(rest) == "" {
		return true
	}
	ident, digit := true, false
	for _, r := range val {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r == '_' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
		default:
			ident = false
		}
	}
	return !ident || digit
}

func overlaps(spans []span, start, end int) bool {
	for _, sp := range spans {
		if start < sp.end && sp.start < end {
			return true
		}
	}
	return false
}

// Session returns a redacted copy of s, covering the text, tool calls and
// the metadata (title, project, working directory, branch, file paths and
// the session file's own path, which for Claude Code encodes the cwd).
// The original is not changed.
func Session(s *model.Session, rep *Report) *model.Session {
	c := *s
	c.Path = String(s.Path, rep)
	c.Title = String(s.Title, rep)
	c.Project = String(s.Project, rep)
	c.CWD = String(s.CWD, rep)
	c.GitBranch = String(s.GitBranch, rep)
	if s.Files != nil {
		c.Files = make([]string, len(s.Files))
		for i, f := range s.Files {
			c.Files[i] = String(f, rep)
		}
	}
	c.Messages = make([]model.Message, len(s.Messages))
	for i, m := range s.Messages {
		m.Text = String(m.Text, rep)
		m.Reasoning = String(m.Reasoning, rep)
		calls := make([]model.ToolCall, len(m.ToolCalls))
		for j, tc := range m.ToolCalls {
			tc.Input = String(tc.Input, rep)
			tc.Output = String(tc.Output, rep)
			calls[j] = tc
		}
		if m.ToolCalls == nil {
			calls = nil
		}
		m.ToolCalls = calls
		c.Messages[i] = m
	}
	return &c
}
