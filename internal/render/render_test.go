package render

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kundan121/agenttrail/internal/fixtures"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources"
	"github.com/kundan121/agenttrail/internal/sources/claudecode"
	"github.com/kundan121/agenttrail/internal/sources/codex"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if got != string(want) {
		t.Errorf("%s differs (run go test -update and review the diff)\ngot:\n%s", name, got)
	}
}

// TestMarkdownGolden renders every fixture with the default options.
func TestMarkdownGolden(t *testing.T) {
	roots := []struct {
		src  sources.Source
		root string
	}{{claudecode.Source{}, fixtures.ClaudeHome()}, {codex.Source{}, fixtures.CodexHome()}}
	n := 0
	for _, r := range roots {
		files, err := r.src.Discover(r.root)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			s, _, err := r.src.Parse(f)
			if err != nil {
				t.Fatal(err)
			}
			name := strings.TrimSuffix(filepath.Base(f), ".jsonl") + ".md"
			golden(t, name, Markdown(s, DefaultOptions))
			n++
		}
	}
	if n != 7 {
		t.Errorf("rendered %d fixtures, want 7", n)
	}
}

func sample() *model.Session {
	at := time.Date(2026, 11, 2, 10, 15, 0, 0, time.UTC)
	return &model.Session{
		ID: "abc", Agent: model.ClaudeCode, Title: "Fix\nthe bug", Project: "proj", CWD: "/p",
		Started: at, Ended: at.Add(time.Minute),
		Messages: []model.Message{
			{Role: model.Context, Time: at, Text: "<command-name>/clear</command-name>"},
			{Role: model.User, Time: at, Text: "look at ```this``` please"},
			{Role: model.Assistant, Time: at, Reasoning: "hmm", Text: "done", ToolCalls: []model.ToolCall{
				{Name: "Bash", Input: `{"command":"seq 30"}`, Output: strings.Repeat("line\n", 30), IsError: true},
			}},
		},
	}
}

func TestMarkdownOptions(t *testing.T) {
	s := sample()
	def := Markdown(s, DefaultOptions)
	for _, want := range []string{"# Fix the bug\n", "## User · 10:15", "<summary>Thinking</summary>", "**Tool: Bash** (failed)", "```json\n{\"command\":\"seq 30\"}\n```", "_10 more lines not shown._"} {
		if !strings.Contains(def, want) {
			t.Errorf("default output missing %q:\n%s", want, def)
		}
	}
	if strings.Contains(def, "/clear") {
		t.Error("context message shown by default")
	}
	all := Markdown(s, Options{Context: true, ToolLines: -1})
	if !strings.Contains(all, "## Context") || strings.Contains(all, "more lines") || strings.Contains(all, "Thinking") {
		t.Errorf("options not applied:\n%s", all)
	}
	none := Markdown(s, Options{ToolLines: 0})
	if strings.Contains(none, "Output:") {
		t.Error("ToolLines 0 should hide output")
	}
}

func TestReasoningCannotCloseDetails(t *testing.T) {
	s := &model.Session{ID: "x", Messages: []model.Message{{
		Role: model.Assistant, Reasoning: "maybe add </details> or </DETAILS> here", Text: "done",
	}}}
	got := Markdown(s, DefaultOptions)
	if n := strings.Count(strings.ToLower(got), "</details>"); n != 1 {
		t.Errorf("%d closing tags, want 1:\n%s", n, got)
	}
}

func TestFenceOutlastsContent(t *testing.T) {
	got := fence("a ```` b", "")
	if !strings.HasPrefix(got, "`````\n") || !strings.HasSuffix(got, "\n`````") {
		t.Errorf("got %q", got)
	}
	if fence("plain", "go") != "```go\nplain\n```" {
		t.Errorf("got %q", fence("plain", "go"))
	}
}

func TestText(t *testing.T) {
	out := Text(sample(), DefaultOptions)
	for _, want := range []string{"Fix the bug\n", "claude-code · proj · 2026-11-02 10:15 UTC", "── USER 10:15", "▸ Bash (failed)", "    │ line", "… 10 more lines"} {
		if !strings.Contains(out, want) {
			t.Errorf("text missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "**Tool") || strings.Contains(out, "## ") || strings.Contains(out, "<details>") {
		t.Error("text output has Markdown syntax")
	}
}
