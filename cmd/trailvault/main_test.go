package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
)

func runCmd(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestRun(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		code     int
		stdout   string
		stderrIn string
	}{
		{"no args", nil, 2, "", "Usage:"},
		{"version", []string{"version"}, 0, "trailvault dev\n", ""},
		{"help", []string{"--help"}, 0, "Usage:", ""},
		{"unknown", []string{"nope"}, 2, "", `unknown command "nope"`},
		{"search help", []string{"search", "-h"}, 0, "", "full-text search"},
		{"bad flag", []string{"index", "--nope"}, 2, "", "flag provided but not defined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out, errs := runCmd(t, tt.args...)
			if code != tt.code {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, tt.code, errs)
			}
			if tt.stdout != "" && !strings.Contains(out, tt.stdout) {
				t.Errorf("stdout = %q, want it to contain %q", out, tt.stdout)
			}
			if tt.stderrIn != "" && !strings.Contains(errs, tt.stderrIn) {
				t.Errorf("stderr = %q, want it to contain %q", errs, tt.stderrIn)
			}
		})
	}
}

func TestIndexAndSearch(t *testing.T) {
	db := filepath.Join(t.TempDir(), "index.db")
	dirs := []string{"--db", db, "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome()}

	// Empty index gives a hint, not a crash.
	code, _, errs := runCmd(t, "search", "--db", db, "anything")
	if code != 1 || !strings.Contains(errs, "Run \"trailvault index\" first") {
		t.Fatalf("empty index: code %d stderr %q", code, errs)
	}

	code, out, errs := runCmd(t, append([]string{"index"}, dirs...)...)
	if code != 0 {
		t.Fatalf("index failed: %d %s", code, errs)
	}
	if !strings.Contains(out, "7 sessions in the index (claude-code 4, codex 3)") || !strings.Contains(out, "skipped 3 unreadable lines") {
		t.Errorf("index output:\n%s", out)
	}
	code, out, _ = runCmd(t, append([]string{"index", "-v", "--json"}, dirs...)...)
	if code != 0 {
		t.Fatal("second index failed")
	}
	var res struct {
		Sessions int `json:"sessions"`
		Update   struct {
			Unchanged int `json:"unchanged"`
		} `json:"update"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Sessions != 7 || res.Update.Unchanged != 7 {
		t.Errorf("index --json: %v %s", err, out)
	}

	// Flags after the words, as in the docs.
	code, out, errs = runCmd(t, "search", "rate", "limiter", "--agent", "codex", "--db", db, "--json")
	if code != 0 {
		t.Fatalf("search: %d %s", code, errs)
	}
	var hits []index.Hit
	if err := json.Unmarshal([]byte(out), &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != "019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11" {
		t.Fatalf("hits %+v", hits)
	}
	if strings.ContainsAny(hits[0].Snippet, index.SnippetStart+index.SnippetEnd) {
		t.Errorf("JSON snippet still has markers: %q", hits[0].Snippet)
	}

	code, out, _ = runCmd(t, "search", "--db", db, "tokenTTL")
	if code != 0 || !strings.Contains(out, "Fix JWT expiry check in auth middleware") || !strings.Contains(out, "claude-code · acme-api") {
		t.Errorf("text output:\n%s", out)
	}
	if strings.Contains(out, "\x1b[") || strings.ContainsAny(out, index.SnippetStart) {
		t.Errorf("no colour or markers expected when not a terminal:\n%q", out)
	}

	code, _, errs = runCmd(t, "search", "--db", db, "nothingmatchesthis")
	if code != 1 || !strings.Contains(errs, "No matches.") {
		t.Errorf("no match: %d %q", code, errs)
	}
	code, _, errs = runCmd(t, "search", "--db", db, "--agent", "gemini", "x")
	if code != 1 || !strings.Contains(errs, "unknown agent") {
		t.Errorf("bad agent: %d %q", code, errs)
	}
	code, _, errs = runCmd(t, "search", "--db", db, "--since", "yesterday", "x")
	if code != 1 || !strings.Contains(errs, "bad --since") {
		t.Errorf("bad since: %d %q", code, errs)
	}
	code, out, _ = runCmd(t, "search", "--db", db, "--json", "--", "--zzzflagword")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Errorf("-- should make --zzzflagword a search word: %d %q", code, out)
	}
}

func TestParseInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a := fs.String("agent", "", "")
	j := fs.Bool("json", false, "")
	pos, err := parseInterspersed(fs, []string{"auth", "--agent", "codex", "bug", "--json", "--", "-x"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pos, "|") != "auth|bug|-x" || *a != "codex" || !*j {
		t.Errorf("pos %q agent %q json %v", pos, *a, *j)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"":    {},
		"7d":  now.AddDate(0, 0, -7),
		"2w":  now.AddDate(0, 0, -14),
		"36h": now.Add(-36 * time.Hour),
		"90m": now.Add(-90 * time.Minute),
	} {
		got, err := parseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("parseSince(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	got, err := parseSince("2026-11-01", now)
	if err != nil || got.Format("2006-01-02") != "2026-11-01" {
		t.Errorf("date: %v %v", got, err)
	}
	for _, bad := range []string{"yesterday", "-3d", "d", "7x"} {
		if _, err := parseSince(bad, now); err == nil {
			t.Errorf("parseSince(%q) should fail", bad)
		}
	}
}

func TestParseAgent(t *testing.T) {
	for _, in := range []string{"claude", "Claude-Code", "cc", "codex", ""} {
		if _, err := parseAgent(in); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
	if _, err := parseAgent("gemini"); err == nil {
		t.Error("gemini should be unknown for now")
	}
}

func TestShowAndExport(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "index.db")
	// A copy of the Claude fixtures plus one session holding a fake token,
	// built at run time so no secret-shaped string is in the repo.
	claude := filepath.Join(dir, "claude")
	proj := filepath.Join(claude, "projects", "-home-dev-secret")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	token := "gh" + "p_" + strings.Repeat("Q1w2", 9)
	line := `{"type":"user","sessionId":"5ec7e700-0000-4000-8000-000000000001","cwd":"/home/dev/secret","uuid":"u1","timestamp":"2026-11-05T10:00:00Z","message":{"role":"user","content":"push with ` + token + `"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, "5ec7e700-0000-4000-8000-000000000001.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runCmd(t, "index", "--db", db, "--claude-dir", claude, "--codex-dir", fixtures.CodexHome()); code != 0 {
		t.Fatalf("index: %s", errs)
	}

	code, out, errs := runCmd(t, "show", "--db", db, "019a4c2e")
	if code != 0 || !strings.Contains(out, "The rate limiter lets only one request") || !strings.Contains(out, "▸ shell") {
		t.Fatalf("show by prefix: %d %s\n%s", code, errs, out)
	}
	code, out, _ = runCmd(t, "show", "--db", db, "--json", "019a4c2e")
	var s model.Session
	if code != 0 || json.Unmarshal([]byte(out), &s) != nil || s.Model != "gpt-5-codex" {
		t.Errorf("show --json: %d %q", code, s.Model)
	}
	if code, _, errs = runCmd(t, "show", "--db", db, "019a"); code != 1 || !strings.Contains(errs, "matches 2 sessions") {
		t.Errorf("ambiguous prefix: %d %q", code, errs)
	}
	if code, _, errs = runCmd(t, "show", "--db", db, "nope"); code != 1 || !strings.Contains(errs, "no session matches") {
		t.Errorf("unknown id: %d %q", code, errs)
	}
	if code, _, _ = runCmd(t, "show", "--db", db); code != 2 {
		t.Errorf("show without id: %d", code)
	}

	// Export redacts by default and says so.
	code, out, errs = runCmd(t, "export", "--db", db, "5ec7e700")
	if code != 0 || strings.Contains(out, token) || !strings.Contains(out, "[REDACTED:github-token]") {
		t.Fatalf("export did not redact: %d\n%s", code, out)
	}
	// Once: the title made from the prompt is made again from the redacted
	// prompt, so the same token isn't counted twice.
	if !strings.Contains(errs, "redacted 1 secrets (github-token 1)") {
		t.Errorf("no redaction report: %q", errs)
	}
	code, out, errs = runCmd(t, "export", "--db", db, "--no-redact", "5ec7e700")
	if code != 0 || !strings.Contains(out, token) || !strings.Contains(errs, "redaction is off") {
		t.Errorf("--no-redact: %d %q", code, errs)
	}
	code, out, errs = runCmd(t, "show", "--db", db, "--redact", "5ec7e700")
	if code != 0 || strings.Contains(out, token) || !strings.Contains(errs, "redacted 1 secrets") {
		t.Errorf("show --redact: %d %q", code, errs)
	}

	// -o refuses to overwrite without --force.
	md := filepath.Join(dir, "out.md")
	if code, _, errs = runCmd(t, "export", "--db", db, "-o", md, "019a4c2e-7b1d"); code != 0 {
		t.Fatalf("export -o: %s", errs)
	}
	data, err := os.ReadFile(md)
	if err != nil || !strings.HasPrefix(string(data), "# The rate limiter") {
		t.Fatalf("export file: %v %q", err, data)
	}
	if code, _, errs = runCmd(t, "export", "--db", db, "-o", md, "019a4c2e-7b1d"); code != 1 || !strings.Contains(errs, "use --force") {
		t.Errorf("overwrite without --force: %d %q", code, errs)
	}
	if code, _, _ = runCmd(t, "export", "--db", db, "-o", md, "--force", "5ec7e700"); code != 0 {
		t.Error("--force failed")
	}
	if data, _ := os.ReadFile(md); strings.Contains(string(data), token) {
		t.Error("forced export leaked the token")
	}
}

func TestResolveVersion(t *testing.T) {
	mod := func(v string) *debug.BuildInfo { return &debug.BuildInfo{Main: debug.Module{Version: v}} }
	tests := []struct {
		ldflag string
		info   *debug.BuildInfo
		ok     bool
		want   string
	}{
		{"0.1.0", mod("v9.9.9"), true, "0.1.0"}, // release build: -ldflags wins
		{"dev", mod("v0.1.0"), true, "0.1.0"},   // go install ...@v0.1.0
		{"dev", mod("(devel)"), true, "dev"},    // go build in a checkout
		{"dev", mod(""), true, "dev"},
		{"dev", nil, false, "dev"},
	}
	for _, tt := range tests {
		if got := resolveVersion(tt.ldflag, tt.info, tt.ok); got != tt.want {
			t.Errorf("resolveVersion(%q, %v, %v) = %q, want %q", tt.ldflag, tt.info, tt.ok, got, tt.want)
		}
	}
}
