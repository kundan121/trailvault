package index

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/kundan121/agenttrail/internal/model"
)

// Query is a search request.
type Query struct {
	// Text is what the user typed. Words are ANDed, "quoted phrases" stay
	// together, and a trailing * on a word matches prefixes. Empty Text
	// lists sessions newest first.
	Text string
	// Raw passes Text to FTS5 unchanged, for people who want its syntax
	// (OR, NOT, NEAR, column filters).
	Raw     bool
	Agent   model.Agent
	Project string // substring of the project name or working directory
	Since   time.Time
	Limit   int
}

// Hit is one matching session.
type Hit struct {
	ID       string      `json:"id"`
	ParentID string      `json:"parent_id,omitempty"`
	Agent    model.Agent `json:"agent"`
	Title    string      `json:"title"`
	Project  string      `json:"project"`
	CWD      string      `json:"cwd"`
	Model    string      `json:"model,omitempty"`
	Started  time.Time   `json:"started"`
	Ended    time.Time   `json:"ended"`
	Messages int         `json:"messages"`
	Files    []string    `json:"files"`
	Path     string      `json:"path"`
	// Snippet is a short excerpt around the match, with matched terms
	// between SnippetStart and SnippetEnd.
	Snippet string  `json:"snippet,omitempty"`
	Score   float64 `json:"score,omitempty"`
}

// Markers around matched terms in Hit.Snippet. They are control characters
// so callers can swap them for colour or brackets without clashing with
// session text.
const (
	SnippetStart = "\x02"
	SnippetEnd   = "\x03"
)

// Search runs q. Results are ranked by relevance (BM25, with title and
// prompts weighted above replies and tool output), or newest first when
// there is no text.
func (ix *Index) Search(q Query) ([]Hit, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	var where []string
	var args []any
	match := ""
	if strings.TrimSpace(q.Text) != "" {
		match = q.Text
		if !q.Raw {
			match = ftsQuery(q.Text)
		}
		if match == "" {
			return nil, nil // only punctuation; nothing can match
		}
		where = append(where, "sessions_fts MATCH ?")
		args = append(args, match)
	}
	if q.Agent != "" {
		where = append(where, "s.agent = ?")
		args = append(args, string(q.Agent))
	}
	if q.Project != "" {
		where = append(where, "(instr(lower(s.project), lower(?)) > 0 OR instr(lower(s.cwd), lower(?)) > 0)")
		args = append(args, q.Project, q.Project)
	}
	if !q.Since.IsZero() {
		where = append(where, "s.ended >= ?")
		args = append(args, q.Since.UnixMilli())
	}

	cols := hitColumns
	var sqlText string
	if match != "" {
		// Two stages: rank every match with bm25 and keep the top rows, then
		// build snippets for those rows only. snippet() is the expensive part,
		// and SQLite would otherwise compute it for every match before sorting.
		// Weights follow the column order: title, prompts, replies, tools, files.
		const weights = `8.0, 4.0, 1.0, 0.5, 2.0`
		sqlText = `WITH top AS (
				SELECT sessions_fts.rowid AS rid, bm25(sessions_fts, ` + weights + `) AS score
				FROM sessions_fts JOIN sessions s ON s.rowid = sessions_fts.rowid
				WHERE ` + strings.Join(where, " AND ") + `
				ORDER BY score LIMIT ?
			)
			SELECT ` + cols + `,
				snippet(sessions_fts, -1, '` + SnippetStart + `', '` + SnippetEnd + `', '…', 16),
				top.score
			FROM top
			JOIN sessions_fts ON sessions_fts.rowid = top.rid
			JOIN sessions s ON s.rowid = top.rid
			WHERE sessions_fts MATCH ?
			ORDER BY top.score`
		args = append(args, limit, match)
	} else {
		sqlText = `SELECT ` + cols + `, '', 0 FROM sessions s`
		if len(where) > 0 {
			sqlText += ` WHERE ` + strings.Join(where, " AND ")
		}
		sqlText += ` ORDER BY s.started DESC LIMIT ?`
		args = append(args, limit)
	}

	rows, err := ix.db.Query(sqlText, args...)
	if err != nil {
		if q.Raw {
			return nil, fmt.Errorf("bad query %q: %w", q.Text, err)
		}
		return nil, err
	}
	return collectHits(rows)
}

// hitColumns are the sessions columns every Hit query selects, followed by
// a snippet and a score.
const hitColumns = `s.id, s.parent_id, s.agent, s.title, s.project, s.cwd, s.model, s.started, s.ended, s.messages, s.files, s.path`

func collectHits(rows *sql.Rows) ([]Hit, error) {
	defer func() { _ = rows.Close() }()
	var hits []Hit
	for rows.Next() {
		var h Hit
		var agent, files string
		var started, ended int64
		if err := rows.Scan(&h.ID, &h.ParentID, &agent, &h.Title, &h.Project, &h.CWD, &h.Model,
			&started, &ended, &h.Messages, &files, &h.Path, &h.Snippet, &h.Score); err != nil {
			return nil, err
		}
		h.Agent = model.Agent(agent)
		h.Started = fromMilli(started)
		h.Ended = fromMilli(ended)
		h.Score = -h.Score // bm25 is lower-is-better; flip so higher is better
		h.Snippet = strings.Join(strings.Fields(h.Snippet), " ")
		if err := json.Unmarshal([]byte(files), &h.Files); err != nil {
			h.Files = nil
		}
		if h.Files == nil {
			h.Files = []string{}
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// Stats summarises what's in the index.
type Stats struct {
	Sessions int            `json:"sessions"`
	ByAgent  map[string]int `json:"by_agent"`
}

// Stats counts indexed sessions.
func (ix *Index) Stats() (Stats, error) {
	st := Stats{ByAgent: map[string]int{}}
	rows, err := ix.db.Query(`SELECT agent, count(*) FROM sessions GROUP BY agent`)
	if err != nil {
		return st, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a string
		var n int
		if err := rows.Scan(&a, &n); err != nil {
			return st, err
		}
		st.ByAgent[a] = n
		st.Sessions += n
	}
	return st, rows.Err()
}

// ftsQuery turns what a person typed into a safe FTS5 query: each word is
// quoted (so punctuation like "auth-bug" or "C:\x" can't break the syntax),
// "phrases" are kept, and a trailing * becomes a prefix match.
func ftsQuery(text string) string {
	var terms []string
	for _, tok := range splitQuery(text) {
		prefix := strings.HasSuffix(tok.text, "*") && !tok.phrase
		t := strings.TrimRight(tok.text, "*")
		if !hasWordChar(t) {
			continue
		}
		q := `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
		if prefix {
			q += "*"
		}
		terms = append(terms, q)
	}
	return strings.Join(terms, " ")
}

type token struct {
	text   string
	phrase bool
}

func splitQuery(s string) []token {
	var out []token
	var cur strings.Builder
	inQuote := false
	flush := func(phrase bool) {
		if cur.Len() > 0 {
			out = append(out, token{cur.String(), phrase})
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '"':
			flush(inQuote)
			inQuote = !inQuote
		case unicode.IsSpace(r) && !inQuote:
			flush(false)
		default:
			cur.WriteRune(r)
		}
	}
	flush(inQuote)
	return out
}

func hasWordChar(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func fromMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
