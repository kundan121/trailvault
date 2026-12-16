// Package claudecode reads Claude Code session files
// (~/.claude/projects/<slug>/<session-id>.jsonl). See docs/formats.md.
package claudecode

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources"
)

// Source reads Claude Code sessions.
type Source struct{}

var _ sources.Source = Source{}

// Agent implements sources.Source.
func (Source) Agent() model.Agent { return model.ClaudeCode }

// DefaultRoot implements sources.Source.
func (Source) DefaultRoot() (string, error) { return sources.HomeDir("CLAUDE_CONFIG_DIR", ".claude") }

// Discover implements sources.Source. It walks root/projects recursively so
// sub-agent files in nested directories are found too.
func (Source) Discover(root string) ([]string, error) {
	return sources.Walk(filepath.Join(root, "projects"), func(path string, _ fs.DirEntry) bool {
		return strings.HasSuffix(path, ".jsonl")
	})
}

// line is the subset of a Claude Code JSONL line we use. Unknown fields are
// ignored by encoding/json.
type line struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	SessionID   string          `json:"sessionId"`
	AgentID     string          `json:"agentId"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	CWD         string          `json:"cwd"`
	GitBranch   string          `json:"gitBranch"`
	Version     string          `json:"version"`
	Timestamp   string          `json:"timestamp"`
	Summary     string          `json:"summary"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// parser holds state while reading one file.
type parser struct {
	s        *model.Session
	warnings []sources.Warning
	path     string
	// apiID is the Anthropic message id of the last assistant message, so
	// chunks of one response spread over several lines are merged.
	apiID string
	// calls finds a tool call by id when its result arrives:
	// message index and tool call index.
	calls map[string][2]int
}

// Parse implements sources.Source.
func (Source) Parse(path string) (*model.Session, []sources.Warning, error) {
	p := &parser{
		s:     &model.Session{Agent: model.ClaudeCode, Path: path},
		path:  path,
		calls: map[string][2]int{},
	}
	if err := sources.EachLine(path, p.line); err != nil {
		return nil, p.warnings, err
	}
	s := p.s
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if strings.HasPrefix(base, "agent-") {
		s.ParentID = s.ID
		s.ID = s.ID + "/" + base
		if s.ParentID == "" {
			s.ID = base
		}
	}
	if s.ID == "" {
		s.ID = base
	}
	s.Finish()
	return s, p.warnings, nil
}

func (p *parser) warn(n int, msg string) {
	p.warnings = append(p.warnings, sources.Warning{Path: p.path, Line: n, Msg: msg})
}

func (p *parser) line(n int, raw []byte) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		p.warn(n, "not valid JSON: "+shortErr(err))
		return
	}
	switch l.Type {
	case "summary":
		if p.s.Title == "" {
			p.s.Title = model.TitleFrom(l.Summary)
		}
		return
	case "user", "assistant":
	default:
		return // system, file-history-snapshot, and types we don't know yet
	}

	s := p.s
	if s.ID == "" {
		s.ID = l.SessionID
	}
	if s.CWD == "" {
		s.CWD = l.CWD
	}
	if s.GitBranch == "" {
		s.GitBranch = l.GitBranch
	}
	if l.Version != "" {
		s.CLIVersion = l.Version
	}
	ts := sources.ParseTime(l.Timestamp)
	s.Touch(ts)

	var m message
	if len(l.Message) == 0 || json.Unmarshal(l.Message, &m) != nil {
		p.warn(n, "missing or bad message field")
		return
	}
	if l.Type == "user" {
		p.user(n, l, m, ts)
	} else {
		p.assistant(n, l, m, ts)
	}
}

// commandMarkup starts the user lines Claude Code writes for slash commands
// and their output. Only some versions mark these isMeta, so the text is
// checked too.
var commandMarkup = []string{"<command-name>", "<command-message>", "<local-command-stdout>", "<local-command-stderr>"}

func roleFor(text string, isMeta bool) model.Role {
	if isMeta {
		return model.Context
	}
	t := strings.TrimSpace(text)
	for _, tag := range commandMarkup {
		if strings.HasPrefix(t, tag) {
			return model.Context
		}
	}
	return model.User
}

func (p *parser) user(n int, l line, m message, ts time.Time) {
	p.apiID = ""
	// Plain string content.
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		p.add(model.Message{ID: l.UUID, Role: roleFor(text, l.IsMeta), Time: ts, Text: text})
		return
	}
	var blocks []block
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		p.warn(n, "user content is neither text nor blocks")
		return
	}
	var texts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "tool_result":
			if at, ok := p.calls[b.ToolUseID]; ok {
				c := &p.s.Messages[at[0]].ToolCalls[at[1]]
				c.Output = resultText(b.Content)
				c.IsError = b.IsError
			}
		}
	}
	// A line of only tool results isn't something the person typed.
	if len(texts) > 0 {
		text := strings.Join(texts, "\n\n")
		p.add(model.Message{ID: l.UUID, Role: roleFor(text, l.IsMeta), Time: ts, Text: text})
	}
}

func (p *parser) assistant(n int, l line, m message, ts time.Time) {
	var blocks []block
	if err := json.Unmarshal(m.Content, &blocks); err != nil {
		p.warn(n, "assistant content is not a block list")
		return
	}
	if m.Model != "" && !strings.HasPrefix(m.Model, "<") { // "<synthetic>" marks CLI-made messages
		p.s.Model = m.Model
	}
	last := len(p.s.Messages) - 1
	if m.ID == "" || m.ID != p.apiID || last < 0 || p.s.Messages[last].Role != model.Assistant {
		p.add(model.Message{ID: l.UUID, Role: model.Assistant, Time: ts})
		last++
	}
	cur := &p.s.Messages[last]
	p.apiID = m.ID
	for _, b := range blocks {
		switch b.Type {
		case "text":
			cur.Text = join(cur.Text, b.Text)
		case "thinking":
			cur.Reasoning = join(cur.Reasoning, b.Thinking)
		case "tool_use":
			cur.ToolCalls = append(cur.ToolCalls, model.ToolCall{ID: b.ID, Name: b.Name, Input: compact(b.Input)})
			if b.ID != "" {
				p.calls[b.ID] = [2]int{last, len(cur.ToolCalls) - 1}
			}
			p.trackFiles(b.Name, b.Input)
		}
	}
}

func (p *parser) add(m model.Message) { p.s.Messages = append(p.s.Messages, m) }

// Tools whose input names a file they change.
var editTools = map[string]bool{"Edit": true, "MultiEdit": true, "Write": true, "NotebookEdit": true}

func (p *parser) trackFiles(name string, input json.RawMessage) {
	if !editTools[name] {
		return
	}
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	if json.Unmarshal(input, &in) != nil {
		return
	}
	p.s.AddFile(in.FilePath)
	p.s.AddFile(in.NotebookPath)
}

// resultText flattens tool_result content: a string, or a list of blocks of
// which only text is kept.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" {
			out = append(out, b.Text)
		}
	}
	return strings.Join(out, "\n")
}

func compact(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n\n" + b
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}
