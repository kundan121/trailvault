// Package sourcetest runs golden tests for readers against the fixtures.
package sourcetest

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Result is what a golden file holds for one fixture.
type Result struct {
	Session  *model.Session    `json:"session"`
	Warnings []sources.Warning `json:"warnings"`
}

// Golden parses every file src discovers under root and compares each
// result with testdata/<file>.golden.json in the calling package. Run
// `go test -update` to rewrite them.
func Golden(t *testing.T, src sources.Source, root string) map[string]Result {
	t.Helper()
	files, err := src.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no fixtures discovered")
	}
	out := map[string]Result{}
	for _, path := range files {
		s, warns, err := src.Parse(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		// Paths relative to the fixture root so goldens match on every OS.
		s.Path = rel(t, path)
		for i := range warns {
			warns[i].Path = rel(t, warns[i].Path)
		}
		if warns == nil {
			warns = []sources.Warning{}
		}
		r := Result{Session: s, Warnings: warns}
		name := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		out[name] = r

		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			t.Fatal(err)
		}
		got := buf.Bytes()
		golden := filepath.Join("testdata", name+".golden.json")
		if *update {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(golden, got, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("%v (run go test -update to create it)", err)
		}
		want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
		if !bytes.Equal(got, want) {
			t.Errorf("%s: output differs from %s (run go test -update and review the diff)\ngot:\n%s", name, golden, got)
		}
	}
	return out
}

func rel(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.Rel(fixtures.Root(), path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(r)
}
