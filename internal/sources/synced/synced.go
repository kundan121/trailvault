// Package synced reads sessions that "agenttrail sync pull" copied from
// other machines. Each one is a normalized model.Session saved as JSON, one
// file per session, under <agenttrail home>/synced/<machine-id>/.
package synced

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources"
)

// Suffix ends every synced session file name.
const Suffix = ".session.json"

// Source reads synced session files. Sessions keep the agent they came from,
// so Agent returns "" and callers should use Owns to pick this reader.
type Source struct {
	// Root is <agenttrail home>/synced.
	Root string
}

// Agent implements sources.Source.
func (Source) Agent() model.Agent { return "" }

// DefaultRoot implements sources.Source.
func (s Source) DefaultRoot() (string, error) { return s.Root, nil }

// Discover implements sources.Source.
func (Source) Discover(root string) ([]string, error) {
	return sources.Walk(root, func(path string, d fs.DirEntry) bool {
		return strings.HasSuffix(d.Name(), Suffix)
	})
}

// Parse implements sources.Source.
func (Source) Parse(path string) (*model.Session, []sources.Warning, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	var s model.Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, nil, err
	}
	s.Path = path
	return &s, nil, nil
}

// Owns reports whether path is a synced session file.
func Owns(path string) bool { return strings.HasSuffix(path, Suffix) }

// FileName is the file a session is stored as, relative to its machine's
// directory. Ids with unexpected characters are hashed so they can't escape
// the directory.
func FileName(agent model.Agent, id string) string {
	if !safeName(id) {
		h := sha256.Sum256([]byte(id))
		id = "h-" + hex.EncodeToString(h[:12])
	}
	a := string(agent)
	if !safeName(a) || strings.Contains(a, ".") {
		a = "unknown"
	}
	return filepath.Join(a, id+Suffix)
}

// safeName allows letters, digits, '-', '_' and '.', not starting with '.'.
func safeName(s string) bool {
	if s == "" || len(s) > 128 || s[0] == '.' {
		return false
	}
	for _, c := range s {
		if !nameChar(c) {
			return false
		}
	}
	return true
}

func nameChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}
