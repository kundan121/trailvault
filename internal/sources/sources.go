// Package sources has the pieces every agent reader shares: the Source
// interface, warnings for lines that couldn't be read, and a JSONL line
// reader with no line-length limit.
package sources

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/kundan121/trailvault/internal/model"
)

// Source reads one agent's session files.
type Source interface {
	// Agent says which agent this source reads.
	Agent() model.Agent
	// DefaultRoot is the agent's data directory on this machine, honouring
	// the agent's own override variable (CLAUDE_CONFIG_DIR, CODEX_HOME).
	DefaultRoot() (string, error)
	// Discover lists session files under root, sorted. A missing root is not
	// an error; it just has no sessions.
	Discover(root string) ([]string, error)
	// Parse reads one file. Bad lines become warnings, not errors. The error
	// is for I/O problems only.
	Parse(path string) (*model.Session, []Warning, error)
}

// Warning is a line a reader skipped.
type Warning struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Msg  string `json:"msg"`
}

func (w Warning) String() string { return fmt.Sprintf("%s:%d: %s", w.Path, w.Line, w.Msg) }

// EachLine calls fn for every non-blank line of path, with its 1-based line
// number. Lines of any length work. A final line without a newline is
// still passed to fn.
func EachLine(path string, fn func(n int, line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 256*1024)
	n := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			n++
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
				fn(n, trimmed)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Walk returns the files under root for which keep returns true, sorted.
// A root that doesn't exist gives no files and no error.
func Walk(root string, keep func(path string, d fs.DirEntry) bool) ([]string, error) {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Skip unreadable entries rather than failing the whole scan.
			// Only an unreadable root is an error.
			if path == root {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() && keep(path, d) {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// ParseTime parses an RFC 3339 timestamp. A missing or malformed value gives
// the zero time instead of an error, so one bad field doesn't cost the
// whole line.
func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// HomeDir returns the value of env if set, else ~/<dir>.
func HomeDir(env, dir string) (string, error) {
	if v := os.Getenv(env); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, dir), nil
}
