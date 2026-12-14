// Package model holds the agent-neutral session types every reader produces.
package model

import (
	"strings"
	"time"
)

// Agent names the tool that wrote a session.
type Agent string

// Known agents.
const (
	ClaudeCode Agent = "claude-code"
	Codex      Agent = "codex"
)

// Role says who a message is from.
type Role string

// Message roles.
const (
	// User is something the person typed.
	User Role = "user"
	// Assistant is model output: text, reasoning and tool calls.
	Assistant Role = "assistant"
	// Context is text the agent injected on the user's behalf: slash command
	// echoes, environment blocks, AGENTS.md contents and so on.
	Context Role = "context"
)

// Session is one conversation file, normalized.
//
// A Claude Code sub-agent transcript is its own Session with ParentID set to
// the session that started it.
type Session struct {
	ID         string    `json:"id"`
	ParentID   string    `json:"parent_id,omitempty"`
	Agent      Agent     `json:"agent"`
	Title      string    `json:"title"`
	Project    string    `json:"project"`
	CWD        string    `json:"cwd"`
	GitBranch  string    `json:"git_branch,omitempty"`
	Model      string    `json:"model,omitempty"`
	CLIVersion string    `json:"cli_version,omitempty"`
	Started    time.Time `json:"started"`
	Ended      time.Time `json:"ended"`
	Path       string    `json:"path"`
	Messages   []Message `json:"messages"`
	// Files lists the files the agent created or edited, in first-seen order.
	Files []string `json:"files,omitempty"`
}

// Message is one turn from one side.
type Message struct {
	ID        string     `json:"id,omitempty"`
	Role      Role       `json:"role"`
	Time      time.Time  `json:"time"`
	Text      string     `json:"text,omitempty"`
	Reasoning string     `json:"reasoning,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is a tool the model called and what came back.
type ToolCall struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Input   string `json:"input,omitempty"`
	Output  string `json:"output,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

// ToolCalls returns every tool call in the session, in order.
func (s *Session) ToolCalls() []ToolCall {
	var out []ToolCall
	for _, m := range s.Messages {
		out = append(out, m.ToolCalls...)
	}
	return out
}

// AddFile records a touched file once.
func (s *Session) AddFile(path string) {
	if path == "" {
		return
	}
	for _, f := range s.Files {
		if f == path {
			return
		}
	}
	s.Files = append(s.Files, path)
}

// Touch widens Started and Ended to include t.
func (s *Session) Touch(t time.Time) {
	if t.IsZero() {
		return
	}
	if s.Started.IsZero() || t.Before(s.Started) {
		s.Started = t
	}
	if t.After(s.Ended) {
		s.Ended = t
	}
}

// Finish fills derived fields once a reader is done: Project from CWD, and a
// Title from the first user prompt if the agent didn't store one.
func (s *Session) Finish() {
	if s.Project == "" {
		s.Project = BaseName(s.CWD)
	}
	if s.Title == "" {
		for _, m := range s.Messages {
			if m.Role == User && strings.TrimSpace(m.Text) != "" {
				s.Title = TitleFrom(m.Text)
				break
			}
		}
	}
}

// BaseName returns the last element of a path written on any OS.
// filepath.Base on Linux would not split C:\Users\a\proj.
func BaseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

const maxTitle = 80

// TitleFrom makes a one-line title from the start of a prompt.
func TitleFrom(text string) string {
	line := strings.TrimSpace(text)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	r := []rune(line)
	if len(r) > maxTitle {
		return strings.TrimSpace(string(r[:maxTitle-1])) + "…"
	}
	return line
}
