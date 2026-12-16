package index

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources"
	"github.com/kundan121/trailvault/internal/sources/claudecode"
	"github.com/kundan121/trailvault/internal/sources/codex"
)

// copyTree copies the fixtures so tests can change files without touching
// testdata.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type env struct {
	ix     *Index
	roots  []Root
	claude string
	codex  string
}

func setup(t *testing.T) env {
	t.Helper()
	dir := t.TempDir()
	e := env{claude: filepath.Join(dir, "claude"), codex: filepath.Join(dir, "codex")}
	copyTree(t, fixtures.ClaudeHome(), e.claude)
	copyTree(t, fixtures.CodexHome(), e.codex)
	ix, err := Open(filepath.Join(dir, "db", "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	e.ix = ix
	e.roots = []Root{{claudecode.Source{}, e.claude}, {codex.Source{}, e.codex}}
	return e
}

func ids(hits []Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.ID)
	}
	return out
}

func TestUpdateIsIncremental(t *testing.T) {
	e := setup(t)
	res, err := e.ix.Update(e.roots)
	if err != nil {
		t.Fatal(err)
	}
	if res.Scanned != 7 || res.Indexed != 7 || res.Failed != 0 {
		t.Fatalf("first update: %+v", res)
	}
	if len(res.Warnings) != 3 {
		t.Errorf("want 3 warnings (2 claude, 1 codex), got %v", res.Warnings)
	}

	res, err = e.ix.Update(e.roots)
	if err != nil {
		t.Fatal(err)
	}
	if res.Indexed != 0 || res.Unchanged != 7 {
		t.Fatalf("second update should skip everything: %+v", res)
	}

	// Append a message to one session: only that file is parsed again.
	path := filepath.Join(e.claude, "projects", "-home-dev-acme-api", "7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"user","sessionId":"7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01","cwd":"/home/dev/acme-api","uuid":"x","timestamp":"2026-11-02T11:00:00Z","message":{"role":"user","content":"one more thing about zanzibarquux"}}` + "\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	res, err = e.ix.Update(e.roots)
	if err != nil {
		t.Fatal(err)
	}
	if res.Indexed != 1 || res.Unchanged != 6 {
		t.Fatalf("after append: %+v", res)
	}
	hits, err := e.ix.Search(Query{Text: "zanzibarquux"})
	if err != nil || len(hits) != 1 {
		t.Fatalf("appended text not searchable: %v %v", ids(hits), err)
	}

	// A file that disappears drops out of the index.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	res, err = e.ix.Update(e.roots)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 {
		t.Fatalf("after remove: %+v", res)
	}
	st, err := e.ix.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Sessions != 6 || st.ByAgent["codex"] != 3 {
		t.Errorf("stats %+v", st)
	}

	// Updating only the codex root must not drop the claude sessions.
	if _, err := e.ix.Update(e.roots[1:]); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.ix.Stats(); st.Sessions != 6 {
		t.Errorf("partial update removed other roots: %+v", st)
	}
}

func TestSearch(t *testing.T) {
	e := setup(t)
	if _, err := e.ix.Update(e.roots); err != nil {
		t.Fatal(err)
	}
	const (
		auth  = "7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01"
		win   = "b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02"
		agent = "b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02/agent-3f2a9c1d"
		limit = "019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11"
	)
	tests := []struct {
		name string
		q    Query
		want []string
	}{
		{"title word", Query{Text: "JWT"}, []string{auth}},
		{"tool output", Query{Text: "tokenTTL"}, []string{auth}},
		{"two words AND", Query{Text: "rate limiter"}, []string{limit}},
		{"phrase", Query{Text: `"hard-codes burst"`}, []string{limit}},
		{"prefix", Query{Text: "snapsho*"}, nil}, // checked below: both web sessions
		{"agent filter", Query{Text: "burst", Agent: model.ClaudeCode}, nil},
		{"project filter", Query{Text: "path", Project: "ACME-WEB"}, nil},
		{"punctuation is safe", Query{Text: `auth-bug C:\Users "unclosed`}, nil},
		{"only punctuation", Query{Text: `-- ** ""`}, nil},
		{"raw OR", Query{Text: "zzznothing OR cfg", Raw: true}, []string{limit}},
		{"file path", Query{Text: "limit.go"}, []string{limit}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hits, err := e.ix.Search(tt.q)
			if err != nil {
				t.Fatal(err)
			}
			switch tt.name {
			case "prefix", "project filter":
				got := strings.Join(ids(hits), ",")
				if !strings.Contains(got, win) || !strings.Contains(got, agent) || len(hits) != 2 {
					t.Errorf("got %v", ids(hits))
				}
				return
			}
			if strings.Join(ids(hits), ",") != strings.Join(tt.want, ",") {
				t.Errorf("got %v, want %v", ids(hits), tt.want)
			}
		})
	}

	hits, err := e.ix.Search(Query{Text: "tokenTTL"})
	if err != nil {
		t.Fatal(err)
	}
	h := hits[0]
	if !strings.Contains(h.Snippet, SnippetStart+"tokenTTL"+SnippetEnd) {
		t.Errorf("snippet should mark the match: %q", h.Snippet)
	}
	if h.Score <= 0 || h.Project != "acme-api" || h.Agent != model.ClaudeCode || len(h.Files) != 1 {
		t.Errorf("hit fields: %+v", h)
	}

	// No text: newest first, with filters.
	all, err := e.ix.Search(Query{})
	if err != nil || len(all) != 7 {
		t.Fatalf("list all: %d %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].Started.After(all[i-1].Started) {
			t.Errorf("not newest first at %d", i)
		}
	}
	recent, err := e.ix.Search(Query{Since: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 4 { // auth, broken claude file, both newer codex files
		t.Errorf("since filter: %v", ids(recent))
	}
	if n, _ := e.ix.Search(Query{Limit: 2}); len(n) != 2 {
		t.Errorf("limit: %d", len(n))
	}

	if _, err := e.ix.Search(Query{Text: `"unbalanced`, Raw: true}); err == nil {
		t.Error("bad raw query should return an error")
	}
}

// failingSource wraps a real source and can fail Discover or Parse.
type failingSource struct {
	sources.Source
	discoverErr error
	parseErr    map[string]error
}

func (f failingSource) Discover(root string) ([]string, error) {
	if f.discoverErr != nil {
		return nil, f.discoverErr
	}
	return f.Source.Discover(root)
}

func (f failingSource) Parse(path string) (*model.Session, []sources.Warning, error) {
	if err := f.parseErr[path]; err != nil {
		return nil, nil, err
	}
	return f.Source.Parse(path)
}

func TestFailedReparseDropsStaleEntry(t *testing.T) {
	e := setup(t)
	if _, err := e.ix.Update(e.roots); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.claude, "projects", "-home-dev-acme-api", "7c1e4b2a-3d5f-4e6a-9b8c-0d1e2f3a4b01.jsonl")
	// Change the file so it gets parsed again, and make that parse fail.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	src := failingSource{Source: claudecode.Source{}, parseErr: map[string]error{path: errors.New("read error")}}
	res, err := e.ix.Update([]Root{{src, e.claude}, e.roots[1]})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 {
		t.Fatalf("want 1 failure, got %+v", res)
	}
	if hits, _ := e.ix.Search(Query{Text: "tokenTTL"}); len(hits) != 0 {
		t.Errorf("stale content still searchable: %v", ids(hits))
	}
}

