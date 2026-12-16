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
// whole "NAME=value" line counts as a literal. A secret in a URL path is
// only caught for Slack and Discord webhooks, and a password that looks
// exactly like a shell variable ($NAME) is not caught.
//
// More gaps in "name = value" matching: a letters-only value with colons
// ("api_key: abc:defghijk") reads as an identifier, like group:password:GID
// lines, and is skipped. A bare number ("pin: 12345678") counts only in
// quotes or on a .env line. In a quoted value, only the part up to the first
// punctuation is replaced ("Sup3rS3cret;x9" keeps ";x9").
//
// A last-resort high-entropy rule catches long random-looking tokens with
// no known prefix (32+ characters mixing upper case, lower case and
// digits). Hex strings, paths, hash-prefixed values and word-like
// identifiers are skipped, so it misses some real tokens.
// internal/redact/corpus_test.go measures what all this catches and how
// often it fires on ordinary text.
package redact

import (
	"math"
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
	{Name: "npm-token", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{Name: "huggingface-token", re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}\b`)},
	{Name: "pypi-token", re: regexp.MustCompile(`\bpypi-AgE[A-Za-z0-9_-]{50,}`)},
	{Name: "sendgrid-key", re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}`)},
	{Name: "digitalocean-token", re: regexp.MustCompile(`\bdo[por]_v1_[a-f0-9]{64}\b`)},
	// Webhook URLs carry their secret in the path; the host stays readable.
	{Name: "slack-webhook", re: regexp.MustCompile(`https://hooks\.slack\.com/(?:services|workflows|triggers)/([A-Za-z0-9/_-]{20,})`), group: 1},
	{Name: "discord-webhook", re: regexp.MustCompile(`https://(?:ptb\.|canary\.)?discord(?:app)?\.com/api/webhooks/([0-9]+/[A-Za-z0-9_-]{30,})`), group: 1},
	{Name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{Name: "url-password", re: regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s:/@]+:([^\s@/]{3,})@`), group: 1},
	{Name: "bearer-token", re: regexp.MustCompile(`(?i)\bauthorization:\s*bearer\s+([A-Za-z0-9._~+/=-]{16,})`), group: 1},
	// name = "value" for names that say they hold a secret. The value must
	// look like a credential (no spaces, 8+ chars) to keep false positives
	// on prose and code down.
	{Name: "secret-assignment", re: regexp.MustCompile(`(?i)\b[A-Z0-9_.-]*(?:password|passwd|secret|api_?key|access_?token|auth_?token|private_?key|client_?secret)[A-Z0-9_]*["']?\s*[:=]\s*["']?([^\s"'` + "`" + `,;(){}\[\]]{8,})`), group: 1, keep: looksLikeValue},
	// Last resort for tokens with no known prefix: a long run of letters
	// and digits that mixes cases and digits and looks random. Hex (hashes,
	// UUIDs, digests) and known hash prefixes (sha512-, h1:) are skipped.
	{Name: "high-entropy", re: regexp.MustCompile(`[A-Za-z0-9+/_-]{32,}={0,2}`), keep: looksRandom},
}

// hashPrefix ends text that is followed by a hash or checksum rather than a
// secret: npm integrity (sha512-), go.sum (h1:), data URIs (base64,).
var hashPrefix = regexp.MustCompile(`(?i)(?:sha(?:1|256|384|512)[-:]|h1:|base64,|integrity[":= ]+)$`)

// looksRandom decides whether a long token from the high-entropy rule is
// likely a credential.
func looksRandom(prev, val, next string) bool {
	// Whole tokens only: not part of a longer word or path segment.
	if prev != "" {
		if c := prev[len(prev)-1]; isTokenByte(c) || c == '.' {
			return false
		}
	}
	if next != "" {
		// A '.' continues the token (a.b.c) only if more token text follows;
		// "my key is <token>." ends a sentence.
		if c := next[0]; isTokenByte(c) || c == '.' && len(next) > 1 && isTokenByte(next[1]) {
			return false
		}
	}
	// The pattern is anchored at the end, so only the tail matters. Matching
	// all of prev made redaction quadratic on large tool output.
	if hashPrefix.MatchString(prev[max(0, len(prev)-40):]) {
		return false
	}
	// Paths (src/a/b, /usr/lib) and identifiers like FOO__BAR. Base64 has a
	// '/' about once in 64 characters, so one or two are allowed.
	if strings.HasPrefix(val, "/") || strings.Count(val, "/") > 2 || strings.Contains(val, "__") {
		return false
	}
	var upper, lower, digit, hex, vowels, changes int
	prevClass := byte(0)
	for i := 0; i < len(val); i++ {
		c := val[i]
		class := byte('o')
		switch {
		case c >= 'A' && c <= 'Z':
			upper++
			class = 'u'
		case c >= 'a' && c <= 'z':
			lower++
			class = 'l'
		case c >= '0' && c <= '9':
			digit++
			class = 'd'
		}
		if i > 0 && class != prevClass {
			changes++
		}
		prevClass = class
		if strings.IndexByte("aeiouAEIOU", c) >= 0 {
			vowels++
		}
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' || c == '-' {
			hex++
		}
	}
	if hex == len(val) {
		return false // hashes, UUIDs, digests
	}
	if upper == 0 || lower == 0 || digit == 0 {
		return false // words, CONSTANT_NAMES, lowercase-slugs
	}
	// Identifiers such as OpARM64LoweredAtomicExchange64Variant are made of
	// words: lots of vowels (about 40% of letters, against about 19% in
	// random base62) and long runs of one character class (random text
	// changes class about 62% of the time). Reject when both say "words".
	vowelShare := float64(vowels) / float64(upper+lower)
	changeShare := float64(changes) / float64(len(val)-1)
	if changeShare < 0.4 || vowelShare >= 0.3 && changeShare < 0.5 {
		return false
	}
	// Generated names join words with _ or - (rewriteValuePPC64_OpPPC64SLDconst).
	// Keep a token with separators only if one piece is long on its own.
	if strings.ContainsAny(val, "_-") {
		longest := 0
		for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == '_' || r == '-' }) {
			longest = max(longest, len(part))
		}
		if longest < 24 {
			return false
		}
	}
	// Alphabets and counters (abcdefgh..., 0123456789) aren't random.
	ascending := 0
	for i := 1; i < len(val); i++ {
		if val[i] == val[i-1]+1 {
			ascending++
		}
	}
	if float64(ascending)/float64(len(val)-1) > 0.3 {
		return false
	}
	return entropy(val) >= 3.5
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isTokenByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("+/_-", c) >= 0
}

