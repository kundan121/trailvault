package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"

	"github.com/kundan121/trailvault/internal/index"
)

type styleSet struct {
	title, selTitle, marker, dim, match, err, status lipgloss.Style
}

// styles start out for a dark background. Update replaces them once the
// terminal says what its background is.
var styles = newStyles(true)

func newStyles(isDark bool) styleSet {
	pick := lipgloss.LightDark(isDark)
	fg := func(light, dark string) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(pick(lipgloss.Color(light), lipgloss.Color(dark)))
	}
	return styleSet{
		title:    lipgloss.NewStyle(),
		selTitle: fg("#5a3fc0", "#b4a3ff").Bold(true),
		marker:   fg("#5a3fc0", "#b4a3ff"),
		dim:      fg("#6b6b6b", "#8a8a8a"),
		match:    fg("#a15c00", "#ffcf5c").Bold(true),
		err:      fg("#b00020", "#ff6b6b"),
		status:   fg("#1b7f3b", "#7ee2a0"),
	}
}

// inputStyles keeps the prompt and cursor in the terminal's own colour; the
// Bubbles defaults would grey them.
func inputStyles() textinput.Styles {
	s := textinput.DefaultDarkStyles()
	s.Focused.Prompt = lipgloss.NewStyle()
	s.Cursor.Color = lipgloss.NoColor{}
	return s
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
