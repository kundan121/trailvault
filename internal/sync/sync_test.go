package sync

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kundan121/trailvault/internal/fixtures"
	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/sources/claudecode"
	"github.com/kundan121/trailvault/internal/sources/codex"
	"github.com/kundan121/trailvault/internal/sources/synced"
)

func init() { scryptWorkFactor = 10 } // keep passphrase tests fast

func newKey(t *testing.T) *Key {
	t.Helper()
	p := filepath.Join(t.TempDir(), "id.txt")
	if _, err := GenerateIdentity(p); err != nil {
		t.Fatal(err)
	}
	k, err := LoadIdentity(p)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestIdentityRoundTrip(t *testing.T) {
	k := newKey(t)
	ct, err := k.Encrypt([]byte("hello sessions"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("hello")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	pt, err := k.Decrypt(ct)
	if err != nil || string(pt) != "hello sessions" {
		t.Fatalf("decrypt = %q, %v", pt, err)
	}
	if _, err := newKey(t).Decrypt(ct); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("other key: err = %v, want ErrWrongKey", err)
	}
}

func TestIdentityFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "id.txt")
	pub, err := GenerateIdentity(p)
	if err != nil || !strings.HasPrefix(pub, "age1") {
		t.Fatalf("pub %q err %v", pub, err)
	}
	before, _ := os.ReadFile(p)
	if _, err := GenerateIdentity(p); err == nil {
		t.Fatal("GenerateIdentity replaced an existing key file")
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(before, after) {
		t.Fatal("key file changed")
	}
	cp := filepath.Join(dir, "copy.txt")
	pub2, err := CopyIdentity(p, cp)
	if err != nil || pub2 != pub {
		t.Fatalf("copy: %q %v", pub2, err)
	}
	if _, err := CopyIdentity(p, cp); err == nil {
		t.Fatal("CopyIdentity replaced an existing file")
	}
	bad := filepath.Join(dir, "bad.txt")
	_ = os.WriteFile(bad, []byte("not a key\n"), 0o600)
	if _, err := CopyIdentity(bad, filepath.Join(dir, "x.txt")); err == nil {
		t.Fatal("accepted a file that isn't a key")
	}
}

func TestPassphrase(t *testing.T) {
	if _, err := PassphraseKey("short"); err == nil {
		t.Fatal("short passphrase accepted")
	}
	k, err := PassphraseKey("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := k.Encrypt([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := PassphraseKey("correct horse battery staple")
	if pt, err := k2.Decrypt(ct); err != nil || string(pt) != "x" {
		t.Fatalf("same passphrase: %q %v", pt, err)
	}
	k3, _ := PassphraseKey("wrong horse battery staple")
	if _, err := k3.Decrypt(ct); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong passphrase: err = %v, want ErrWrongKey", err)
	}
	if _, err := newKey(t).Decrypt(ct); err == nil {
		t.Fatal("identity decrypted a passphrase bundle")
	}
}

func TestRemap(t *testing.T) {
	r := newRemapper([]Remap{
		{From: "/home/dev", To: `C:\Users\dev`},
		{From: "/home/dev/acme-api", To: `D:\work\api`},
		{From: `C:\Users\dev`, To: "/home/dev"},
		{From: "/srv", To: "/data/srv/"},
	})
	tests := []struct{ in, want string }{
		{"/home/dev/notes/a.md", `C:\Users\dev\notes\a.md`},
		{"/home/dev", `C:\Users\dev`},
		{"/home/dev/", `C:\Users\dev`},
		{"/home/dev/acme-api/main.go", `D:\work\api\main.go`}, // longest rule wins
		{"/home/developer/x", "/home/developer/x"},            // not a parent dir
		{`C:\Users\dev\acme-web\src\app.ts`, "/home/dev/acme-web/src/app.ts"},
		{`c:\users\DEV\x`, "/home/dev/x"}, // Windows paths ignore case
		{"C:/Users/dev/y", "/home/dev/y"},
		{"/srv/app", "/data/srv/app"},
		{"/home/Dev/x", "/home/Dev/x"}, // Unix paths keep case
		{"relative/path", "relative/path"},
		{"", ""},
		{"/home/dev/ü/日本", `C:\Users\dev\ü\日本`},
	}
	for _, tt := range tests {
		if got := r.Path(tt.in); got != tt.want {
			t.Errorf("Path(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := newRemapper([]Remap{{From: "/", To: "/mnt/a"}}).Path("/x/y"); got != "/mnt/a/x/y" {
		t.Errorf("root remap: %q", got)
	}
	if _, err := ParseRemap("nope"); err == nil {
		t.Error("ParseRemap accepted a value without =")
	}
	if m, err := ParseRemap(`/home/a = C:\Users\a`); err != nil || m.From != "/home/a" || m.To != `C:\Users\a` {
		t.Errorf("ParseRemap: %+v %v", m, err)
	}
}

func TestFolder(t *testing.T) {
	dir := t.TempDir()
	f := NewFolder(dir)
	if names, err := f.List(); err != nil || len(names) != 0 {
		t.Fatalf("empty folder: %v %v", names, err)
	}
	name, _ := bundleName("0123456789abcdef", time.Unix(1, 0))
	if err := f.Write(name, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := f.Write(name, []byte("two")); err == nil {
		t.Fatal("Write replaced an existing bundle")
	}
	if got, _ := f.Read(name); string(got) != "one" {
		t.Fatalf("bundle content %q", got)
	}
	// Junk that sync tools or people leave behind is ignored.
	store := filepath.Join(dir, filepath.FromSlash(storeDir))
	for _, junk := range []string{
		"0123456789abcdef/.tmp-123",
		"0123456789abcdef/00000000001000000000-deadbeef (conflicted copy).age",
		"0123456789abcdef/notes.txt",
		"not-a-machine/00000000001000000000-deadbeef.age",
	} {
		p := filepath.Join(store, filepath.FromSlash(junk))
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	names, err := f.List()
	if err != nil || len(names) != 1 || names[0] != name {
		t.Fatalf("List = %v, %v; want [%s]", names, err, name)
	}
	for _, bad := range []string{"../x.age", "0123456789abcdef/../../x", "0123456789abcdef/x.age"} {
		if _, err := f.Read(bad); err == nil {
			t.Errorf("Read(%q) worked", bad)
		}
		if err := f.Write(bad, nil); err == nil {
			t.Errorf("Write(%q) worked", bad)
		}
	}
}

// machine is one simulated computer: its own trailvault home, its own Claude
// Code dir, and the fixtures.
type machine struct {
	home   string
	claude string
	cfg    *Config
	roots  []index.Root
}

func newMachine(t *testing.T, folder, name string, remap []Remap) *machine {
	t.Helper()
	id, err := NewMachineID()
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{home: t.TempDir(), claude: t.TempDir()}
	m.cfg = &Config{Backend: "folder", Folder: folder, MachineID: id, MachineName: name, Key: KeyIdentity, Remap: remap}
	if err := SaveConfig(m.home, m.cfg); err != nil {
		t.Fatal(err)
	}
	m.roots = []index.Root{
		{Source: claudecode.Source{}, Dir: fixtures.ClaudeHome()},
		{Source: codex.Source{}, Dir: fixtures.CodexHome()},
		{Source: claudecode.Source{}, Dir: m.claude},
	}
	return m
}

// fakeToken makes a GitHub-token-shaped string at run time, so no
// secret-looking literal is in the repo.
func fakeToken(t *testing.T) string {
	t.Helper()
	const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 36)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alnum))))
		if err != nil {
			t.Fatal(err)
		}
		b[i] = alnum[n.Int64()]
	}
	return "ghp_" + string(b)
}

