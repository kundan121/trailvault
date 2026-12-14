package fixtures

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// badLines lists fixtures that are broken on purpose, with the number of
// lines in each that are not valid JSON. Every other fixture must be clean.
var badLines = map[string]int{
	"claude/projects/-home-dev-acme-api/e4f5a6b7-8c9d-4e0f-a1b2-c3d4e5f6a703.jsonl":                    2, // a non-JSON line and a truncated last line
	"codex/sessions/2026/11/03/rollout-2026-11-03T09-14-22-019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11.jsonl": 1, // truncated last line
}

func jsonlFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(Root(), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".jsonl") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no fixtures found")
	}
	return files
}

func rel(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.Rel(Root(), path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(r)
}

// lines returns the non-blank lines of a file. Lines can be long, so it
// raises the scanner limit.
func lines(t *testing.T, path string) [][]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		out = append(out, append([]byte(nil), sc.Bytes()...))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFixturesParse(t *testing.T) {
	for _, path := range jsonlFiles(t) {
		name := rel(t, path)
		t.Run(name, func(t *testing.T) {
			bad := 0
			for _, l := range lines(t, path) {
				if !json.Valid(l) {
					bad++
				}
			}
			if want := badLines[name]; bad != want {
				t.Errorf("%d invalid lines, want %d", bad, want)
			}
		})
	}
}

// claudeSlug is how Claude Code names a project directory: every character
// that is not an ASCII letter or digit becomes '-'. It works per rune.
// Claude Code is JavaScript, so a character outside the Basic Multilingual
// Plane probably becomes two dashes there (one per UTF-16 unit). No fixture
// has one, and the readers take the real path from cwd, not the dir name.
func claudeSlug(cwd string) string {
	r := []rune(cwd)
	for i, c := range r {
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum {
			r[i] = '-'
		}
	}
	return string(r)
}

func TestClaudeLayout(t *testing.T) {
	for _, path := range jsonlFiles(t) {
		name := rel(t, path)
		if !strings.HasPrefix(name, "claude/projects/") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			dir := filepath.Base(filepath.Dir(path))
			base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
			withCWD := 0
			for _, l := range lines(t, path) {
				var rec struct {
					CWD       string `json:"cwd"`
					SessionID string `json:"sessionId"`
					Sidechain bool   `json:"isSidechain"`
					AgentID   string `json:"agentId"`
				}
				if json.Unmarshal(l, &rec) != nil || rec.CWD == "" {
					continue
				}
				withCWD++
				if strings.HasPrefix(base, "agent-") && rec.AgentID != strings.TrimPrefix(base, "agent-") {
					t.Errorf("agentId %q does not match file name %q", rec.AgentID, base)
				}
				if got := claudeSlug(rec.CWD); got != dir {
					t.Errorf("cwd %q gives dir %q, file is in %q", rec.CWD, got, dir)
				}
				if strings.HasPrefix(base, "agent-") {
					if !rec.Sidechain {
						t.Errorf("agent file has a non-sidechain line")
					}
				} else if rec.SessionID != base {
					t.Errorf("sessionId %q does not match file name %q", rec.SessionID, base)
				}
			}
			if withCWD == 0 {
				t.Errorf("no line with a cwd, so the layout can't be checked")
			}
		})
	}
}

var codexName = regexp.MustCompile(`^rollout-(\d{4})-(\d{2})-(\d{2})T\d{2}-\d{2}-\d{2}-([0-9a-f-]{36})\.jsonl$`)

func TestCodexLayout(t *testing.T) {
	for _, path := range jsonlFiles(t) {
		name := rel(t, path)
		if !strings.HasPrefix(name, "codex/sessions/") {
			continue
		}
		t.Run(name, func(t *testing.T) {
			m := codexName.FindStringSubmatch(filepath.Base(path))
			if m == nil {
				t.Fatalf("file name does not match rollout pattern")
			}
			if want := "codex/sessions/" + m[1] + "/" + m[2] + "/" + m[3] + "/"; !strings.HasPrefix(name, want) {
				t.Errorf("file should be under %s", want)
			}
			ls := lines(t, path)
			if len(ls) == 0 {
				t.Fatal("empty fixture")
			}
			first := ls[0]
			// Current format: {"timestamp","type":"session_meta","payload":{"id",...}}.
			// Legacy format: the first line is the meta object itself.
			var wrapped struct {
				Type    string `json:"type"`
				Payload struct {
					ID string `json:"id"`
				} `json:"payload"`
			}
			var legacy struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(first, &wrapped); err != nil {
				t.Fatal(err)
			}
			id := wrapped.Payload.ID
			if wrapped.Type != "session_meta" {
				if err := json.Unmarshal(first, &legacy); err != nil {
					t.Fatal(err)
				}
				id = legacy.ID
			}
			if id != m[4] {
				t.Errorf("session id %q does not match file name id %q", id, m[4])
			}
		})
	}
}

// Fixtures must not contain anything that looks like a real credential.
// Redaction tests in later phases bring their own fake secrets, built at
// test time, so they never sit in testdata as plain strings.
var secretLike = []*regexp.Regexp{
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{36}`),
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-(proj-)?[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.`),
}

func TestFixturesHaveNoSecrets(t *testing.T) {
	for _, path := range jsonlFiles(t) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range secretLike {
			if loc := re.FindIndex(data); loc != nil {
				t.Errorf("%s: matches %s at byte %d", rel(t, path), re, loc[0])
			}
		}
	}
}
