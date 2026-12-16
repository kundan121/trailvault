package filter

import (
	"testing"
	"time"

	"github.com/kundan121/trailvault/internal/model"
)

func TestSince(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"":    {},
		"24h": now.Add(-24 * time.Hour),
		"7d":  now.AddDate(0, 0, -7),
		"2w":  now.AddDate(0, 0, -14),
		"30m": now.Add(-30 * time.Minute),
	} {
		if got, err := Since(in, now); err != nil || !got.Equal(want) {
			t.Errorf("Since(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, err := Since("2026-11-01", now); err != nil || got.Format("2006-01-02") != "2026-11-01" {
		t.Errorf("date: %v %v", got, err)
	}
	for _, bad := range []string{"soon", "-3d", "7x", "d"} {
		if _, err := Since(bad, now); err == nil {
			t.Errorf("Since(%q) should fail", bad)
		}
	}
}

func TestAgent(t *testing.T) {
	for in, want := range map[string]model.Agent{"": "", "Claude": model.ClaudeCode, "cc": model.ClaudeCode, "codex": model.Codex} {
		if got, err := Agent(in); err != nil || got != want {
			t.Errorf("Agent(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := Agent("gemini"); err == nil {
		t.Error("gemini should fail")
	}
}

func TestParse(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	q, err := Parse(`  auth bug agent:codex project:acme since:7d "a:b" http://x  `, now)
	if err != nil {
		t.Fatal(err)
	}
	if q.Text != `auth bug "a:b" http://x` || q.Agent != model.Codex || q.Project != "acme" || !q.Since.Equal(now.AddDate(0, 0, -7)) {
		t.Errorf("got %+v", q)
	}
	q, err = Parse("retry agent:gemini since:soon", now)
	if err == nil {
		t.Error("want an error for bad tokens")
	}
	if q.Text != "retry" || q.Agent != "" || !q.Since.IsZero() {
		t.Errorf("bad tokens should be dropped, got %+v", q)
	}
	if q, _ := Parse("agent: x", now); q.Text != "agent: x" {
		t.Errorf("empty value should stay text, got %q", q.Text)
	}
}
