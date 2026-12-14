package model

import (
	"strings"
	"testing"
	"time"
)

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{
		"/home/dev/acme-api":     "acme-api",
		"/home/dev/acme-api/":    "acme-api",
		`C:\Users\dev\acme-web`:  "acme-web",
		`C:\Users\dev\acme-web\`: "acme-web",
		"acme":                   "acme",
		"":                       "",
	} {
		if got := BaseName(in); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTitleFrom(t *testing.T) {
	if got := TitleFrom("  fix the bug\nmore detail"); got != "fix the bug" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("é", 200)
	got := TitleFrom(long)
	if n := len([]rune(got)); n != maxTitle {
		t.Errorf("title has %d runes, want %d", n, maxTitle)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("long title should end with an ellipsis: %q", got)
	}
}

func TestFinishAndTouch(t *testing.T) {
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	s := &Session{CWD: `C:\work\proj`}
	s.Touch(t2)
	s.Touch(time.Time{})
	s.Touch(t1)
	s.Messages = []Message{
		{Role: Context, Text: "<environment_context>"},
		{Role: User, Text: "first prompt\nsecond line"},
	}
	s.AddFile("a.go")
	s.AddFile("a.go")
	s.AddFile("")
	s.Finish()
	if s.Project != "proj" || s.Title != "first prompt" {
		t.Errorf("project %q title %q", s.Project, s.Title)
	}
	if !s.Started.Equal(t1) || !s.Ended.Equal(t2) {
		t.Errorf("started %v ended %v", s.Started, s.Ended)
	}
	if len(s.Files) != 1 {
		t.Errorf("files %v", s.Files)
	}
}