// writeSession writes a small synthetic Claude Code session.
func writeSession(t *testing.T, dir, id, cwd string, prompts ...string) string {
	t.Helper()
	p := filepath.Join(dir, "projects", "-home-dev-acme-api", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, text := range prompts {
		line, _ := json.Marshal(map[string]any{
			"type": "user", "cwd": cwd, "sessionId": id, "uuid": fmt.Sprintf("u-%d", i),
			"timestamp": time.Date(2026, 12, 1, 10, i, 0, 0, time.UTC).Format(time.RFC3339Nano),
			"message":   map[string]any{"role": "user", "content": text},
		})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// storeFiles returns every file under the shared folder with its content.
func storeFiles(t *testing.T, folder string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.Walk(folder, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		out[p] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func pulledSessions(t *testing.T, home string) map[string]*model.Session {
	t.Helper()
	src := synced.Source{}
	files, err := src.Discover(SyncedDir(home))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*model.Session{}
	for _, f := range files {
		s, _, err := src.Parse(f)
		if err != nil {
			t.Fatal(err)
		}
		out[s.ID] = s
	}
	return out
}

func TestPushPull(t *testing.T) {
	folder := t.TempDir()
	key := newKey(t)
	a := newMachine(t, folder, "laptop", nil)
	b := newMachine(t, folder, "workstation", []Remap{{From: "/home/dev", To: `C:\Users\dev`}})

	marker := "zebracornflakes" // a word that appears nowhere else
	token := fakeToken(t)
	sess := writeSession(t, a.claude, "a1b2c3d4-0000-4000-8000-00000000aaaa", "/home/dev/acme-api",
		"Look into the "+marker+" failure in the payment worker",
		"the CI uses token "+token+" for the registry")

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	res, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now)
	if err != nil {
		t.Fatal(err)
	}
	// 7 fixture sessions + 1 synthetic one.
	if res.Sent != 8 || len(res.Bundles) != 1 || res.Unchanged != 0 {
		t.Fatalf("first push: %+v", res)
	}
	if len(res.Redacted) == 0 {
		t.Fatal("push reported no redactions, want the fake token")
	}

	// Nothing readable may reach the shared folder: not the marker, not the
	// token, not a phrase from a fixture, not the machine name.
	files := storeFiles(t, folder)
	if len(files) != 1 {
		t.Fatalf("store has %d files, want 1", len(files))
	}
	for p, data := range files {
		for _, s := range []string{marker, token, "auth bug", "acme-api", "laptop", "claude-code"} {
			if bytes.Contains(data, []byte(s)) {
				t.Errorf("%s contains plaintext %q", p, s)
			}
		}
		if !bytes.HasPrefix(data, []byte("age-encryption.org/v1\n")) {
			t.Errorf("%s is not an age file", p)
		}
	}

	// Pull on B.
	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil {
		t.Fatal(err)
	}
	if pr.Bundles != 1 || pr.Sessions != 8 || len(pr.Machines) != 1 || pr.Machines[0] != "laptop" {
		t.Fatalf("pull: %+v", pr)
	}
	got := pulledSessions(t, b.home)
	if len(got) != 8 {
		t.Fatalf("pulled %d sessions, want 8", len(got))
	}
	s := got["a1b2c3d4-0000-4000-8000-00000000aaaa"]
	if s == nil {
		t.Fatal("synthetic session not pulled")
	}
	if len(s.Messages) != 2 || !strings.Contains(s.Messages[0].Text, marker) {
		t.Fatalf("pulled session messages: %+v", s.Messages)
	}
	if strings.Contains(s.Messages[1].Text, token) || !strings.Contains(s.Messages[1].Text, "[REDACTED:") {
		t.Fatalf("token not redacted: %q", s.Messages[1].Text)
	}
	if s.CWD != `C:\Users\dev\acme-api` {
		t.Fatalf("CWD not remapped: %q", s.CWD)
	}
	if !strings.HasPrefix(s.Path, SyncedDir(b.home)) {
		t.Fatalf("path %q not under synced dir", s.Path)
	}

	// A doesn't import its own bundles.
	if pr, err := Pull(a.home, a.cfg, key, a.cfg.Store(a.home)); err != nil || pr.Bundles != 0 {
		t.Fatalf("A pulled its own bundles: %+v %v", pr, err)
	}

	// Push again with no changes: nothing new is written.
	res, err = Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(time.Minute))
	if err != nil || res.Sent != 0 || len(res.Bundles) != 0 || res.Unchanged != 8 {
		t.Fatalf("second push: %+v %v", res, err)
	}

	// Touching a file without changing it sends nothing either.
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(sess, later, later)
	res, err = Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(2*time.Minute))
	if err != nil || res.Sent != 0 || len(res.Bundles) != 0 {
		t.Fatalf("push after touch: %+v %v", res, err)
	}

	// Change the session: one new bundle, old bundle left as it was.
	writeSession(t, a.claude, "a1b2c3d4-0000-4000-8000-00000000aaaa", "/home/dev/acme-api",
		"Look into the "+marker+" failure in the payment worker",
		"the CI uses token "+token+" for the registry",
		"also check the retry budget")
	res, err = Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(3*time.Minute))
	if err != nil || res.Sent != 1 || len(res.Bundles) != 1 {
		t.Fatalf("push after change: %+v %v", res, err)
	}
	after := storeFiles(t, folder)
	if len(after) != 2 {
		t.Fatalf("store has %d files, want 2", len(after))
	}
	for p, data := range files {
		if !bytes.Equal(after[p], data) {
			t.Errorf("existing bundle %s was changed", p)
		}
	}

	// B picks up only the new bundle and gets the new version.
	pr, err = Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Bundles != 1 || pr.Sessions != 1 || pr.Skipped != 1 {
		t.Fatalf("second pull: %+v %v", pr, err)
	}
	if s := pulledSessions(t, b.home)["a1b2c3d4-0000-4000-8000-00000000aaaa"]; len(s.Messages) != 3 {
		t.Fatalf("updated session has %d messages, want 3", len(s.Messages))
	}

	// B pushes too; A then sees B's sessions and B's bundles sit in B's own
	// directory.
	if _, err := Push(b.home, b.cfg, key, b.cfg.Store(b.home), b.roots, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	counts, err := MachineCount(a.cfg.Store(a.home))
	if err != nil || counts[a.cfg.MachineID] != 2 || counts[b.cfg.MachineID] != 1 {
		t.Fatalf("bundle counts: %v %v", counts, err)
	}
	if pr, err := Pull(a.home, a.cfg, key, a.cfg.Store(a.home)); err != nil || pr.Bundles != 1 || pr.Machines[0] != "workstation" {
		t.Fatalf("A pulling B: %+v %v", pr, err)
	}
}

func TestPullWrongKey(t *testing.T) {
	folder := t.TempDir()
	a := newMachine(t, folder, "a", nil)
	b := newMachine(t, folder, "b", nil)
	if _, err := Push(a.home, a.cfg, newKey(t), a.cfg.Store(a.home), a.roots, time.Now()); err != nil {
		t.Fatal(err)
	}
	pr, err := Pull(b.home, b.cfg, newKey(t), b.cfg.Store(b.home))
	if err != nil || len(pr.Failed) != 1 || !strings.Contains(pr.Failed[0].Error, ErrWrongKey.Error()) {
		t.Fatalf("pull = %+v, %v; want one failed bundle with the wrong-key error", pr, err)
	}
	if len(pulledSessions(t, b.home)) != 0 {
		t.Fatal("sessions written despite the wrong key")
	}
}

// A bundle that says it's from another machine than its directory is
// rejected, so one machine can't pose as another.
func TestPullMachineMismatch(t *testing.T) {
	folder := t.TempDir()
	key := newKey(t)
	b := newMachine(t, folder, "b", nil)
	data, err := encodeBundle(&bundle{Format: bundleFormat, MachineID: "1111111111111111"}, key)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := bundleName("2222222222222222", time.Now())
	if err := NewFolder(folder).Write(name, data); err != nil {
		t.Fatal(err)
	}
	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || len(pr.Failed) != 1 || !strings.Contains(pr.Failed[0].Error, "says it is from machine 1111111111111111") {
		t.Fatalf("pull = %+v, %v", pr, err)
	}
}

// Syncthing, Dropbox and OneDrive don't keep order: a machine can get a
// newer bundle first and an older one later. The older one must not
// replace the newer copy. (From the JAY-311 review probe.)
func TestPullOutOfOrder(t *testing.T) {
	folder := t.TempDir()
	key := newKey(t)
	a := newMachine(t, folder, "laptop", nil)
	id := "a1b2c3d4-0000-4000-8000-00000000bbbb"
	sess := writeSession(t, a.claude, id, "/home/dev/x", "first version prompt")
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	r1, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now)
	if err != nil {
		t.Fatal(err)
	}
	writeSession(t, a.claude, id, "/home/dev/x", "first version prompt", "second version prompt")
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(sess, later, later)
	r2, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, now.Add(time.Minute))
	if err != nil || len(r2.Bundles) != 1 {
		t.Fatalf("%+v %v", r2, err)
	}

	// B's copy of the folder only has the newer bundle so far.
	bf := t.TempDir()
	cp := func(name string) {
		data, err := a.cfg.Store(a.home).Read(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := NewFolder(bf).Write(name, data); err != nil {
			t.Fatal(err)
		}
	}
	cp(r2.Bundles[0])
	b := newMachine(t, bf, "ws", nil)
	if _, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home)); err != nil {
		t.Fatal(err)
	}
	if n := len(pulledSessions(t, b.home)[id].Messages); n != 2 {
		t.Fatalf("after newer bundle: %d messages", n)
	}
	cp(r1.Bundles[0]) // the older one arrives late
	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Bundles != 1 || pr.Older == 0 {
		t.Fatalf("late pull: %+v %v", pr, err)
	}
	if n := len(pulledSessions(t, b.home)[id].Messages); n != 2 {
		t.Errorf("after the late older bundle the session has %d messages, want 2", n)
	}
	// The older bundle's other sessions (the fixtures) did get imported.
	if len(pulledSessions(t, b.home)) != 8 {
		t.Errorf("pulled %d sessions, want 8", len(pulledSessions(t, b.home)))
	}
}

