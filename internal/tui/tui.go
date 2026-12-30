// Package tui is the interactive session browser: a search box, a result
// list and a preview of the selected session, with a full-screen reader.
//
// It talks to the rest of the program through Backend so tests can run it
// against a fixture index without a terminal.
package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kundan121/trailvault/internal/filter"
	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/render"
)

// Backend is what the TUI needs from the rest of the program.
type Backend struct {
	Search func(index.Query) ([]index.Hit, error)
	// Load reads the full session behind a hit.
	Load func(index.Hit) (*model.Session, error)
	// Export writes the session somewhere (redacted Markdown in the real
	// program) and returns a short message for the status line.
	Export func(*model.Session) (string, error)
	// Now is the clock for since: filters; nil means time.Now.
	Now func() time.Time
}

const (
	// debounce is how long typing has to pause before a search runs.
	debounce = 120 * time.Millisecond
	// searchLimit caps the result list.
	searchLimit = 200
	// rowHeight is the number of lines per result in the list.
	rowHeight = 3
	// splitWidth is the narrowest terminal that gets a preview pane.
	splitWidth = 90
)

type mode int

const (
	listMode mode = iota
	readMode
)

// Messages.
type (
	searchTickMsg struct{ seq int }
	resultsMsg    struct {
		seq  int
		hits []index.Hit
		err  error
	}
	loadedMsg struct {
		id  string
		s   *model.Session
		err error
	}
	exportedMsg struct {
		msg string
		err error
	}
)

// Model is the Bubble Tea model.
type Model struct {
	be    Backend
	input textinput.Model

	hits     []index.Hit
	cursor   int
	top      int // first visible row
	seq      int // number of the newest query typed
	shownSeq int // number of the query whose results are shown
	searched bool
	queryErr error

	sessions map[string]*model.Session
	loadErrs map[string]error
	loading  map[string]bool
	// rendered caches wrapped preview text per session id for the current
	// preview width.
	rendered map[string]string

	preview    viewport.Model
	previewFor string
	reader     viewport.Model
	readerFor  string
	// open is the session shown in the reader. It's kept apart from the
	// list so a search finishing after enter can't swap it.
	open index.Hit

	mode          mode
	width, height int
	status        string
	help          bool
}

// New makes a model with query as the starting search text.
func New(be Backend, query string) Model {
	if be.Now == nil {
		be.Now = time.Now
	}
	in := textinput.New()
	in.Prompt = "search: "
	in.Placeholder = "words, agent:codex, project:name, since:7d"
	in.CharLimit = 256
	in.SetStyles(inputStyles())
	in.SetValue(query)
	in.Focus()
	preview, reader := viewport.New(), viewport.New()
	// Long lines are wrapped, so there's nothing to scroll sideways to.
	preview.SetHorizontalStep(0)
	reader.SetHorizontalStep(0)
	return Model{
		be:       be,
		input:    in,
		sessions: map[string]*model.Session{},
		loadErrs: map[string]error{},
		loading:  map[string]bool{},
		rendered: map[string]string{},
		preview:  preview,
		reader:   reader,
	}
}

// Init runs the first search straight away and asks the terminal for its
// background colour.
func (m Model) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, tea.RequestBackgroundColor, m.searchCmd(m.seq, m.input.Value()))
}

func (m Model) searchCmd(seq int, line string) tea.Cmd {
	search, now := m.be.Search, m.be.Now()
	return func() tea.Msg {
		q, perr := filter.Parse(line, now)
		q.Limit = searchLimit
		hits, err := search(q)
		if err == nil {
			err = perr
		}
		return resultsMsg{seq: seq, hits: hits, err: err}
	}
}

func (m Model) loadCmd(h index.Hit) tea.Cmd {
	load := m.be.Load
	return func() tea.Msg {
		s, err := load(h)
		return loadedMsg{id: h.ID, s: s, err: err}
	}
}

