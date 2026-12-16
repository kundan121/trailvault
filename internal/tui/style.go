package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/kundan121/trailvault/internal/index"
)

var styles = struct {
	title, selTitle, marker, dim, match, err, status lipgloss.Style
}{
	title:    lipgloss.NewStyle(),
	selTitle: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#5a3fc0", Dark: "#b4a3ff"}),
	marker:   lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#5a3fc0", Dark: "#b4a3ff"}),
	dim:      lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#6b6b6b", Dark: "#8a8a8a"}),
	match:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.AdaptiveColor{Light: "#a15c00", Dark: "#ffcf5c"}),
	err:      lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#b00020", Dark: "#ff6b6b"}),
	status:   lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Light: "#1b7f3b", Dark: "#7ee2a0"}),
}

// oneLine turns newlines and tabs into spaces.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// truncate cuts plain text to w terminal columns, ending with "…" if cut.
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= w {
		return s
	}
	return runewidth.Truncate(s, w, "…")
}

// padRight pads a possibly styled string with spaces to w columns.
func padRight(s string, w int) string {
	if n := lipgloss.Width(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// highlight renders a search snippet, styling the parts between the index
// match markers and cutting it to w columns.
func highlight(snippet string, w int) string {
	var b, run strings.Builder
	used, on := 0, false
	plain := strings.NewReplacer(index.SnippetStart, "", index.SnippetEnd, "").Replace(snippet)
	limit := w
	if runewidth.StringWidth(plain) > w {
		limit = w - 1 // room for "…"
	}
	flush := func() {
		if run.Len() == 0 {
			return
		}
		if on {
			b.WriteString(styles.match.Render(run.String()))
		} else {
			b.WriteString(styles.dim.Render(run.String()))
		}
		run.Reset()
	}
	for _, r := range snippet {
		switch string(r) {
		case index.SnippetStart:
			flush()
			on = true
			continue
		case index.SnippetEnd:
			flush()
			on = false
			continue
		}
		rw := runewidth.RuneWidth(r)
		if used+rw > limit {
			run.WriteString("…")
			break
		}
		run.WriteRune(r)
		used += rw
	}
	flush()
	return b.String()
}