// One unreadable bundle must not stop other bundles from importing, now or
// later, and it is tried again on the next pull. (From the JAY-311 review
// probe.)
func TestPullBadBundleDoesNotBlock(t *testing.T) {
	folder := t.TempDir()
	key := newKey(t)
	a := newMachine(t, folder, "laptop", nil)
	if _, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A bundle from a machine set up with another key, sorting first, and a
	// truncated one.
	junk, _ := encodeBundle(&bundle{Format: bundleFormat, MachineID: "0000000000000000"}, newKey(t))
	bad := "0000000000000000/00000000000000000001-deadbeef.age"
	if err := NewFolder(folder).Write(bad, junk); err != nil {
		t.Fatal(err)
	}
	if err := NewFolder(folder).Write("0000000000000001/00000000000000000001-deadbeef.age", []byte("age-encryption.org/v1\n-> X25519 trunc")); err != nil {
		t.Fatal(err)
	}
	b := newMachine(t, folder, "ws", nil)
	pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Sessions != 7 || pr.Bundles != 1 || len(pr.Failed) != 2 || pr.Failed[0].Name != bad {
		t.Fatalf("first pull: %+v %v", pr, err)
	}
	// Next pull: the good bundle is done, the bad ones are tried again.
	pr, err = Pull(b.home, b.cfg, key, b.cfg.Store(b.home))
	if err != nil || pr.Bundles != 0 || pr.Skipped != 1 || len(pr.Failed) != 2 {
		t.Fatalf("second pull: %+v %v", pr, err)
	}
}

