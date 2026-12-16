package sources

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEachLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.jsonl")
	long := strings.Repeat("x", 3*1024*1024) // longer than bufio.Scanner's default limit
	content := "one\n\n  \r\n" + long + "\nlast-no-newline"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var nums []int
	var got []string
	err := EachLine(path, func(n int, line []byte) {
		nums = append(nums, n)
		got = append(got, string(line))
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != "one" || got[1] != long || got[2] != "last-no-newline" {
		t.Fatalf("got %d lines", len(got))
	}
	if nums[0] != 1 || nums[1] != 4 || nums[2] != 5 {
		t.Errorf("line numbers %v, want [1 4 5]", nums)
	}
}

func TestWalkMissingRoot(t *testing.T) {
	files, err := Walk(filepath.Join(t.TempDir(), "nope"), func(string, fs.DirEntry) bool { return true })
	if err != nil || files != nil {
		t.Fatalf("files %v err %v", files, err)
	}
}

func TestHomeDir(t *testing.T) {
	t.Setenv("TRAILVAULT_TEST_HOME", "/somewhere")
	if got, _ := HomeDir("TRAILVAULT_TEST_HOME", ".x"); got != "/somewhere" {
		t.Errorf("got %q", got)
	}
	t.Setenv("TRAILVAULT_TEST_HOME", "")
	got, err := HomeDir("TRAILVAULT_TEST_HOME", ".x")
	if err != nil {
		t.Skip("no home directory:", err)
	}
	if filepath.Base(got) != ".x" {
		t.Errorf("got %q", got)
	}
}

func TestParseTime(t *testing.T) {
	if got := ParseTime("2026-11-02T10:15:03.120Z"); got.Year() != 2026 || got.Nanosecond() != 120e6 {
		t.Errorf("got %v", got)
	}
	if got := ParseTime("2026-11-02T15:45:03+05:30"); got.Hour() != 10 || got.Location().String() != "UTC" {
		t.Errorf("offset not converted to UTC: %v", got)
	}
	for _, bad := range []string{"", "not-a-timestamp", "2026-11-02"} {
		if !ParseTime(bad).IsZero() {
			t.Errorf("ParseTime(%q) should be zero", bad)
		}
	}
}
