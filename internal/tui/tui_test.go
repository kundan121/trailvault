package tui

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"

	"github.com/kundan121/agenttrail/internal/fixtures"
	"github.com/kundan121/agenttrail/internal/index"
	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources"
	"github.com/kundan121/agenttrail/internal/sources/claudecode"
	"github.com/kundan121/agenttrail/internal/sources/codex"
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

func waitFor(t *testing.T, tm *teatest.TestModel, want string) {
	t.Helper()
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		return bytes.Contains(b, []byte(want))
	}, teatest.WithDuration(10*time.Second), teatest.WithCheckInterval(20*time.Millisecond))
}

func TestBrowseSearchReadExport(t *testing.T) {
	be, exported := fixtureBackend(t)
	tm := teatest.NewTestModel(t, New(be, ""), teatest.WithInitialTermSize(120, 40))

	// Empty query lists everything, newest first, with a preview.
	waitFor(t, tm, "7 sessions")

	tm.Type("rate limiter")
	waitFor(t, tm, "1 session")
	// The preview pane shows the selected session once it's loaded.
	waitFor(t, tm, "session: 019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11")

	tm.Send(tea.KeyMsg{Type: tea.KeyEnter})
	waitFor(t, tm, "q back")
	tm.Type("e")
	waitFor(t, tm, "exported 019a4c2e")
	tm.Type("q")
	waitFor(t, tm, "enter read")

	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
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
	waitFor(t, tm, "3 sessions")
	tm.Type(" since:soon")
	waitFor(t, tm, "bad since")
	tm.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
	m := tm.FinalModel(t).(Model)
	for _, h := range m.hits {
		if h.Agent != model.Codex {
			t.Errorf("non-codex hit %s", h.ID)
		}
	}
}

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
	m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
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

func TestCursorAndScroll(t *testing.T) {
	be := fake(20)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 120, Height: 11}, results(0, be)) // 3 rows visible
	up, down := tea.KeyMsg{Type: tea.KeyUp}, tea.KeyMsg{Type: tea.KeyDown}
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
	if v := m.View(); !strings.Contains(v, "session t") || strings.Contains(v, "session a\n") {
		t.Errorf("view doesn't follow the cursor:\n%s", v)
	}
}

func TestNarrowHasNoPreview(t *testing.T) {
	be := fake(2)
	m := send(New(be, ""), tea.WindowSizeMsg{Width: 60, Height: 20}, results(0, be))
	if _, pw := m.paneWidths(); pw != 0 || strings.Contains(m.View(), "│") {
		t.Error("narrow terminal should not split")
	}
	m = send(m, tea.WindowSizeMsg{Width: 120, Height: 20})
	if _, pw := m.paneWidths(); pw == 0 {
		t.Error("wide terminal should split")
	}
}

func TestEscClearsThenQuits(t *testing.T) {
	m := send(New(fake(1), "auth"), tea.WindowSizeMsg{Width: 100, Height: 20})
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.input.Value() != "" || cmd == nil {
		t.Fatalf("first esc should clear the query and search again (value %q)", m.input.Value())
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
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
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlE})
	if cmd == nil {
		t.Fatal("ctrl+e did nothing")
	}
	m = send(m, cmd())
	if !strings.Contains(m.View(), "export failed: disk full") {
		t.Errorf("error not shown:\n%s", m.View())
	}
}

func TestEmptyIndexMessage(t *testing.T) {
	m := send(New(fake(0), ""), tea.WindowSizeMsg{Width: 100, Height: 20}, resultsMsg{seq: 0})
	if !strings.Contains(m.View(), "agenttrail index") {
		t.Errorf("no hint for an empty index:\n%s", m.View())
	}
}

func TestHighlight(t *testing.T) {
	got := highlight("a "+index.SnippetStart+"match"+index.SnippetEnd+" b", 40)
	if strings.ContainsAny(got, index.SnippetStart+index.SnippetEnd) || !strings.Contains(got, "match") {
		t.Errorf("got %q", got)
	}
	if w := len([]rune(stripANSI(highlight(strings.Repeat("x", 100), 10)))); w != 10 {
		t.Errorf("width %d, want 10", w)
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
