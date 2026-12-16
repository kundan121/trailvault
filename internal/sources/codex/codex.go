// Package codex reads Codex CLI rollout files
// (~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl), in both the current
// wrapped format and the early-2025 legacy format. See docs/formats.md.
package codex

import (
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources"
)

// Source reads Codex sessions.
type Source struct{}

var _ sources.Source = Source{}

// Agent implements sources.Source.
func (Source) Agent() model.Agent { return model.Codex }

// DefaultRoot implements sources.Source.
func (Source) DefaultRoot() (string, error) { return sources.HomeDir("CODEX_HOME", ".codex") }

// Discover implements sources.Source: rollout files under sessions/ and
// archived_sessions/.
func (Source) Discover(root string) ([]string, error) {
	keep := func(path string, _ fs.DirEntry) bool {
		name := filepath.Base(path)
		return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, ".jsonl")
	}
	var all []string
	for _, sub := range []string{"sessions", "archived_sessions"} {
		files, err := sources.Walk(filepath.Join(root, sub), keep)
		if err != nil {
			return all, err
		}
		all = append(all, files...)
	}
	return all, nil
}

type format int

const (
	unknown format = iota
	wrapped        // {"timestamp","type","payload"}
	legacy         // first line is the meta object, then bare items
)

// envelope covers both formats: wrapped lines fill Type/Payload/Timestamp,
// legacy lines fill the item fields directly (decoded again as an item).
type envelope struct {
	Timestamp  string          `json:"timestamp"`
	Type       string          `json:"type"`
	Payload    json.RawMessage `json:"payload"`
	ID         string          `json:"id"`
	RecordType string          `json:"record_type"`
}

