package synced

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/agenttrail/internal/model"
)

func TestFileName(t *testing.T) {
	tests := []struct {
		agent model.Agent
		id    string
		want  string // "" means hashed
	}{
		{model.ClaudeCode, "7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01", filepath.Join("claude-code", "7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01"+Suffix)},
		{model.Codex, "019a4c2e-7b1d", filepath.Join("codex", "019a4c2e-7b1d"+Suffix)},
		{model.Codex, "../../etc/passwd", ""},
		{model.Codex, `..\..\x`, ""},
		{model.Codex, ".hidden", ""},
		{model.Codex, "", ""},
		{model.Codex, strings.Repeat("a", 200), ""},
		{model.Codex, "a:b", ""},
	}
	for _, tt := range tests {
		got := FileName(tt.agent, tt.id)
		if tt.want != "" && got != tt.want {
			t.Errorf("FileName(%q) = %q, want %q", tt.id, got, tt.want)
		}
		if tt.want == "" && !strings.HasPrefix(got, filepath.Join("codex", "h-")) {
			t.Errorf("FileName(%q) = %q, want a hashed name", tt.id, got)
		}
		if filepath.Dir(filepath.Dir(got)) != "." {
			t.Errorf("FileName(%q) = %q is more than one dir deep", tt.id, got)
		}
	}
	if got := FileName("../x", "id"); got != filepath.Join("unknown", "id"+Suffix) {
		t.Errorf("bad agent: %q", got)
	}
}

func TestDiscoverParse(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "0123456789abcdef", "codex", "s1"+Suffix)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(`{"id":"s1","agent":"codex","title":"hi","messages":[{"role":"user","text":"hello"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "pulled.json"), []byte(`{}`), 0o600)
	files, err := Source{}.Discover(dir)
	if err != nil || len(files) != 1 || files[0] != p {
		t.Fatalf("Discover = %v, %v", files, err)
	}
	s, _, err := Source{}.Parse(p)
	if err != nil || s.ID != "s1" || s.Agent != model.Codex || s.Path != p || len(s.Messages) != 1 {
		t.Fatalf("Parse = %+v, %v", s, err)
	}
	if !Owns(p) || Owns("x.jsonl") {
		t.Error("Owns")
	}
}