func (m Model) exportCmd(h index.Hit) tea.Cmd {
	load, export := m.be.Load, m.be.Export
	cached := m.sessions[h.ID]
	return func() tea.Msg {
		s := cached
		if s == nil {
			var err error
			if s, err = load(h); err != nil {
				return exportedMsg{err: err}
			}
		}
		msg, err := export(s)
		return exportedMsg{msg: msg, err: err}
	}
}

// Update handles a message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
		return m, nil
	case tea.BackgroundColorMsg:
		styles = newStyles(msg.IsDark())
		return m, nil
	case tea.KeyPressMsg:
		if m.mode == readMode {
			return m.readKey(msg)
		}
		return m.listKey(msg)
	case tea.PasteMsg:
		m.status = ""
		if m.mode == readMode {
			return m, nil
		}
		return m.typed(msg)
	case searchTickMsg:
		if msg.seq != m.seq {
			return m, nil // more typing came after this one
		}
		return m, m.searchCmd(msg.seq, m.input.Value())
	case resultsMsg:
		if msg.seq < m.shownSeq {
			return m, nil // an older search finished late
		}
		m.shownSeq, m.searched = msg.seq, true
		m.hits, m.queryErr = msg.hits, msg.err
		m.cursor, m.top = 0, 0
		return m, m.selected()
	case loadedMsg:
		delete(m.loading, msg.id)
		if msg.err != nil {
			m.loadErrs[msg.id] = msg.err
		} else {
			m.sessions[msg.id] = msg.s
		}
		m.previewFor, m.readerFor = "", "" // force a refresh
		m.refresh()
		return m, nil
	case exportedMsg:
		if msg.err != nil {
			m.status = "export failed: " + msg.err.Error()
		} else {
			m.status = msg.msg
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m Model) listKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.status = ""
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		if m.input.Value() == "" {
			return m, tea.Quit
		}
		m.input.SetValue("")
		return m, m.queryChanged()
	case "up", "ctrl+p":
		return m, m.move(-1)
	case "down", "ctrl+n":
		return m, m.move(1)
	case "pgup":
		m.preview.HalfPageUp()
		return m, nil
	case "pgdown":
		m.preview.HalfPageDown()
		return m, nil
	case "enter":
		h, ok := m.current()
		if !ok {
			return m, nil
		}
		m.mode, m.help, m.open, m.readerFor = readMode, false, h, ""
		m.refresh()
		return m, m.ensureLoaded(h)
	case "ctrl+e":
		if h, ok := m.current(); ok {
			return m, m.exportCmd(h)
		}
		return m, nil
	}
	return m.typed(msg)
}

// typed hands a key press or paste to the search box, and searches again if
// the text changed.
func (m Model) typed(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != before {
		return m, tea.Batch(cmd, m.queryChanged())
	}
	return m, cmd
}

func (m Model) readKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.status = ""
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc", "q", "backspace", "left":
		m.mode = listMode
		return m, nil
	case "?":
		m.help = !m.help
		m.layout()
		return m, nil
	case "g", "home":
		m.reader.GotoTop()
		return m, nil
	case "G", "end":
		m.reader.GotoBottom()
		return m, nil
	case "e", "ctrl+e":
		return m, m.exportCmd(m.open)
	}
	var cmd tea.Cmd
	m.reader, cmd = m.reader.Update(msg)
	return m, cmd
}

// queryChanged starts the debounce timer for a new search.
func (m *Model) queryChanged() tea.Cmd {
	m.seq++
	seq := m.seq
	return tea.Tick(debounce, func(time.Time) tea.Msg { return searchTickMsg{seq: seq} })
}

func (m *Model) move(d int) tea.Cmd {
	if len(m.hits) == 0 {
		return nil
	}
	m.cursor = max(0, min(len(m.hits)-1, m.cursor+d))
	if rows := m.visibleRows(); m.cursor >= m.top+rows {
		m.top = m.cursor - rows + 1
	} else if m.cursor < m.top {
		m.top = m.cursor
	}
	return m.selected()
}

