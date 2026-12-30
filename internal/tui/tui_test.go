package tui

import (
	"bytes"
	"errors"
	"image/color"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/teatest/v2"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources"
	"github.com/kundan121/trailvault/internal/sources/claudecode"
	"github.com/kundan121/trailvault/internal/sources/codex"
)

// fixtureBackend indexes the synthetic fixtures into a temp database.
func fixtureBackend(t *testing.T) (Backend, *[]string) {
	t.Helper()
	ix, err := index.Open(filepath.Join(t.TempDir(), "idx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	if _, err := ix.Update([]index.Root{
		{Source: claudecode.Source{}, Dir: fixtures.ClaudeHome()},
		{Source: codex.Source{}, Dir: fixtures.CodexHome()},
	}); err != nil {
		t.Fatal(err)
	}
	srcs := map[model.Agent]sources.Source{model.ClaudeCode: claudecode.Source{}, model.Codex: codex.Source{}}
	var mu sync.Mutex
	var exported []string
	return Backend{
		Search: ix.Search,
		Load: func(h index.Hit) (*model.Session, error) {
			s, _, err := srcs[h.Agent].Parse(h.Path)
			return s, err
		},
		Export: func(s *model.Session) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			exported = append(exported, s.ID)
			return "exported " + s.ID, nil
		},
	}, &exported
}

// screen collects everything the program writes. teatest.WaitFor consumes
// the output it reads, so two strings drawn in the same frame would make
// the second wait miss; screen keeps it all and searches forward from the
// previous match instead.
type screen struct {
	mu   sync.Mutex
	buf  []byte
	mark int
}

func watch(t *testing.T, tm *teatest.TestModel) *screen {
	s := &screen{}
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		r, b := tm.Output(), make([]byte, 4096)
		for {
			n, err := r.Read(b)
			s.mu.Lock()
			s.buf = append(s.buf, b[:n]...)
			s.mu.Unlock()
			if err != nil || n == 0 {
				select {
				case <-done:
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
		}
	}()
	return s
}

func (s *screen) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if i := bytes.Index(s.buf[s.mark:], []byte(want)); i >= 0 {
			s.mark += i
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	s.mu.Lock()
	tail := s.buf[s.mark:]
	if len(tail) > 2000 {
		tail = tail[len(tail)-2000:]
	}
	s.mu.Unlock()
	t.Fatalf("%q not drawn within 10s; output since last match ends with:\n%q", want, tail)
}
func TestBrowseSearchReadExport(t *testing.T) {
	be, exported := fixtureBackend(t)
	tm := teatest.NewTestModel(t, New(be, ""), teatest.WithInitialTermSize(120, 40))
	scr := watch(t, tm)

	// Empty query lists everything, newest first, with a preview.
	scr.waitFor(t, "7 sessions")

	tm.Type("rate limiter")
	scr.waitFor(t, "1 session")
	// The preview pane shows the selected session once it's loaded.
	scr.waitFor(t, "session: 019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11")

	tm.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	scr.waitFor(t, "q back")
	tm.Type("e")
	scr.waitFor(t, "exported 019a4c2e")
	tm.Type("q")
	scr.waitFor(t, "enter read")

	tm.Send(ctrl('c'))
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
	m := tm.FinalModel(t).(Model)
	if m.mode != listMode || len(m.hits) != 1 || m.hits[0].ID != "019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11" {
		t.Errorf("final state: mode %v, hits %v", m.mode, m.hits)
	}
	if len(*exported) != 1 {
		t.Errorf("exported %v", *exported)
	}
}

func TestFilterTokens(t *testing.T) {
	be, _ := fixtureBackend(t)
	tm := teatest.NewTestModel(t, New(be, "agent:codex"), teatest.WithInitialTermSize(120, 40))
	scr := watch(t, tm)
	scr.waitFor(t, "3 sessions")
	tm.Type(" since:soon")
	scr.waitFor(t, "bad since")
	tm.Send(ctrl('c'))
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
	m := tm.FinalModel(t).(Model)
	for _, h := range m.hits {
		if h.Agent != model.Codex {
			t.Errorf("non-codex hit %s", h.ID)
		}
	}
}

// press is a typed character, ctrl the same key with Control held.
func press(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Text: string(r)} }

