package sync

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func needGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// runGit runs git in dir for test setup and checks.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// bareRepo makes an empty bare repo, standing in for a private repo on a
// git host.
func bareRepo(t *testing.T, path string) string {
	t.Helper()
	runGit(t, filepath.Dir(path), "init", "-q", "--bare", path)
	return path
}

func newGitMachine(t *testing.T, url, name string) *machine {
	t.Helper()
	m := newMachine(t, "unused", name, nil)
	m.cfg.Backend, m.cfg.Folder = "git", ""
	m.cfg.Git = &GitConfig{URL: url, Branch: "main"}
	if err := SaveConfig(m.home, m.cfg); err != nil {
		t.Fatal(err)
	}
	return m
}

// remoteFiles clones the repo fresh and returns its files (outside .git)
// and its log, author and message included.
func remoteFiles(t *testing.T, url string) (map[string][]byte, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "check")
	runGit(t, filepath.Dir(dir), "clone", "-q", "-b", "main", url, dir)
	files := storeFiles(t, dir)
	for p := range files {
		if rel, _ := filepath.Rel(dir, p); strings.HasPrefix(filepath.ToSlash(rel), ".git/") {
			delete(files, p)
		}
	}
	return files, runGit(t, dir, "log", "--format=%an <%ae> %cn <%ce> %s")
}

func TestGitPushPull(t *testing.T) {
	needGit(t)
	url := bareRepo(t, filepath.Join(t.TempDir(), "vault.git"))
	key := newKey(t)
	a := newGitMachine(t, url, "laptop")
	b := newGitMachine(t, url, "workstation")

	marker := "zebracornflakes"
	token := fakeToken(t)
	writeSession(t, a.claude, "a1b2c3d4-0000-4000-8000-00000000aaaa", "/home/dev/acme-api",
		"Look into the "+marker+" failure in the payment worker",
		"the CI uses token "+token+" for the registry")

	// B pulls from the empty repo first: nothing there, no error.
	if pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home)); err != nil || pr.Bundles != 0 {
		t.Fatalf("pull from empty repo: %+v %v", pr, err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	res, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now)
	if err != nil || res.Sent != 8 || len(res.Bundles) != 1 {
		t.Fatalf("push: %+v %v", res, err)
	}

	files, log := remoteFiles(t, url)
	if len(files) != 1 {
		t.Fatalf("repo has %d files, want 1: %v", len(files), files)
	}
	for p, data := range files {
		if !bytes.HasPrefix(data, []byte("age-encryption.org/v1\n")) {
			t.Errorf("%s is not an age file", p)
		}
		for _, s := range []string{marker, token, "auth bug", "acme-api", "laptop", "claude-code"} {
			if bytes.Contains(data, []byte(s)) {
				t.Errorf("%s contains plaintext %q", p, s)
			}
		}
	}
	// Commits don't carry the user's identity or the machine name.
	for _, line := range strings.Split(log, "\n") {
		if line != "trailvault <trailvault@localhost> trailvault <trailvault@localhost> trailvault: add bundles" {
			t.Errorf("unexpected commit: %q", line)
		}
	}

	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Bundles != 1 || pr.Sessions != 8 || pr.Machines[0] != "laptop" {
		t.Fatalf("pull: %+v %v", pr, err)
	}
	s := pulledSessions(t, b.home)["a1b2c3d4-0000-4000-8000-00000000aaaa"]
	if s == nil || !strings.Contains(s.Messages[0].Text, marker) || strings.Contains(s.Messages[1].Text, token) {
		t.Fatalf("pulled session: %+v", s)
	}

	// Pushing with nothing new leaves the repo alone.
	before := runGit(t, url, "rev-parse", "main")
	if res, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(time.Minute)); err != nil || res.Sent != 0 {
		t.Fatalf("second push: %+v %v", res, err)
	}
	if after := runGit(t, url, "rev-parse", "main"); after != before {
		t.Fatal("a push with nothing new made a commit")
	}

	// B pushes; A sees B's sessions.
	if _, err := Push(b.home, b.cfg, key, b.cfg.Store(b.home), b.roots, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if pr, err := Pull(a.home, a.cfg, key, a.cfg.Store(a.home)); err != nil || pr.Bundles != 1 || pr.Machines[0] != "workstation" {
		t.Fatalf("A pulling B: %+v %v", pr, err)
	}
	counts, err := MachineCount(a.cfg.Store(a.home))
	if err != nil || counts[a.cfg.MachineID] != 1 || counts[b.cfg.MachineID] != 1 {
		t.Fatalf("counts: %v %v", counts, err)
	}
}

