package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/agenttrail/internal/fixtures"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources/sourcetest"
)

func TestGolden(t *testing.T) {
	got := sourcetest.Golden(t, Source{}, fixtures.CodexHome())

	cur := got["rollout-2026-11-03T09-14-22-019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11"]
	s := cur.Session
	if s.ID != "019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11" || s.Model != "gpt-5-codex" || s.CLIVersion != "0.58.0" || s.GitBranch != "main" {
		t.Errorf("meta: id %q model %q cli %q branch %q", s.ID, s.Model, s.CLIVersion, s.GitBranch)
	}
	if !strings.HasPrefix(s.Title, "The rate limiter lets only one request") {
		t.Errorf("title %q", s.Title)
	}
	// event_msg duplicates must not create extra messages.
	var users int
	for _, m := range s.Messages {
		if m.Role == model.User {
			users++
		}
	}
	if users != 2 {
		t.Errorf("%d user messages, want 2 (event_msg duplicates must be ignored)", users)
	}
	if s.Messages[0].Role != model.Context {
		t.Errorf("environment_context should be a context message, got %q", s.Messages[0].Role)
	}
	calls := s.ToolCalls()
	// The third call is on the truncated last line, so it is lost.
	if len(calls) != 2 {
		t.Fatalf("%d tool calls, want 2", len(calls))
	}
	if calls[0].Output != "internal/limit/limit.go:21:\tburst: 1, // TODO read from config\n" {
		t.Errorf("shell output not unwrapped: %q", calls[0].Output)
	}
	if len(s.Files) != 1 || s.Files[0] != "internal/limit/limit.go" {
		t.Errorf("files %v", s.Files)
	}
	if len(cur.Warnings) != 1 {
		t.Errorf("want 1 warning for the truncated last line, got %v", cur.Warnings)
	}

	old := got["rollout-2025-05-07T17-24-21-5973b6c0-94b8-487b-a530-2aeb6098ae0e"].Session
	if old.ID != "5973b6c0-94b8-487b-a530-2aeb6098ae0e" || len(old.Messages) != 2 {
		t.Errorf("legacy: id %q, %d messages", old.ID, len(old.Messages))
	}
	if old.Messages[1].Reasoning == "" || len(old.Messages[1].ToolCalls) != 1 {
		t.Errorf("legacy assistant turn: %+v", old.Messages[1])
	}
}

func TestDecodeOutput(t *testing.T) {
	enc := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	tests := []struct {
		name    string
		raw     json.RawMessage
		want    string
		wantErr bool
	}{
		{"wrapped ok", enc(`{"output":"hi","metadata":{"exit_code":0}}`), "hi", false},
		{"wrapped fail", enc(`{"output":"boom","metadata":{"exit_code":2}}`), "boom", true},
		{"plain string", enc("just text"), "just text", false},
		{"content list", json.RawMessage(`[{"type":"input_text","text":"a"},{"type":"input_text","text":"b"}]`), "a\nb", false},
	}
	for _, tt := range tests {
		got, isErr := decodeOutput(tt.raw)
		if got != tt.want || isErr != tt.wantErr {
			t.Errorf("%s: got %q,%v want %q,%v", tt.name, got, isErr, tt.want, tt.wantErr)
		}
	}
}

func TestPatchFiles(t *testing.T) {
	p := "*** Begin Patch\n*** Add File: a.go\n+x\n*** Update File: b.go\n*** Move to: c.go\n*** Delete File: d.go\n*** End Patch"
	got := strings.Join(patchFiles(p), ",")
	if got != "a.go,b.go,c.go,d.go" {
		t.Errorf("got %s", got)
	}
}

func TestIDFromName(t *testing.T) {
	if got := idFromName("rollout-2026-11-03T09-14-22-019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11.jsonl"); got != "019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11" {
		t.Errorf("got %q", got)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	files, err := Source{}.Discover(filepath.Join(t.TempDir(), "none"))
	if err != nil || len(files) != 0 {
		t.Fatalf("files %v err %v", files, err)
	}
}