func TestBundleSplit(t *testing.T) {
	folder := t.TempDir()
	key := newKey(t)
	a := newMachine(t, folder, "a", nil)
	a.roots = []index.Root{{Source: claudecode.Source{}, Dir: a.claude}}
	old := maxBundleJSON
	maxBundleJSON = 8 << 10
	t.Cleanup(func() { maxBundleJSON = old })
	big := strings.Repeat("lorem ipsum dolor ", maxBundleJSON/18/2)
	for i := 0; i < 5; i++ {
		writeSession(t, a.claude, fmt.Sprintf("b0000000-0000-4000-8000-%012d", i), "/x", big)
	}
	res, err := Push(a.home, a.cfg, key, a.cfg.Store(a.home), a.roots, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Sent != 5 || len(res.Bundles) < 3 {
		t.Fatalf("push: sent %d in %d bundles, want 5 in 3+", res.Sent, len(res.Bundles))
	}
	b := newMachine(t, folder, "b", nil)
	if pr, err := Pull(b.home, b.cfg, key, b.cfg.Store(b.home)); err != nil || pr.Sessions != 5 {
		t.Fatalf("pull: %+v %v", pr, err)
	}
}

func TestConfig(t *testing.T) {
	home := t.TempDir()
	if _, err := LoadConfig(home); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
	c := &Config{Backend: "folder", Folder: "/x", MachineID: "0123456789abcdef", Key: KeyIdentity, Remap: []Remap{{From: "/a", To: "/b"}}}
	if err := SaveConfig(home, c); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(home)
	if err != nil || got.Folder != "/x" || len(got.Remap) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []Config{
		{Backend: "s3", Folder: "/x", MachineID: "0123456789abcdef", Key: KeyIdentity},
		{Backend: "folder", MachineID: "0123456789abcdef", Key: KeyIdentity},
		{Backend: "folder", Folder: "/x", MachineID: "../x", Key: KeyIdentity},
		{Backend: "folder", Folder: "/x", MachineID: "0123456789abcdef", Key: "pgp"},
	} {
		if err := SaveConfig(home, &bad); err == nil {
			t.Errorf("SaveConfig accepted %+v", bad)
		}
	}
}
