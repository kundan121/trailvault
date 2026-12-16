// Package index keeps a SQLite FTS5 index of sessions so search is fast.
//
// The index is a cache. Everything in it can be rebuilt from the session
// files, so it holds one searchable document per session file plus the
// metadata needed to list and filter, not the full transcript.
package index

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver with FTS5

	"github.com/kundan121/trailvault/internal/model"
)

// schemaVersion is bumped whenever the schema or what gets indexed changes.
// An index with another version is rebuilt from scratch.
const schemaVersion = 1

// Index is an open index database.
type Index struct {
	db *sql.DB
}

// DefaultPath is where the index lives unless TRAILVAULT_DB says otherwise:
// the OS cache directory, since the index can always be rebuilt.
func DefaultPath() (string, error) {
	if p := os.Getenv("TRAILVAULT_DB"); p != "" {
		return p, nil
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "trailvault", "index.db"), nil
}

// Open opens or creates the index at path.
func Open(path string) (*Index, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// One connection: SQLite allows one writer anyway, and it keeps PRAGMAs
	// consistent across the pool.
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ix := &Index{db: db}
	if err := ix.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open index %s: %w", path, err)
	}
	return ix, nil
}

// Close closes the database.
func (ix *Index) Close() error { return ix.db.Close() }

func (ix *Index) migrate() error {
	var v int
	if err := ix.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion {
		return nil
	}
	stmts := []string{
		`DROP TABLE IF EXISTS sessions`,
		`DROP TABLE IF EXISTS sessions_fts`,
		`CREATE TABLE sessions (
			rowid      INTEGER PRIMARY KEY,
			path       TEXT NOT NULL UNIQUE,
			size       INTEGER NOT NULL,
			mtime      INTEGER NOT NULL,
			id         TEXT NOT NULL,
			parent_id  TEXT NOT NULL DEFAULT '',
			agent      TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			project    TEXT NOT NULL DEFAULT '',
			cwd        TEXT NOT NULL DEFAULT '',
			git_branch TEXT NOT NULL DEFAULT '',
			model      TEXT NOT NULL DEFAULT '',
			started    INTEGER NOT NULL DEFAULT 0,
			ended      INTEGER NOT NULL DEFAULT 0,
			messages   INTEGER NOT NULL DEFAULT 0,
			files      TEXT NOT NULL DEFAULT '[]',
			warnings   INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX sessions_id ON sessions(id)`,
		`CREATE INDEX sessions_started ON sessions(started)`,
		// Contentless would save space but loses snippet(); the text is
		// already capped per tool call, so keep content.
		`CREATE VIRTUAL TABLE sessions_fts USING fts5(
			title, prompts, replies, tools, files,
			tokenize = 'unicode61 remove_diacritics 2'
		)`,
		fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion),
	}
	tx, err := ix.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			return fmt.Errorf("%w (in %.40q)", err, s)
		}
	}
	return tx.Commit()
}

// FileState is what the index remembers about a source file, to decide
// whether it needs parsing again.
type FileState struct {
	Size  int64
	MTime int64 // unix nanoseconds
}

// States returns the remembered state of every indexed file.
func (ix *Index) States() (map[string]FileState, error) {
	rows, err := ix.db.Query(`SELECT path, size, mtime FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]FileState{}
	for rows.Next() {
		var p string
		var st FileState
		if err := rows.Scan(&p, &st.Size, &st.MTime); err != nil {
			return nil, err
		}
		out[p] = st
	}
	return out, rows.Err()
}

// Batch is a write transaction. Commit or Rollback it.
type Batch struct {
	tx *sql.Tx
}

// Begin starts a write batch.
func (ix *Index) Begin() (*Batch, error) {
	tx, err := ix.db.Begin()
	if err != nil {
		return nil, err
	}
	return &Batch{tx: tx}, nil
}

// Commit commits the batch.
func (b *Batch) Commit() error { return b.tx.Commit() }

// Rollback abandons the batch. It is safe to call after Commit.
func (b *Batch) Rollback() { _ = b.tx.Rollback() }

// Put adds or replaces the session read from s.Path.
func (b *Batch) Put(s *model.Session, st FileState, warnings int) error {
	if err := b.Remove(s.Path); err != nil {
		return err
	}
	files, _ := json.Marshal(nonNil(s.Files))
	res, err := b.tx.Exec(`INSERT INTO sessions
		(path, size, mtime, id, parent_id, agent, title, project, cwd, git_branch, model, started, ended, messages, files, warnings)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.Path, st.Size, st.MTime, s.ID, s.ParentID, string(s.Agent), s.Title, s.Project, s.CWD, s.GitBranch, s.Model,
		unixMilli(s.Started), unixMilli(s.Ended), len(s.Messages), string(files), warnings)
	if err != nil {
		return err
	}
	rowid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	d := document(s)
	_, err = b.tx.Exec(`INSERT INTO sessions_fts (rowid, title, prompts, replies, tools, files) VALUES (?,?,?,?,?,?)`,
		rowid, d.title, d.prompts, d.replies, d.tools, d.files)
	return err
}

// Remove drops the session read from path, if any.
func (b *Batch) Remove(path string) error {
	var rowid int64
	err := b.tx.QueryRow(`SELECT rowid FROM sessions WHERE path = ?`, path).Scan(&rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := b.tx.Exec(`DELETE FROM sessions_fts WHERE rowid = ?`, rowid); err != nil {
		return err
	}
	_, err = b.tx.Exec(`DELETE FROM sessions WHERE rowid = ?`, rowid)
	return err
}

// maxToolText caps how much of each tool call's input and output is
// indexed. Tool output can be megabytes of logs; the start is what people
// search for (the command, the error).
const maxToolText = 4096

type doc struct{ title, prompts, replies, tools, files string }

func document(s *model.Session) doc {
	var prompts, replies, tools []string
	for _, m := range s.Messages {
		switch m.Role {
		case model.User:
			prompts = append(prompts, m.Text)
		case model.Assistant:
			if m.Text != "" {
				replies = append(replies, m.Text)
			}
			if m.Reasoning != "" {
				replies = append(replies, m.Reasoning)
			}
		}
		for _, c := range m.ToolCalls {
			tools = append(tools, c.Name, capText(c.Input), capText(c.Output))
		}
	}
	return doc{
		title:   s.Title,
		prompts: strings.Join(prompts, "\n"),
		replies: strings.Join(replies, "\n"),
		tools:   strings.Join(tools, "\n"),
		files:   strings.Join(s.Files, "\n"),
	}
}

func capText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	cut := maxToolText
	// Don't split a UTF-8 sequence.
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut]
}

func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
