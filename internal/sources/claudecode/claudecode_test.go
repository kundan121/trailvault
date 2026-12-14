package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/agenttrail/internal/fixtures"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources/sourcetest"
)

func TestGolden(t *testing.T) {
	got := sourcetest.Golden(t, Source{}, fixtures.ClaudeHome())

	// A few checks spelled out, so a wrong -update can't hide a regression.
	auth := got["7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01"].Session
	if auth.Title != "Fix JWT expiry check in auth middleware" {
		t.Errorf("title from summary line: %q", auth.Title)
	}
	if auth.Project != "acme-api" || auth.Model != "claude-sonnet-4-5-20250929" {
		t.Errorf("project %q model %q", auth.Project, auth.Model)
	}
	// Thinking and text+tool_use chunks share message.id and become one message.
	if n := len(auth.Messages); n != 5 {
		t.Errorf("auth session has %d messages, want 5", n)
	}
	calls := auth.ToolCalls()
	if len(calls) != 2 || calls[0].Name != "Read" || !strings.Contains(calls[0].Output, "tokenTTL") {
		t.Errorf("tool calls %+v", calls)
	}
	if len(auth.Files) != 1 || auth.Files[0] != "/home/dev/acme-api/middleware/auth.go" {
		t.Errorf("files %v", auth.Files)
	}

	win := got["b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02"].Session
	if win.Project != "acme-web" || win.Messages[0].Role != model.Context {
		t.Errorf("project %q first role %q", win.Project, win.Messages[0].Role)
	}
	if win.Title != "npm test fails on Windows with a path error in the snapshot tests. Have a look?" {
		t.Errorf("title from first real prompt: %q", win.Title)
	}
	// Caveat (isMeta), the /model echo and its stdout (no isMeta) are all
	// context, not prompts.
	for i := 0; i < 3; i++ {
		if r := win.Messages[i].Role; r != model.Context {
			t.Errorf("message %d role %q, want context: %q", i, r, win.Messages[i].Text)
		}
	}
	if c := win.ToolCalls()[0]; !c.IsError {
		t.Errorf("failed Bash call should be an error: %+v", c)
	}

	agent := got["agent-3f2a9c1d"].Session
	if agent.ParentID != "b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02" || agent.ID != "b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02/agent-3f2a9c1d" {
		t.Errorf("sub-agent id %q parent %q", agent.ID, agent.ParentID)
	}

	broken := got["e4f5a6b7-8c9d-4e0f-a1b2-c3d4e5f6a703"]
	if n := len(broken.Warnings); n != 2 {
		t.Errorf("broken file: %d warnings, want 2: %v", n, broken.Warnings)
	}
	// The line with a malformed timestamp is kept, with a zero time.
	if n := len(broken.Session.Messages); n != 4 {
		t.Fatalf("broken file: %d messages, want 4", n)
	}
	if m := broken.Session.Messages[2]; !m.Time.IsZero() || m.Text != "Also keep the old name as a deprecated alias." {
		t.Errorf("bad-timestamp message: %+v", m)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	files, err := Source{}.Discover(filepath.Join(t.TempDir(), "none"))
	if err != nil || len(files) != 0 {
		t.Fatalf("files %v err %v", files, err)
	}
}

func TestParseMissingFile(t *testing.T) {
	if _, _, err := (Source{}).Parse(filepath.Join(t.TempDir(), "x.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("want not-exist error, got %v", err)
	}
}

func TestDefaultRootEnv(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/claude-x")
	if got, _ := (Source{}).DefaultRoot(); got != "/tmp/claude-x" {
		t.Errorf("got %q", got)
	}
}