func ctrl(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl} }

// fake is a backend with canned hits.
func fake(n int) Backend {
	hits := make([]index.Hit, n)
	for i := range hits {
		hits[i] = index.Hit{ID: string(rune('a'+i)) + "-id", Title: "session " + string(rune('a'+i)), Agent: model.Codex}
	}
	return Backend{
		Search: func(index.Query) ([]index.Hit, error) { return hits, nil },
		Load: func(h index.Hit) (*model.Session, error) {
			return &model.Session{ID: h.ID, Title: h.Title, Agent: h.Agent}, nil
		},
		Export: func(*model.Session) (string, error) { return "", errors.New("disk full") },
	}
}

func send(m Model, msgs ...tea.Msg) Model {
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func results(seq int, b Backend) resultsMsg {
	hits, _ := b.Search(index.Query{})
	return resultsMsg{seq: seq, hits: hits}
}

func TestStaleResultsIgnored(t *testing.T) {
	be := fake(3)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 120, Height: 30})
	m = send(m, press('x'), press('y'))
	if m.seq != 2 {
		t.Fatalf("seq %d after two keys", m.seq)
	}
	// A tick for the first key is dropped; only the latest one searches.
	if _, cmd := m.Update(searchTickMsg{seq: 1}); cmd != nil {
		t.Error("stale tick started a search")
	}
	if _, cmd := m.Update(searchTickMsg{seq: 2}); cmd == nil {
		t.Error("latest tick didn't search")
	}
	m = send(m, results(2, be))
	m = send(m, resultsMsg{seq: 1, hits: nil}) // older search finishing late
	if len(m.hits) != 3 {
		t.Errorf("late results replaced newer ones: %d hits", len(m.hits))
	}
}

// A search that finishes after enter must not change the open session.
func TestLateResultsKeepReaderSession(t *testing.T) {
	be := fake(2) // a-id, b-id
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 120, Height: 30}, results(0, be))
	m = send(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m = send(m, press('x')) // starts search seq 1
	m = send(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = send(m, loadedMsg{id: "b-id", s: &model.Session{ID: "b-id", Title: "session b"}})
	m = send(m, resultsMsg{seq: 1, hits: []index.Hit{{ID: "c-id", Title: "session c"}}})
	if m.mode != readMode || m.open.ID != "b-id" {
		t.Fatalf("mode %v, open %q", m.mode, m.open.ID)
	}
	if v := m.screen(); !strings.Contains(v, "session b") || strings.Contains(v, "session c") {
		t.Errorf("reader shows the wrong session:\n%s", v)
	}
	var got string
	m.be.Export = func(s *model.Session) (string, error) { got = s.ID; return "ok", nil }
	_, cmd := m.Update(press('e'))
	cmd()
	if got != "b-id" {
		t.Errorf("exported %q, want b-id", got)
	}
	// Back in the list, the newer results are there.
	m = send(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if len(m.hits) != 1 || m.hits[0].ID != "c-id" {
		t.Errorf("list hits %v", m.hits)
	}
}

func TestCursorAndScroll(t *testing.T) {
	be := fake(20)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 120, Height: 11}, results(0, be)) // 3 rows visible
	up, down := tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyDown}
	m = send(m, up)
	if m.cursor != 0 {
		t.Errorf("cursor %d above the top", m.cursor)
	}
	for range 5 {
		m = send(m, down)
	}
	if m.cursor != 5 || m.top != 3 {
		t.Errorf("cursor %d top %d, want 5 and 3", m.cursor, m.top)
	}
	for range 30 {
		m = send(m, down)
	}
	if m.cursor != 19 {
		t.Errorf("cursor %d past the end", m.cursor)
	}
	if v := m.screen(); !strings.Contains(v, "session t") || strings.Contains(v, "session a\n") {
		t.Errorf("view doesn't follow the cursor:\n%s", v)
	}
}