func (m Model) current() (index.Hit, bool) {
	if m.cursor < 0 || m.cursor >= len(m.hits) {
		return index.Hit{}, false
	}
	return m.hits[m.cursor], true
}

// selected refreshes the preview for the current hit and loads it if
// needed.
func (m *Model) selected() tea.Cmd {
	m.refresh()
	if h, ok := m.current(); ok {
		return m.ensureLoaded(h)
	}
	return nil
}

func (m *Model) ensureLoaded(h index.Hit) tea.Cmd {
	if m.sessions[h.ID] != nil || m.loadErrs[h.ID] != nil || m.loading[h.ID] {
		return nil
	}
	m.loading[h.ID] = true
	return m.loadCmd(h)
}

// layout sizes the panes after a resize.
func (m *Model) layout() {
	_, pw := m.paneWidths()
	m.input.SetWidth(max(10, m.width-len(m.input.Prompt)-24))
	bodyH := max(1, m.height-2)
	if pw != m.preview.Width() {
		m.rendered = map[string]string{}
	}
	m.preview.SetWidth(pw)
	m.preview.SetHeight(bodyH)
	m.reader.SetWidth(m.width)
	m.reader.SetHeight(max(1, m.height-2-m.helpHeight()))
	if rows := m.visibleRows(); m.cursor >= m.top+rows {
		m.top = m.cursor - rows + 1
	}
	m.previewFor, m.readerFor = "", ""
	m.refresh()
}

// paneWidths returns the list width and the preview width (0 if the
// terminal is too narrow for a preview).
func (m Model) paneWidths() (int, int) {
	if m.width < splitWidth {
		return m.width, 0
	}
	lw := m.width * 2 / 5
	return lw, m.width - lw - 1 // 1 column for the divider
}

func (m Model) visibleRows() int { return max(1, (m.height-2)/rowHeight) }

func (m Model) helpHeight() int {
	if m.help {
		return len(readHelp)
	}
	return 0
}

// refresh puts the current session's text into the preview and reader.
func (m *Model) refresh() {
	if m.mode == readMode && m.reader.Width() > 0 && m.readerFor != m.open.ID {
		m.reader.SetContent(m.sessionText(m.open, m.reader.Width(), false))
		m.reader.GotoTop()
		if m.sessions[m.open.ID] != nil || m.loadErrs[m.open.ID] != nil {
			m.readerFor = m.open.ID
		}
	}
	h, ok := m.current()
	if !ok {
		m.preview.SetContent("")
		m.previewFor = ""
		return
	}
	if m.preview.Width() > 0 && m.previewFor != h.ID {
		m.preview.SetContent(m.sessionText(h, m.preview.Width(), true))
		m.preview.GotoTop()
		if m.sessions[h.ID] != nil || m.loadErrs[h.ID] != nil {
			m.previewFor = h.ID
		}
	}
}

func (m *Model) sessionText(h index.Hit, width int, short bool) string {
	if err := m.loadErrs[h.ID]; err != nil {
		return styles.err.Render("Can't read this session: " + err.Error())
	}
	s := m.sessions[h.ID]
	if s == nil {
		return styles.dim.Render("Loading…")
	}
	if short {
		if txt, ok := m.rendered[h.ID]; ok {
			return txt
		}
	}
	opts := render.DefaultOptions
	if short {
		opts = render.Options{ToolLines: 6}
	}
	txt := lipgloss.NewStyle().Width(width).Render(render.Text(s, opts))
	if short {
		m.rendered[h.ID] = txt
	}
	return txt
}

// View draws the screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.screen())
	v.AltScreen = true
	return v
}

func (m Model) screen() string {
	if m.width == 0 {
		return ""
	}
	if m.mode == readMode {
		return m.readView()
	}
	return m.listView()
}