func TestUnreadableRootDoesNotStopOthers(t *testing.T) {
	e := setup(t)
	if _, err := e.ix.Update(e.roots); err != nil {
		t.Fatal(err)
	}
	src := failingSource{Source: claudecode.Source{}, discoverErr: errors.New("permission denied")}
	res, err := e.ix.Update([]Root{{src, e.claude}, e.roots[1]})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 1 || res.Unchanged != 3 {
		t.Errorf("want the codex root scanned despite the bad claude root: %+v", res)
	}
	// The unscanned root's sessions stay in the index.
	if st, _ := e.ix.Stats(); st.ByAgent["claude-code"] != 4 {
		t.Errorf("claude sessions dropped: %+v", st)
	}
}
func TestSchemaChangeRebuilds(t *testing.T) {
	e := setup(t)
	if _, err := e.ix.Update(e.roots); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ix.db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	if err := e.ix.migrate(); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.ix.Stats(); st.Sessions != 0 {
		t.Errorf("old index should be dropped, has %d sessions", st.Sessions)
	}
	if res, _ := e.ix.Update(e.roots); res.Indexed != 7 {
		t.Errorf("rebuild indexed %d", res.Indexed)
	}
}

func TestFTSQuery(t *testing.T) {
	for in, want := range map[string]string{
		"auth bug":            `"auth" "bug"`,
		`"auth bug" fix`:      `"auth bug" "fix"`,
		"auth-bug":            `"auth-bug"`,
		"pref*":               `"pref"*`,
		`say "hi`:             `"say" "hi"`,
		`a"b`:                 `"a" "b"`,
		"  ":                  ``,
		"-- **":               ``,
		`C:\Users\dev`:        `"C:\Users\dev"`,
		`NOT OR AND`:          `"NOT" "OR" "AND"`,
		`tab	separated words`: `"tab" "separated" "words"`,
	} {
		if got := ftsQuery(in); got != want {
			t.Errorf("ftsQuery(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCapText(t *testing.T) {
	s := strings.Repeat("a", maxToolText-1) + "é" + "tail"
	got := capText(s)
	if len(got) > maxToolText || !strings.HasSuffix(got, "a") {
		t.Errorf("cap split a rune or overflowed: len %d", len(got))
	}
	if capText("short") != "short" {
		t.Error("short text changed")
	}
}

func TestUnder(t *testing.T) {
	root := filepath.Join("a", "b")
	if !under(filepath.Join(root, "c", "d.jsonl"), []string{root}) {
		t.Error("child not under root")
	}
	if under(filepath.Join("a", "bc", "d.jsonl"), []string{root}) {
		t.Error("sibling with shared prefix counted as under")
	}
	if under(filepath.Join("a", "x.jsonl"), []string{root}) {
		t.Error("parent dir counted as under")
	}
}

func TestFind(t *testing.T) {
	e := setup(t)
	if _, err := e.ix.Update(e.roots); err != nil {
		t.Fatal(err)
	}
	const win = "b2d4f6a8-1c3e-4a5b-8d7f-9e0a1b2c3d02"
	// The exact id comes first even though the sub-agent shares the prefix.
	hits, err := e.ix.Find(win)
	if err != nil || len(hits) != 2 || hits[0].ID != win {
		t.Fatalf("exact: %v %v", ids(hits), err)
	}
	if hits, _ := e.ix.Find("7c1e"); len(hits) != 1 {
		t.Errorf("prefix: %v", ids(hits))
	}
	// LIKE wildcards in the input are literal.
	for _, ref := range []string{"%", "_", "7c1e%", ""} {
		if hits, _ := e.ix.Find(ref); len(hits) != 0 {
			t.Errorf("Find(%q) = %v, want nothing", ref, ids(hits))
		}
	}
}