type meta struct {
	ID         string `json:"id"`
	Timestamp  string `json:"timestamp"`
	CWD        string `json:"cwd"`
	CLIVersion string `json:"cli_version"`
	Git        *struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

type item struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Summary   []textPart      `json:"summary"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Input     string          `json:"input"`
	CallID    string          `json:"call_id"`
	Output    json.RawMessage `json:"output"`
	Action    json.RawMessage `json:"action"`
}

type textPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type parser struct {
	s        *model.Session
	warnings []sources.Warning
	path     string
	format   format
	calls    map[string][2]int
}

// Parse implements sources.Source.
func (Source) Parse(path string) (*model.Session, []sources.Warning, error) {
	p := &parser{
		s:     &model.Session{Agent: model.Codex, Path: path},
		path:  path,
		calls: map[string][2]int{},
	}
	if err := sources.EachLine(path, p.line); err != nil {
		return nil, p.warnings, err
	}
	if p.s.ID == "" {
		p.s.ID = idFromName(filepath.Base(path))
	}
	p.s.Finish()
	return p.s, p.warnings, nil
}

func (p *parser) warn(n int, msg string) {
	p.warnings = append(p.warnings, sources.Warning{Path: p.path, Line: n, Msg: msg})
}

func (p *parser) line(n int, raw []byte) {
	var e envelope
	if err := json.Unmarshal(raw, &e); err != nil {
		p.warn(n, "not valid JSON")
		return
	}
	if p.format == unknown {
		switch {
		case e.Type == "session_meta" && len(e.Payload) > 0:
			p.format = wrapped
		case e.Type == "" && e.ID != "":
			p.format = legacy
			p.meta(raw)
			return
		default:
			p.format = wrapped // no meta line; read what we can
		}
	}
	if p.format == legacy {
		if e.RecordType != "" {
			return
		}
		// Legacy items carry no timestamp; use the session start.
		p.item(n, raw, p.s.Started)
		return
	}
	ts := sources.ParseTime(e.Timestamp)
	p.s.Touch(ts)
	switch e.Type {
	case "session_meta":
		p.meta(e.Payload)
	case "turn_context":
		var tc struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(e.Payload, &tc) == nil && tc.Model != "" {
			p.s.Model = tc.Model
		}
	case "response_item":
		p.item(n, e.Payload, ts)
	}
	// event_msg duplicates response_item text; compacted and newer types
	// hold no conversation text.
}

func (p *parser) meta(raw json.RawMessage) {
	var m meta
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	if p.s.ID == "" {
		p.s.ID = m.ID
	}
	if p.s.CWD == "" {
		p.s.CWD = m.CWD
	}
	if m.CLIVersion != "" {
		p.s.CLIVersion = m.CLIVersion
	}
	if m.Git != nil && p.s.GitBranch == "" {
		p.s.GitBranch = m.Git.Branch
	}
	p.s.Touch(sources.ParseTime(m.Timestamp))
}

func (p *parser) item(n int, raw json.RawMessage, ts time.Time) {
	var it item
	if err := json.Unmarshal(raw, &it); err != nil {
		p.warn(n, "bad response item")
		return
	}
	switch it.Type {
	case "message":
		text := contentText(it.Content)
		switch it.Role {
		case "assistant":
			cur := p.turn(ts)
			cur.Text = join(cur.Text, text)
		case "user":
			role := model.User
			if isInjected(text) {
				role = model.Context
			}
			p.s.Messages = append(p.s.Messages, model.Message{Role: role, Time: ts, Text: text})
		default: // developer, system
			p.s.Messages = append(p.s.Messages, model.Message{Role: model.Context, Time: ts, Text: text})
		}
	case "reasoning":
		var parts []string
		for _, s := range it.Summary {
			parts = append(parts, s.Text)
		}
		if len(parts) > 0 {
			cur := p.turn(ts)
			cur.Reasoning = join(cur.Reasoning, strings.Join(parts, "\n"))
		}
	case "function_call":
		p.call(ts, it.CallID, it.Name, it.Arguments)
		// Older Codex ran apply_patch through the shell tool:
		// {"command":["apply_patch","*** Begin Patch..."]}.
		if it.Name == "shell" {
			var args struct {
				Command []string `json:"command"`
			}
			if json.Unmarshal([]byte(it.Arguments), &args) == nil && len(args.Command) >= 2 && args.Command[0] == "apply_patch" {
				for _, f := range patchFiles(args.Command[1]) {
					p.s.AddFile(f)
				}
			}
		}
	case "custom_tool_call":
		p.call(ts, it.CallID, it.Name, it.Input)
		if it.Name == "apply_patch" {
			for _, f := range patchFiles(it.Input) {
				p.s.AddFile(f)
			}
		}
	case "local_shell_call":
		p.call(ts, it.CallID, "local_shell", string(it.Action))
	case "function_call_output", "custom_tool_call_output":
		if at, ok := p.calls[it.CallID]; ok {
			c := &p.s.Messages[at[0]].ToolCalls[at[1]]
			c.Output, c.IsError = decodeOutput(it.Output)
		}
	}
}

// turn returns the assistant message the current turn's items go into,
// starting one if the last message isn't from the assistant.
func (p *parser) turn(ts time.Time) *model.Message {
	last := len(p.s.Messages) - 1
	if last < 0 || p.s.Messages[last].Role != model.Assistant {
		p.s.Messages = append(p.s.Messages, model.Message{Role: model.Assistant, Time: ts})
		last++
	}
	return &p.s.Messages[last]
}

func (p *parser) call(ts time.Time, id, name, input string) {
	cur := p.turn(ts)
	cur.ToolCalls = append(cur.ToolCalls, model.ToolCall{ID: id, Name: name, Input: input})
	if id != "" {
		p.calls[id] = [2]int{len(p.s.Messages) - 1, len(cur.ToolCalls) - 1}
	}
}

func contentText(raw json.RawMessage) string {
	var parts []textPart
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, c := range parts {
		if c.Type == "input_text" || c.Type == "output_text" {
			out = append(out, c.Text)
		}
	}
	return strings.Join(out, "\n")
}

// isInjected spots user-role messages the CLI wrote itself.
func isInjected(text string) bool {
	t := strings.TrimSpace(text)
	for _, tag := range []string{"<environment_context>", "<user_instructions>", "<permissions instructions>"} {
		if strings.HasPrefix(t, tag) {
			return true
		}
	}
	return strings.HasPrefix(t, "# AGENTS.md instructions")
}

// decodeOutput unwraps a tool output. It is usually a JSON string holding
// {"output": "...", "metadata": {"exit_code": N}}, but can be plain text or,
// in newer versions, an object or a list of content items.
func decodeOutput(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		var parts []textPart
		if json.Unmarshal(raw, &parts) == nil {
			return contentText(raw), false
		}
		s = string(raw)
	}
	var wrapped struct {
		Output   *string `json:"output"`
		Metadata struct {
			ExitCode int `json:"exit_code"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(s), &wrapped) == nil && wrapped.Output != nil {
		return *wrapped.Output, wrapped.Metadata.ExitCode != 0
	}
	return s, false
}

// patchFiles pulls file paths out of an apply_patch body.
func patchFiles(patch string) []string {
	var out []string
	for _, l := range strings.Split(patch, "\n") {
		for _, prefix := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: ", "*** Move to: "} {
			if strings.HasPrefix(l, prefix) {
				out = append(out, strings.TrimSpace(strings.TrimPrefix(l, prefix)))
			}
		}
	}
	return out
}

// idFromName returns the thread id from rollout-YYYY-MM-DDThh-mm-ss-<id>.jsonl.
func idFromName(name string) string {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "rollout-"), ".jsonl")
	if len(name) > 20 {
		return name[20:]
	}
	return name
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