func (m Model) listView() string {
	lw, pw := m.paneWidths()
	bodyH := max(1, m.height-2)

	count := ""
	switch {
	case !m.searched:
		count = "searching…"
	case len(m.hits) == searchLimit:
		count = fmt.Sprintf("%d+ sessions", searchLimit)
	case len(m.hits) == 1:
		count = "1 session"
	default:
		count = fmt.Sprintf("%d sessions", len(m.hits))
	}
	header := m.input.View()
	header = padRight(header, m.width-lipgloss.Width(count)-1) + " " + styles.dim.Render(count)

	list := m.listBody(lw, bodyH)
	body := list
	if pw > 0 {
		divider := styles.dim.Render(strings.TrimRight(strings.Repeat("│\n", bodyH), "\n"))
		pv := lipgloss.NewStyle().Width(pw).Height(bodyH).MaxHeight(bodyH).Render(m.preview.View())
		body = lipgloss.JoinHorizontal(lipgloss.Top, list, divider, pv)
	}

	footer := m.footer("↑/↓ move · enter read · ctrl+e export .md · pgup/pgdn scroll preview · esc clear/quit")
	return header + "\n" + body + "\n" + footer
}

func (m Model) listBody(width, height int) string {
	var lines []string
	switch {
	case m.queryErr != nil && len(m.hits) == 0:
		lines = append(lines, styles.err.Render(truncate(m.queryErr.Error(), width)))
	case m.searched && len(m.hits) == 0 && strings.TrimSpace(m.input.Value()) == "":
		lines = append(lines, "No sessions in the index yet.", styles.dim.Render("Run \"trailvault index\", or check --claude-dir / --codex-dir."))
	case m.searched && len(m.hits) == 0:
		lines = append(lines, styles.dim.Render("No matches."))
	}
	end := min(len(m.hits), m.top+m.visibleRows())
	for i := m.top; i < end; i++ {
		lines = append(lines, m.row(m.hits[i], i == m.cursor, width)...)
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	for i := range lines {
		lines[i] = padRight(lines[i], width)
	}
	return strings.Join(lines[:height], "\n")
}

func (m Model) row(h index.Hit, selected bool, width int) []string {
	title := h.Title
	if title == "" {
		title = "(untitled)"
	}
	marker, ts := "  ", styles.title
	if selected {
		marker, ts = styles.marker.Render("▌")+" ", styles.selTitle
	}
	when := "-"
	if !h.Started.IsZero() {
		when = h.Started.Local().Format("2006-01-02 15:04")
	}
	project := h.Project
	if project == "" {
		project = "-"
	}
	meta := fmt.Sprintf("%s · %s · %s", h.Agent, project, when)
	third := ""
	if h.Snippet != "" {
		third = highlight(oneLine(h.Snippet), width-2)
	} else {
		third = styles.dim.Render(truncate(fmt.Sprintf("%d messages", h.Messages), width-2))
	}
	return []string{
		marker + ts.Render(truncate(oneLine(title), width-2)),
		"  " + styles.dim.Render(truncate(meta, width-2)),
		"  " + third,
	}
}

func (m Model) readView() string {
	title := m.open.Title
	if title == "" {
		title = "(untitled)"
	}
	pct := fmt.Sprintf("%3.0f%%", m.reader.ScrollPercent()*100)
	header := styles.selTitle.Render(truncate(oneLine(title), m.width-6)) + " " + styles.dim.Render(pct)
	out := header + "\n" + m.reader.View()
	if m.help {
		out += "\n" + styles.dim.Render(strings.Join(readHelp, "\n"))
	}
	return out + "\n" + m.footer("↑/↓ scroll · space/b page · g/G top/end · e export .md · ? keys · q back")
}

var readHelp = []string{
	"  ↑/k ↓/j      scroll a line",
	"  space/b      page down / up",
	"  d/u          half page down / up",
	"  g/G          top / end",
	"  e            export as Markdown (secrets redacted)",
	"  q/esc        back to the list",
}

func (m Model) footer(keys string) string {
	if m.status != "" {
		return styles.status.Render(truncate(m.status, m.width))
	}
	if m.queryErr != nil && len(m.hits) > 0 {
		return styles.err.Render(truncate(m.queryErr.Error(), m.width))
	}
	return styles.dim.Render(truncate(keys, m.width))
}