// entropy is the Shannon entropy of s in bits per byte.
func entropy(s string) float64 {
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	h := 0.0
	for _, c := range counts {
		if c > 0 {
			p := float64(c) / n
			h -= p * math.Log2(p)
		}
	}
	return h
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
	// hexConst is a hex constant (SECRETMEM_MAGIC = 0x5345434d).
	hexConst = regexp.MustCompile(`^0[xX][0-9a-fA-F_]+$`)
	// decimal is a plain number; only taken as a secret in quotes or on a
	// .env line.
	decimal = regexp.MustCompile(`^[0-9][0-9_.]*$`)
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
	if envRef.MatchString(val) || urlValue.MatchString(val) || hexConst.MatchString(val) || strings.HasPrefix(val, `\`) {
		return false
	}
	for _, q := range []string{`"`, "'"} {
		if strings.HasSuffix(prev, q) {
			// A quoted literal, unless a space follows: "extended master
			// secret" is a phrase, not a password. Other characters
			// ("Sup3rS3cret;x9") are part of the secret.
			return next == "" || !isSpace(next[0])
		}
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
	if decimal.MatchString(val) {
		return false
	}
	ident, digit := true, false
	for _, r := range val {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r == '_' || r == '.' || r == ':' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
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
	// A title cut from the first prompt can end in a stub of a secret that
	// is too short for any rule to match ("uses ghp_i6KNP…"). Such a title is
	// made again below from the redacted prompt instead.
	first := firstPrompt(s.Messages)
	derived := first >= 0 && s.Title == model.TitleFrom(s.Messages[first].Text)
	if !derived {
		c.Title = String(s.Title, rep)
	}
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
	if derived {
		c.Title = model.TitleFrom(c.Messages[first].Text)
	}
	return &c
}

// firstPrompt is the index of the message model.Session.Finish takes the
// title from, or -1.
func firstPrompt(msgs []model.Message) int {
	for i, m := range msgs {
		if m.Role == model.User && strings.TrimSpace(m.Text) != "" {
			return i
		}
	}
	return -1
}
