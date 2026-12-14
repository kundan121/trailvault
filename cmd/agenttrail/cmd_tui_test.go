package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/agenttrail/internal/model"
)

func TestExportToDir(t *testing.T) {
	dir := t.TempDir()
	tok := "ghp_" + strings.Repeat("Z9", 18)
	s := &model.Session{ID: "parent/agent-1", Title: "t", Messages: []model.Message{{Role: model.User, Text: "token " + tok}}}
	msg, err := exportToDir(s, dir)
	if err != nil {
		t.Fatal(err)
	}
	if msg != "exported agenttrail-parent-agent-1.md (redacted 1 secrets)" {
		t.Errorf("msg %q", msg)
	}
	b, err := os.ReadFile(filepath.Join(dir, "agenttrail-parent-agent-1.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), tok) || !strings.Contains(string(b), "[REDACTED:github-token]") {
		t.Error("export not redacted")
	}
	if _, err := exportToDir(s, dir); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second export should refuse to overwrite, got %v", err)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"019a4c2e-7b1d":         "019a4c2e-7b1d",
		`a/b\c:d*e`:             "a-b-c-d-e",
		"..":                    "session",
		strings.Repeat("x", 99): strings.Repeat("x", 80),
	} {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTUINeedsTerminal(t *testing.T) {
	code, _, stderr := runCmd(t, "tui", "--no-index")
	if code != 1 || !strings.Contains(stderr, "needs a terminal") {
		t.Errorf("code %d, stderr %q", code, stderr)
	}
}
