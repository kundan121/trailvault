// Package render turns a session into Markdown (for export) or plain text
// (for show).
package render

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kundan121/trailvault/internal/model"
)

// Options control what gets rendered.
type Options struct {
	// Context includes agent-injected messages (slash command echoes,
	// environment blocks). They are left out by default.
	Context bool
	// Reasoning includes thinking / reasoning summaries.
	Reasoning bool
	// ToolLines caps each tool output at this many lines. 0 hides tool
	// output, a negative value shows all of it.
	ToolLines int
}

// DefaultOptions are what export and show use unless told otherwise.
var DefaultOptions = Options{Reasoning: true, ToolLines: 20}

// closeDetails finds a "</details" in reasoning text, which would end the
// collapsed Thinking block early.
var closeDetails = regexp.MustCompile(`(?i)<(/details)`)

const timeLayout = "2006-01-02 15:04 UTC"

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format(timeLayout)
}

func clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("15:04")
}

// Markdown renders s as a Markdown document.
func Markdown(s *model.Session, o Options) string {
	var b strings.Builder
	title := s.Title
	if title == "" {
		title = "Untitled session"
	}
	fmt.Fprintf(&b, "# %s\n\n", oneLine(title))
	meta := []string{
		"Agent: " + string(s.Agent),
		"Project: " + orDash(s.Project) + inlineCode(s.CWD, " (", ")"),
		"Started: " + fmtTime(s.Started),
		"Ended: " + fmtTime(s.Ended),
	}
	if s.Model != "" {
		meta = append(meta, "Model: "+s.Model)
	}
	if s.GitBranch != "" {
		meta = append(meta, "Branch: "+inlineCode(s.GitBranch, "", ""))
	}
	meta = append(meta, "Session: "+inlineCode(s.ID, "", ""))
	if s.ParentID != "" {
		meta = append(meta, "Sub-agent of: "+inlineCode(s.ParentID, "", ""))
	}
	for _, m := range meta {
		fmt.Fprintf(&b, "- %s\n", m)
	}
	if len(s.Files) > 0 {
		b.WriteString("- Files changed:\n")
		for _, f := range s.Files {
			fmt.Fprintf(&b, "  - %s\n", inlineCode(f, "", ""))
		}
	}

	for _, m := range s.Messages {
		if m.Role == model.Context && !o.Context {
			continue
		}
		heading := map[model.Role]string{model.User: "User", model.Assistant: "Assistant", model.Context: "Context"}[m.Role]
		if c := clock(m.Time); c != "" {
			heading += " · " + c
		}
		fmt.Fprintf(&b, "\n## %s\n", heading)
		if o.Reasoning && strings.TrimSpace(m.Reasoning) != "" {
			fmt.Fprintf(&b, "\n<details><summary>Thinking</summary>\n\n%s\n\n</details>\n", closeDetails.ReplaceAllString(strings.TrimSpace(m.Reasoning), "&lt;$1"))
		}
		if strings.TrimSpace(m.Text) != "" {
			if m.Role == model.Context {
				fmt.Fprintf(&b, "\n%s\n", fence(m.Text, ""))
			} else {
				fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(m.Text))
			}
		}
		for _, c := range m.ToolCalls {
			fmt.Fprintf(&b, "\n**Tool: %s**", oneLine(c.Name))
			if c.IsError {
				b.WriteString(" (failed)")
			}
			b.WriteString("\n")
			if in := prettyInput(c.Input); in != "" {
				fmt.Fprintf(&b, "\n%s\n", fence(in, inputLang(c.Input)))
			}
			if out, cut := clip(c.Output, o.ToolLines); out != "" {
				fmt.Fprintf(&b, "\nOutput:\n\n%s\n", fence(out, ""))
				if cut > 0 {
					fmt.Fprintf(&b, "\n_%d more lines not shown._\n", cut)
				}
			}
		}
	}
	return b.String()
}

// Text renders s for a terminal: plain text, no Markdown syntax.
func Text(s *model.Session, o Options) string {
	var b strings.Builder
	title := s.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(&b, "%s\n", oneLine(title))
	fmt.Fprintf(&b, "%s · %s · %s → %s\n", s.Agent, orDash(s.Project), fmtTime(s.Started), fmtTime(s.Ended))
	if s.CWD != "" {
		fmt.Fprintf(&b, "dir:     %s\n", s.CWD)
	}
	if s.Model != "" {
		fmt.Fprintf(&b, "model:   %s\n", s.Model)
	}
	fmt.Fprintf(&b, "session: %s\n", s.ID)
	if s.ParentID != "" {
		fmt.Fprintf(&b, "parent:  %s\n", s.ParentID)
	}
	if len(s.Files) > 0 {
		fmt.Fprintf(&b, "files:   %s\n", strings.Join(s.Files, ", "))
	}
	for _, m := range s.Messages {
		if m.Role == model.Context && !o.Context {
			continue
		}
		label := strings.ToUpper(string(m.Role))
		if c := clock(m.Time); c != "" {
			label += " " + c
		}
		fmt.Fprintf(&b, "\n── %s %s\n", label, strings.Repeat("─", max(0, 60-len(label))))
		if o.Reasoning && strings.TrimSpace(m.Reasoning) != "" {
			fmt.Fprintf(&b, "%s\n", indent("(thinking) "+strings.TrimSpace(m.Reasoning), ""))
		}
		if strings.TrimSpace(m.Text) != "" {
			fmt.Fprintf(&b, "%s\n", strings.TrimSpace(m.Text))
		}
		for _, c := range m.ToolCalls {
			status := ""
			if c.IsError {
				status = " (failed)"
			}
			fmt.Fprintf(&b, "  ▸ %s%s %s\n", c.Name, status, oneLine(shorten(prettyInput(c.Input), 200)))
			if out, cut := clip(c.Output, o.ToolLines); out != "" {
				b.WriteString(indent(out, "    │ "))
				b.WriteString("\n")
				if cut > 0 {
					fmt.Fprintf(&b, "    │ … %d more lines\n", cut)
				}
			}
		}
	}
	return b.String()
}

// clip keeps the first n lines of s and reports how many were cut.
func clip(s string, n int) (string, int) {
	s = strings.TrimRight(s, "\n")
	if s == "" || n == 0 {
		return "", 0
	}
	if n < 0 {
		return s, 0
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s, 0
	}
	return strings.Join(lines[:n], "\n"), len(lines) - n
}

// fence wraps text in a code fence longer than any backtick run inside it,
// so session content can't break out of the block.
func fence(text, lang string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + lang + "\n" + strings.TrimRight(text, "\n") + "\n" + f
}

// inlineCode wraps s in backticks (doubling up if s contains one), with an
// optional prefix and suffix, or returns "" for an empty s.
func inlineCode(s, pre, post string) string {
	if s == "" {
		return ""
	}
	tick := "`"
	if strings.Contains(s, "`") {
		tick = "`` "
		return pre + tick + s + " ``" + post
	}
	return pre + tick + s + tick + post
}

func prettyInput(in string) string { return strings.TrimSpace(in) }

func inputLang(in string) string {
	t := strings.TrimSpace(in)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return "json"
	}
	return ""
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
