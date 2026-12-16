package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/index"
	tsync "github.com/kundan121/trailvault/internal/sync"
)

// TestMain points TRAILVAULT_HOME at a temp dir so no test reads or writes
// the real trailvault home (index and tui now also index synced sessions).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "trailvault-home-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("TRAILVAULT_HOME", dir)
	code := m.Run()
	_ = os.RemoveAll(dir) // the temp dir this test made
	os.Exit(code)
}

func TestSyncCommands(t *testing.T) {
	shared := t.TempDir()
	homeA, homeB := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	empty := t.TempDir()

	// Machine A: set up with a new key and push the fixtures.
	t.Setenv("TRAILVAULT_HOME", homeA)
	code, _, errs := runCmd(t, "sync", "push")
	if code != 1 || !strings.Contains(errs, "sync init") {
		t.Fatalf("push before init: %d %q", code, errs)
	}
	code, out, errs := runCmd(t, "sync", "init", "--folder", shared, "--name", "laptop")
	if code != 0 || !strings.Contains(out, "made a new key age1") {
		t.Fatalf("init A: %d\n%s\n%s", code, out, errs)
	}
	if code, _, errs = runCmd(t, "sync", "init", "--folder", shared); code != 1 || !strings.Contains(errs, "already set up") {
		t.Fatalf("second init: %d %q", code, errs)
	}
	code, out, errs = runCmd(t, "sync", "push", "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome())
	if code != 0 || !strings.Contains(out, "pushed 7 sessions in 1 bundles") {
		t.Fatalf("push A: %d\n%s\n%s", code, out, errs)
	}
	code, out, _ = runCmd(t, "sync", "push", "--json", "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome())
	var pres tsync.PushResult
	if code != 0 || json.Unmarshal([]byte(out), &pres) != nil || pres.Sent != 0 || pres.Unchanged != 7 {
		t.Fatalf("second push: %d %s", code, out)
	}

	// Machine B: join with A's key, remap A's Windows paths, pull, search.
	t.Setenv("TRAILVAULT_HOME", homeB)
	code, out, errs = runCmd(t, "sync", "init", "--folder", shared, "--name", "workstation",
		"--identity", filepath.Join(homeA, "identity.txt"), "--remap", `C:\Users\dev=/home/dev`)
	if code != 0 || !strings.Contains(out, "using key age1") {
		t.Fatalf("init B: %d\n%s\n%s", code, out, errs)
	}
	db := filepath.Join(t.TempDir(), "b.db")
	code, out, errs = runCmd(t, "sync", "pull", "--db", db, "--claude-dir", empty, "--codex-dir", empty)
	if code != 0 || !strings.Contains(out, "pulled 7 sessions from 1 bundles (laptop)") {
		t.Fatalf("pull B: %d\n%s\n%s", code, out, errs)
	}
	code, out, _ = runCmd(t, "sync", "pull", "--db", db, "--claude-dir", empty, "--codex-dir", empty)
	if code != 0 || !strings.Contains(out, "nothing new") {
		t.Fatalf("second pull: %d %s", code, out)
	}

	code, out, errs = runCmd(t, "search", "--db", db, "--json", "auth bug")
	if code != 0 {
		t.Fatalf("search on B: %d %s", code, errs)
	}
	var hits []index.Hit
	if err := json.Unmarshal([]byte(out), &hits); err != nil || len(hits) == 0 {
		t.Fatalf("search on B found nothing: %s %v", out, err)
	}
	if !strings.HasPrefix(hits[0].Path, tsync.SyncedDir(homeB)) {
		t.Fatalf("hit path %q is not a synced file", hits[0].Path)
	}

	// The Windows fixture's cwd was remapped.
	code, out, errs = runCmd(t, "search", "--db", db, "--json", "--agent", "claude")
	if code != 0 {
		t.Fatalf("list on B: %d %s", code, errs)
	}
	hits = nil
	_ = json.Unmarshal([]byte(out), &hits)
	remapped := false
	for _, h := range hits {
		if strings.HasPrefix(h.CWD, `C:\`) {
			t.Errorf("cwd %q not remapped", h.CWD)
		}
		if h.CWD == "/home/dev/acme-web" {
			remapped = true
		}
	}
	if !remapped {
		t.Errorf("no session with remapped cwd /home/dev/acme-web in %s", out)
	}

	// show reads the synced file.
	code, out, errs = runCmd(t, "show", "--db", db, "7c1e4b2a")
	if code != 0 || !strings.Contains(out, "auth bug") {
		t.Fatalf("show synced session: %d %s %s", code, out, errs)
	}

	code, out, _ = runCmd(t, "sync", "status")
	if code != 0 || !strings.Contains(out, "workstation") || !strings.Contains(out, ": 1") {
		t.Fatalf("status: %d %s", code, out)
	}

	// B never wrote anything to the store except under its own id, and
	// pushed nothing (it has no sessions of its own).
	code, out, _ = runCmd(t, "sync", "push", "--claude-dir", empty, "--codex-dir", empty)
	if code != 0 || !strings.Contains(out, "pushed 0 sessions in 0 bundles") {
		t.Fatalf("push B: %d %s", code, out)
	}
}

func TestSyncInitErrors(t *testing.T) {
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	tests := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"sync"}, 2, "Usage:"},
		{[]string{"sync", "nope"}, 2, `unknown sync command "nope"`},
		{[]string{"sync", "init"}, 2, "--folder"},
		{[]string{"sync", "init", "--folder", filepath.Join(t.TempDir(), "missing")}, 1, "is not a folder"},
		{[]string{"sync", "init", "--folder", t.TempDir(), "--remap", "nope"}, 2, "FROM=TO"},
		{[]string{"sync", "init", "--folder", t.TempDir(), "--passphrase", "--identity", "x"}, 1, "not both"},
		{[]string{"sync", "init", "--folder", t.TempDir(), "--git", "/x.git"}, 1, "not both"},
		{[]string{"sync", "init", "--git", "-x"}, 1, "bad git.url"},
		{[]string{"sync", "init", "--git", "/x.git", "--branch", "foo.lock"}, 1, "bad git.branch"},
		{[]string{"sync", "status"}, 1, "sync init"},
	}
	for _, tt := range tests {
		code, _, errs := runCmd(t, tt.args...)
		if code != tt.code || !strings.Contains(errs, tt.want) {
			t.Errorf("%v: code %d stderr %q, want %d and %q", tt.args, code, errs, tt.code, tt.want)
		}
	}
}

func TestSyncPassphrase(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("TRAILVAULT_PASSPHRASE", "short")
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	if code, _, errs := runCmd(t, "sync", "init", "--folder", shared, "--passphrase"); code != 1 || !strings.Contains(errs, "at least") {
		t.Fatalf("short passphrase: %d %q", code, errs)
	}
	t.Setenv("TRAILVAULT_PASSPHRASE", "a long enough passphrase")
	if code, out, errs := runCmd(t, "sync", "init", "--folder", shared, "--passphrase"); code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errs)
	}
	if code, out, errs := runCmd(t, "sync", "push", "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome()); code != 0 || !strings.Contains(out, "pushed 7") {
		t.Fatalf("push: %d %s %s", code, out, errs)
	}
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	if code, _, errs := runCmd(t, "sync", "init", "--folder", shared, "--passphrase"); code != 0 {
		t.Fatalf("init B: %s", errs)
	}
	// A wrong passphrase is tested in internal/sync with a cheap scrypt
	// setting; here each scrypt run costs about a second.
	empty := t.TempDir()
	db := filepath.Join(t.TempDir(), "x.db")
	if code, out, errs := runCmd(t, "sync", "pull", "--db", db, "--claude-dir", empty, "--codex-dir", empty); code != 0 || !strings.Contains(out, "pulled 7") {
		t.Fatalf("pull: %d %s %s", code, out, errs)
	}
}

func TestSyncPullSkipsBadBundle(t *testing.T) {
	shared := t.TempDir()
	empty := t.TempDir()
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	if code, _, errs := runCmd(t, "sync", "init", "--folder", shared, "--name", "a"); code != 0 {
		t.Fatal(errs)
	}
	homeA := os.Getenv("TRAILVAULT_HOME")
	if code, _, errs := runCmd(t, "sync", "push", "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome()); code != 0 {
		t.Fatal(errs)
	}
	junk := filepath.Join(shared, "trailvault-sync", "v1", "0000000000000000", "00000000000000000001-deadbeef.age")
	_ = os.MkdirAll(filepath.Dir(junk), 0o700)
	if err := os.WriteFile(junk, []byte("not an age file"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	if code, _, errs := runCmd(t, "sync", "init", "--folder", shared, "--identity", filepath.Join(homeA, "identity.txt")); code != 0 {
		t.Fatal(errs)
	}
	db := filepath.Join(t.TempDir(), "x.db")
	code, out, errs := runCmd(t, "sync", "pull", "--db", db, "--claude-dir", empty, "--codex-dir", empty)
	if code != 1 || !strings.Contains(out, "pulled 7 sessions") || !strings.Contains(errs, "skipped bundle 0000000000000000/") || !strings.Contains(errs, "tried again") {
		t.Fatalf("pull: %d\n%s\n%s", code, out, errs)
	}
	if code, out, _ := runCmd(t, "search", "--db", db, "auth bug"); code != 0 || !strings.Contains(out, "7c1e4b2a") {
		t.Fatalf("search after partial pull: %d %s", code, out)
	}
}

func TestSyncGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := filepath.Join(t.TempDir(), "vault.git")
	empty := t.TempDir()

	// init checks the repo can be reached and saves nothing if it can't.
	t.Setenv("TRAILVAULT_HOME", t.TempDir())
	if code, _, errs := runCmd(t, "sync", "init", "--git", repo); code != 1 || !strings.Contains(errs, "git fetch") {
		t.Fatalf("init with a missing repo: %d %q", code, errs)
	}
	if code, _, errs := runCmd(t, "sync", "status"); code != 1 || !strings.Contains(errs, "sync init") {
		t.Fatalf("config saved after a failed init: %d %q", code, errs)
	}

	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v %s", err, out)
	}
	homeA := filepath.Join(t.TempDir(), "a")
	t.Setenv("TRAILVAULT_HOME", homeA)
	code, out, errs := runCmd(t, "sync", "init", "--git", repo, "--name", "laptop")
	if code != 0 || !strings.Contains(out, "git "+repo+" (branch main)") {
		t.Fatalf("init A: %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = runCmd(t, "sync", "push", "--claude-dir", fixtures.ClaudeHome(), "--codex-dir", fixtures.CodexHome())
	if code != 0 || !strings.Contains(out, "pushed 7 sessions in 1 bundles") {
		t.Fatalf("push A: %d\n%s\n%s", code, out, errs)
	}

	t.Setenv("TRAILVAULT_HOME", filepath.Join(t.TempDir(), "b"))
	code, out, errs = runCmd(t, "sync", "init", "--git", repo, "--name", "workstation", "--identity", filepath.Join(homeA, "identity.txt"))
	if code != 0 || strings.Contains(errs, "no branch") {
		t.Fatalf("init B: %d\n%s\n%s", code, out, errs)
	}
	db := filepath.Join(t.TempDir(), "b.db")
	code, out, errs = runCmd(t, "sync", "pull", "--db", db, "--claude-dir", empty, "--codex-dir", empty)
	if code != 0 || !strings.Contains(out, "pulled 7 sessions from 1 bundles (laptop)") {
		t.Fatalf("pull B: %d\n%s\n%s", code, out, errs)
	}
	if code, out, _ := runCmd(t, "search", "--db", db, "auth bug"); code != 0 || !strings.Contains(out, "7c1e4b2a") {
		t.Fatalf("search on B: %d %s", code, out)
	}
	code, out, _ = runCmd(t, "sync", "status")
	if code != 0 || !strings.Contains(out, "store    git ") || !strings.Contains(out, "local copy") || !strings.Contains(out, ": 1") {
		t.Fatalf("status: %d %s", code, out)
	}

	// A mistyped --branch still sets up, but says the branch isn't there.
	t.Setenv("TRAILVAULT_HOME", filepath.Join(t.TempDir(), "c"))
	code, _, errs = runCmd(t, "sync", "init", "--git", repo, "--branch", "master", "--identity", filepath.Join(homeA, "identity.txt"))
	if code != 0 || !strings.Contains(errs, `no branch "master", only main`) || !strings.Contains(errs, "sync.json") {
		t.Fatalf("init with the wrong branch: %d %q", code, errs)
	}
}