func TestNarrowHasNoPreview(t *testing.T) {
	be := fake(2)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 60, Height: 20}, results(0, be))
	if _, pw := m.paneWidths(); pw != 0 || strings.Contains(m.screen(), "│") {
		t.Error("narrow terminal should not split")
	}
	m = send(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	if _, pw := m.paneWidths(); pw == 0 {
		t.Error("wide terminal should split")
	}
}

func TestEscClearsThenQuits(t *testing.T) {
	m := send(New(fake(1), "auth"), tea.WindowSizeMsg{Width: 100, Height: 20})
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.input.Value() != "" || cmd == nil {
		t.Fatalf("first esc should clear the query and search again (value %q)", m.input.Value())
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil {
		t.Fatal("second esc should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("second esc didn't quit")
	}
}

func TestExportErrorShown(t *testing.T) {
	be := fake(1)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 100, Height: 20}, results(0, be))
	_, cmd := m.Update(ctrl('e'))
	if cmd == nil {
		t.Fatal("ctrl+e did nothing")
	}
	m = send(m, cmd())
	if !strings.Contains(m.screen(), "export failed: disk full") {
		t.Errorf("error not shown:\n%s", m.screen())
	}
}

func TestEmptyIndexMessage(t *testing.T) {
	m := send(New(fake(0), ""), tea.WindowSizeMsg{Width: 100, Height: 20}, resultsMsg{seq: 0})
	if !strings.Contains(m.screen(), "trailvault index") {
		t.Errorf("no hint for an empty index:\n%s", m.screen())
	}
}

// Bubble Tea sends a paste as its own message, not as key presses.
func TestPasteSearches(t *testing.T) {
	m := send(New(fake(2), ""), tea.WindowSizeMsg{Width: 120, Height: 30})
	next, cmd := m.Update(tea.PasteMsg{Content: "rate limiter"})
	m = next.(Model)
	if m.input.Value() != "rate limiter" || m.seq != 1 || cmd == nil {
		t.Fatalf("value %q, seq %d after a paste", m.input.Value(), m.seq)
	}
	m = send(m, results(1, fake(2)), tea.KeyPressMsg{Code: tea.KeyEnter}, tea.PasteMsg{Content: "x"})
	if m.input.Value() != "rate limiter" || m.seq != 1 {
		t.Errorf("paste in the reader changed the query to %q", m.input.Value())
	}
}

func TestBackgroundColorPicksStyles(t *testing.T) {
	defer func() { styles = newStyles(true) }()
	dim := func() string { return styles.dim.Render("x") }
	dark := dim()
	send(New(fake(0), ""), tea.BackgroundColorMsg{Color: color.White})
	if dim() == dark {
		t.Error("light background kept the dark colours")
	}
	send(New(fake(0), ""), tea.BackgroundColorMsg{Color: color.Black})
	if dim() != dark {
		t.Error("dark background didn't restore the dark colours")
	}
}

func TestHighlight(t *testing.T) {
	got := highlight("a "+index.SnippetStart+"match"+index.SnippetEnd+" b", 40)
	if strings.ContainsAny(got, index.SnippetStart+index.SnippetEnd) || !strings.Contains(got, "match") {
		t.Errorf("got %q", got)
	}
	if got := stripANSI(highlight(strings.Repeat("x", 100), 10)); got != strings.Repeat("x", 9)+"…" {
		t.Errorf("cut: %q", got)
	}
	if got := stripANSI(highlight(strings.Repeat("x", 10), 10)); got != strings.Repeat("x", 10) {
		t.Errorf("exact width shouldn't be cut: %q", got)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '\x1b':
			in = true
		case in && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}