// Two machines push without pulling first. The second push is rejected,
// rebased onto the first and sent again; the first machine's commit stays
// as it was.
func TestGitPushRace(t *testing.T) {
	needGit(t)
	url := bareRepo(t, filepath.Join(t.TempDir(), "vault.git"))
	key := newKey(t)
	a := newGitMachine(t, url, "laptop")
	b := newGitMachine(t, url, "workstation")
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	if _, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now); err != nil {
		t.Fatal(err)
	}
	first := runGit(t, url, "rev-parse", "main")

	// B also pushes a second time after a change, to cover rebasing more than
	// one local commit.
	if _, err := Push(b.home, b.cfg, key, b.cfg.Store(b.home), b.roots, now); err != nil {
		t.Fatalf("B's push wasn't rebased and sent: %v", err)
	}
	writeSession(t, a.claude, "a1b2c3d4-0000-4000-8000-00000000bbbb", "/home/dev/x", "one more")
	if _, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(time.Minute)); err != nil {
		t.Fatalf("A's second push after B's: %v", err)
	}

	runGit(t, url, "merge-base", "--is-ancestor", first, "main") // fails the test if history was rewritten
	if n := runGit(t, url, "rev-list", "--count", "main"); n != "3" {
		t.Fatalf("remote has %s commits, want 3", n)
	}
	files, _ := remoteFiles(t, url)
	if len(files) != 3 {
		t.Fatalf("repo has %d bundles, want 3", len(files))
	}
	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Bundles != 2 || pr.Sessions != 8 /* 7 fixtures, then 1 new */ {
		t.Fatalf("B pull: %+v %v", pr, err)
	}
}

// A push that can't reach the repo keeps its bundle and sends it next time.
func TestGitPublishLater(t *testing.T) {
	needGit(t)
	url := filepath.Join(t.TempDir(), "later.git") // doesn't exist yet
	key := newKey(t)
	a := newGitMachine(t, url, "laptop")
	b := newGitMachine(t, url, "workstation")
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	_, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now)
	if err == nil || !strings.Contains(err.Error(), "kept locally") {
		t.Fatalf("push to a missing repo: err = %v", err)
	}

	bareRepo(t, url)
	res, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(time.Minute))
	if err != nil || res.Sent != 0 {
		t.Fatalf("retry push: %+v %v", res, err)
	}
	if files, _ := remoteFiles(t, url); len(files) != 1 {
		t.Fatalf("repo has %d bundles after retry, want 1", len(files))
	}
	if pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home)); err != nil || pr.Sessions != 7 {
		t.Fatalf("pull: %+v %v", pr, err)
	}
}

// The user's global git config asks for signed commits (with no working
// gpg) and has hooks that all fail. trailvault's commits, rebases and
// pushes must neither run the hooks nor try to sign.
func TestGitIgnoresUserSigningAndHooks(t *testing.T) {
	needGit(t)
	tmp := t.TempDir()
	hooks := filepath.Join(tmp, "hooks")
	ran := filepath.Join(tmp, "hook-ran")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"pre-commit", "commit-msg", "pre-push", "pre-rebase", "post-rewrite"} {
		script := "#!/bin/sh\necho " + h + " >> '" + filepath.ToSlash(ran) + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(hooks, h), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	global := filepath.Join(tmp, "gitconfig")
	cfg := "[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = " + filepath.ToSlash(filepath.Join(tmp, "no-such-gpg")) +
		"\n[core]\n\thooksPath = " + filepath.ToSlash(hooks) + "\n"
	if err := os.WriteFile(global, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)

	url := bareRepo(t, filepath.Join(tmp, "vault.git"))
	key := newKey(t)
	a := newGitMachine(t, url, "laptop")
	b := newGitMachine(t, url, "workstation")
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	if _, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now); err != nil {
		t.Fatalf("A push: %v", err)
	}
	// B hasn't pulled, so its push is rejected, rebased and sent again.
	if _, err := Push(b.home, b.cfg, key, b.cfg.Store(b.home), b.roots, now); err != nil {
		t.Fatalf("B push (rebase): %v", err)
	}
	if pr, err := Pull(a.home, a.cfg, key, a.cfg.Store(a.home)); err != nil || pr.Bundles != 1 {
		t.Fatalf("A pull: %+v %v", pr, err)
	}
	if n := runGit(t, url, "rev-list", "--count", "main"); n != "2" {
		t.Fatalf("remote has %s commits, want 2", n)
	}
	if got, err := os.ReadFile(ran); err == nil {
		t.Fatalf("user hooks ran: %s", got)
	}
	if sig := runGit(t, url, "log", "--format=%G?", "main"); strings.Trim(sig, "N\n") != "" {
		t.Fatalf("commits are signed: %q", sig)
	}
}

