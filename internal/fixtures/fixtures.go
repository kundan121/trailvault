// Package fixtures finds the synthetic session files under testdata/sessions.
//
// Every file there is hand-written. None of it comes from a real user's
// ~/.claude or ~/.codex directory. docs/formats.md describes the formats.
package fixtures

import (
	"path/filepath"
	"runtime"
)

// Root returns the absolute path of testdata/sessions in this repo.
func Root() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("fixtures: cannot find source location")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "testdata", "sessions")
}

// ClaudeHome returns the fake ~/.claude directory.
func ClaudeHome() string { return filepath.Join(Root(), "claude") }

// CodexHome returns the fake ~/.codex directory.
func CodexHome() string { return filepath.Join(Root(), "codex") }