func TestGitBranchDefault(t *testing.T) {
	if b := NewGit("x", "", t.TempDir()).Branch(); b != DefaultGitBranch {
		t.Fatalf("Branch() = %q, want %q", b, DefaultGitBranch)
	}
}

func TestValidBranch(t *testing.T) {
	for _, b := range []string{"main", "master", "sync/laptop", "v1.2", "_x", "a-b_c.d"} {
		if !ValidBranch(b) {
			t.Errorf("ValidBranch(%q) = false, want true", b)
		}
	}
	for _, b := range []string{"", ".foo", "foo.lock", "a//b", "a/", "a/.b", "a..b", "a.", "-x", "a b", "a~1", "a:b", "@"} {
		if ValidBranch(b) {
			t.Errorf("ValidBranch(%q) = true, want false", b)
		}
	}
}

func TestGitConfig(t *testing.T) {
	base := Config{Backend: "git", MachineID: "0123456789abcdef", Key: KeyIdentity}
	for _, tc := range []struct {
		git *GitConfig
		ok  bool
	}{
		{&GitConfig{URL: "git@github.com:me/sessions.git", Branch: "main"}, true},
		{&GitConfig{URL: "https://example.com/me/s.git"}, true},
		{&GitConfig{URL: "/srv/git/s.git", Branch: "trailvault/sync"}, true},
		{nil, false},
		{&GitConfig{}, false},
		{&GitConfig{URL: "--upload-pack=touch x"}, false},
		{&GitConfig{URL: "/srv/s.git", Branch: "-x"}, false},
		{&GitConfig{URL: "/srv/s.git", Branch: "a..b"}, false},
		{&GitConfig{URL: "/srv/s.git", Branch: "a b"}, false},
	} {
		c := base
		c.Git = tc.git
		if err := c.Validate(); (err == nil) != tc.ok {
			t.Errorf("%+v: err = %v, want ok=%v", tc.git, err, tc.ok)
		}
	}
	c := base
	c.Git = &GitConfig{URL: "https://me:hunter2hunter2@example.com/me/s.git"}
	if w := c.Where(); strings.Contains(w, "hunter2") || !strings.Contains(w, "example.com/me/s.git (branch main)") {
		t.Errorf("Where() = %q", w)
	}
}

func TestSafeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://me:pw@example.com/a.git":    "https://***@example.com/a.git",
		"https://example.com/a@b.git":        "https://example.com/a@b.git",
		"git@github.com:me/a.git":            "git@github.com:me/a.git",
		"ssh://git@example.com/a.git":        "ssh://***@example.com/a.git",
		"/srv/git/a.git":                     "/srv/git/a.git",
		"https://tok@example.com:8443/a.git": "https://***@example.com:8443/a.git",
	} {
		if got := SafeURL(in); got != want {
			t.Errorf("SafeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// The working copy is inside home, not in the user's folder.
func TestGitStoreDir(t *testing.T) {
	needGit(t)
	url := bareRepo(t, filepath.Join(t.TempDir(), "vault.git"))
	a := newGitMachine(t, url, "laptop")
	if _, err := Push(a.home, a.cfg, newKey(t), a.cfg.Store(a.home), a.roots, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(GitStoreDir(a.home), ".git")); err != nil {
		t.Fatalf("no working copy in home: %v", err)
	}
}
