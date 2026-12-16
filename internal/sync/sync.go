package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/redact"
	"github.com/kundan121/trailvault/internal/sources"
	"github.com/kundan121/trailvault/internal/sources/synced"
)

// Key types.
const (
	KeyIdentity   = "identity"
	KeyPassphrase = "passphrase"
)

// Config is what "sync init" sets up. It lives in <home>/sync.json.
type Config struct {
	Backend string `json:"backend"`
	// Folder is the shared folder, for the "folder" backend.
	Folder string `json:"folder,omitempty"`
	// Git is the repository, for the "git" backend.
	Git         *GitConfig `json:"git,omitempty"`
	MachineID   string     `json:"machine_id"`
	MachineName string     `json:"machine_name"`
	Key         string     `json:"key"`
	Remap       []Remap    `json:"remap,omitempty"`
}

// GitConfig says where the git backend pushes to.
type GitConfig struct {
	URL    string `json:"url"`
	Branch string `json:"branch"`
}

// Home is trailvault's own directory: $TRAILVAULT_HOME, or "trailvault" in
// the OS config dir. It holds the sync config, the key and synced sessions.
func Home() (string, error) {
	if h := os.Getenv("TRAILVAULT_HOME"); h != "" {
		return filepath.Abs(h)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "trailvault"), nil
}

// Paths inside home.
func ConfigPath(home string) string   { return filepath.Join(home, "sync.json") }
func IdentityPath(home string) string { return filepath.Join(home, "identity.txt") }
func SyncedDir(home string) string    { return filepath.Join(home, "synced") }
func pushStatePath(home string) string {
	return filepath.Join(home, "push-state.json")
}
func pullStatePath(home string) string {
	// Kept inside synced/ so that removing that directory by hand also
	// resets what has been pulled.
	return filepath.Join(SyncedDir(home), "pulled.json")
}

// ErrNotConfigured means "sync init" hasn't been run.
var ErrNotConfigured = errors.New(`sync is not set up, run "trailvault sync init" first`)

// LoadConfig reads <home>/sync.json.
func LoadConfig(home string) (*Config, error) {
	data, err := os.ReadFile(ConfigPath(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotConfigured
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigPath(home), err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigPath(home), err)
	}
	return &c, nil
}

// Validate checks the config is complete and usable.
func (c *Config) Validate() error {
	switch c.Backend {
	case "folder":
		if c.Folder == "" {
			return errors.New("folder is empty")
		}
	case "git":
		if c.Git == nil || c.Git.URL == "" {
			return errors.New("git.url is empty")
		}
		if strings.HasPrefix(c.Git.URL, "-") {
			return fmt.Errorf("bad git.url %q", c.Git.URL)
		}
		if c.Git.Branch != "" && (!gitBranchRe.MatchString(c.Git.Branch) || strings.Contains(c.Git.Branch, "..")) {
			return fmt.Errorf("bad git.branch %q", c.Git.Branch)
		}
	default:
		return fmt.Errorf("unknown backend %q (want \"folder\" or \"git\")", c.Backend)
	}
	if !machineIDRe.MatchString(c.MachineID) {
		return fmt.Errorf("bad machine_id %q", c.MachineID)
	}
	if c.Key != KeyIdentity && c.Key != KeyPassphrase {
		return fmt.Errorf("key must be %q or %q", KeyIdentity, KeyPassphrase)
	}
	for _, r := range c.Remap {
		if r.From == "" || r.To == "" {
			return errors.New("remap entries need both from and to")
		}
	}
	return nil
}

// SaveConfig writes <home>/sync.json, creating home if needed.
func SaveConfig(home string, c *Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(ConfigPath(home), append(data, '\n'))
}

// GitStoreDir is the git backend's working copy inside home.
func GitStoreDir(home string) string { return filepath.Join(home, "git-store") }

// Store returns the backend the config points at. home is trailvault's home
// directory, where the git backend keeps its working copy.
func (c *Config) Store(home string) Backend {
	if c.Backend == "git" {
		return NewGit(c.Git.URL, c.Git.Branch, GitStoreDir(home))
	}
	return NewFolder(c.Folder)
}

// Where describes the store for people: the folder, or the repo and branch.
func (c *Config) Where() string {
	if c.Backend == "git" {
		b := c.Git.Branch
		if b == "" {
			b = DefaultGitBranch
		}
		return fmt.Sprintf("git %s (branch %s)", SafeURL(c.Git.URL), b)
	}
	return "folder " + c.Folder
}

// pushState remembers what has been pushed, per local session file, so an
// unchanged file isn't parsed or sent again.
type pushState struct {
	Files map[string]pushedFile `json:"files"`
}

type pushedFile struct {
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	Hash  string `json:"hash"`
}

// pullState lists the bundles already imported, and for each pulled session
// the bundle its stored copy came from.
type pullState struct {
	Bundles map[string]bool `json:"bundles"`
	// Sessions maps "<machine-id>/<agent>/<file>" to a bundle name. Bundle
	// names from one machine sort in the order they were written, so a
	// bundle that arrives late can't replace a newer copy.
	Sessions map[string]string `json:"sessions"`
}

func loadJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func saveJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

// writeFileAtomic replaces path with data via a temp file and rename. It is
// only used for trailvault's own files in its home directory.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// PushResult says what a push did.
type PushResult struct {
	Scanned   int               `json:"scanned"`
	Sent      int               `json:"sent"`
	Unchanged int               `json:"unchanged"`
	Failed    int               `json:"failed"`
	Bundles   []string          `json:"bundles"`
	Redacted  []redact.Finding  `json:"redacted"`
	Warnings  []sources.Warning `json:"warnings"`
}

// Push sends every local session that is new or changed since the last push.
// Each session is redacted, then the batch is compressed, encrypted and
// written as new bundles under this machine's directory in the store.
func Push(home string, cfg *Config, key *Key, store Backend, roots []index.Root, now time.Time) (PushResult, error) {
	res := PushResult{Bundles: []string{}, Redacted: []redact.Finding{}, Warnings: []sources.Warning{}}
	st := pushState{Files: map[string]pushedFile{}}
	if err := loadJSON(pushStatePath(home), &st); err != nil {
		return res, err
	}
	if st.Files == nil {
		st.Files = map[string]pushedFile{}
	}

	type pending struct {
		path string
		file pushedFile
		data json.RawMessage
	}
	var todo []pending
	var rep redact.Report
	for _, r := range roots {
		files, err := r.Source.Discover(r.Dir)
		if err != nil {
			res.Failed++
			res.Warnings = append(res.Warnings, sources.Warning{Path: r.Dir, Msg: "cannot scan: " + err.Error()})
			continue
		}
		for _, f := range files {
			fi, err := os.Stat(f)
			if err != nil {
				res.Failed++
				continue
			}
			res.Scanned++
			old, seen := st.Files[f]
			if seen && old.Size == fi.Size() && old.MTime == fi.ModTime().UnixNano() {
				res.Unchanged++
				continue
			}
			s, _, err := r.Source.Parse(f)
			if err != nil {
				res.Failed++
				res.Warnings = append(res.Warnings, sources.Warning{Path: f, Msg: err.Error()})
				continue
			}
			data, err := sessionJSON(s, &rep)
			if err != nil {
				return res, err
			}
			sum := sha256.Sum256(data)
			pf := pushedFile{Size: fi.Size(), MTime: fi.ModTime().UnixNano(), Hash: hex.EncodeToString(sum[:])}
			if seen && old.Hash == pf.Hash {
				// Touched but the same after parsing: nothing to send.
				st.Files[f] = pf
				res.Unchanged++
				continue
			}
			todo = append(todo, pending{f, pf, data})
		}
	}
	res.Redacted = append(res.Redacted, rep.Findings()...)

	// Split into bundles of about maxBundleJSON each.
	for start := 0; start < len(todo); {
		end, size := start, 0
		for end < len(todo) && (end == start || size+len(todo[end].data) <= maxBundleJSON) {
			size += len(todo[end].data)
			end++
		}
		b := &bundle{Format: bundleFormat, MachineID: cfg.MachineID, MachineName: cfg.MachineName, Created: now.UTC()}
		for _, p := range todo[start:end] {
			b.Sessions = append(b.Sessions, p.data)
		}
		data, err := encodeBundle(b, key)
		if err != nil {
			return res, err
		}
		name, err := bundleName(cfg.MachineID, now.Add(time.Duration(len(res.Bundles))))
		if err != nil {
			return res, err
		}
		if err := store.Write(name, data); err != nil {
			// Remember what did get written, so it isn't sent twice.
			return res, errors.Join(fmt.Errorf("write bundle: %w", err), saveJSON(pushStatePath(home), st))
		}
		res.Bundles = append(res.Bundles, name)
		for _, p := range todo[start:end] {
			st.Files[p.path] = p.file
			res.Sent++
		}
		start = end
	}
	if err := saveJSON(pushStatePath(home), st); err != nil {
		return res, err
	}
	if r, ok := store.(Remote); ok {
		// Also sends bundles a previous push wrote but couldn't send.
		if err := r.Publish(); err != nil {
			return res, fmt.Errorf("send: %w (the new bundles are kept locally and sent on the next push)", err)
		}
	}
	return res, nil
}

// sessionJSON is the redacted session as it goes into a bundle. The local
// file path is dropped: the other machine has its own.
func sessionJSON(s *model.Session, rep *redact.Report) ([]byte, error) {
	r := redact.Session(s, rep)
	cp := *r
	cp.Path = ""
	return json.Marshal(&cp)
}

// PullResult says what a pull did.
type PullResult struct {
	Bundles  int      `json:"bundles"`
	Sessions int      `json:"sessions"`
	Machines []string `json:"machines"`
	Skipped  int      `json:"skipped"`
	// Older counts sessions not written because a newer copy from a later
	// bundle was already there.
	Older int `json:"older"`
	// Failed lists bundles that couldn't be read. They are tried again on
	// the next pull.
	Failed []FailedBundle `json:"failed"`
}

// FailedBundle is a bundle Pull skipped.
type FailedBundle struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

// Pull imports bundles from other machines that haven't been imported yet.
// Each session is written to <home>/synced/<machine-id>/, with paths
// remapped, where the index picks it up. A session is only replaced by a
// copy from a later bundle of the same machine, whatever order the bundles
// arrive in.
//
// A bundle that can't be read (wrong key, truncated, not ours) is skipped,
// listed in Failed and tried again next time; the rest are still imported.
// Only errors on this machine's own disk stop a pull.
func Pull(home string, cfg *Config, key *Key, store Backend) (PullResult, error) {
	res := PullResult{Machines: []string{}, Failed: []FailedBundle{}}
	var st pullState
	if err := loadJSON(pullStatePath(home), &st); err != nil {
		return res, err
	}
	if st.Bundles == nil {
		st.Bundles = map[string]bool{}
	}
	if st.Sessions == nil {
		st.Sessions = map[string]string{}
	}
	save := func(err error) error { return errors.Join(err, saveJSON(pullStatePath(home), st)) }
	if r, ok := store.(Remote); ok {
		if err := r.Fetch(); err != nil {
			return res, fmt.Errorf("fetch: %w", err)
		}
	}
	names, err := store.List()
	if err != nil {
		return res, err
	}
	remap := newRemapper(cfg.Remap)
	machines := map[string]bool{}
	for _, name := range names {
		m := bundleMachine(name)
		if m == "" || m == cfg.MachineID {
			continue
		}
		if st.Bundles[name] {
			res.Skipped++
			continue
		}
		b, sessions, err := readBundle(store, key, name, m)
		if err != nil {
			res.Failed = append(res.Failed, FailedBundle{Name: name, Error: err.Error()})
			continue
		}
		dir := filepath.Join(SyncedDir(home), m)
		for _, s := range sessions {
			file := synced.FileName(s.Agent, s.ID)
			skey := m + "/" + filepath.ToSlash(file)
			if prev := st.Sessions[skey]; prev > name {
				res.Older++
				continue
			}
			s.CWD = remap.Path(s.CWD)
			for i, f := range s.Files {
				s.Files[i] = remap.Path(f)
			}
			s.Path = ""
			out, err := json.Marshal(s)
			if err != nil {
				return res, save(err)
			}
			if err := writeFileAtomic(filepath.Join(dir, file), out); err != nil {
				return res, save(err)
			}
			st.Sessions[skey] = name
			res.Sessions++
		}
		st.Bundles[name] = true
		res.Bundles++
		label := b.MachineName
		if label == "" {
			label = m
		}
		machines[label] = true
	}
	for m := range machines {
		res.Machines = append(res.Machines, m)
	}
	sort.Strings(res.Machines)
	return res, save(nil)
}

// readBundle reads, decrypts and decodes one bundle completely, so a bad
// one is rejected before any of its sessions are written.
func readBundle(store Backend, key *Key, name, machine string) (*bundle, []*model.Session, error) {
	data, err := store.Read(name)
	if err != nil {
		return nil, nil, err
	}
	b, err := decodeBundle(data, key)
	if err != nil {
		return nil, nil, err
	}
	// This catches mistakes (a file copied into the wrong directory), not
	// attacks: anyone with the key can write any id inside a bundle.
	if b.MachineID != machine {
		return nil, nil, fmt.Errorf("says it is from machine %s", b.MachineID)
	}
	sessions := make([]*model.Session, 0, len(b.Sessions))
	for i, raw := range b.Sessions {
		var s model.Session
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, nil, fmt.Errorf("session %d: %w", i, err)
		}
		sessions = append(sessions, &s)
	}
	return b, sessions, nil
}

// MachineCount counts bundles per machine id in the store.
func MachineCount(store Backend) (map[string]int, error) {
	names, err := store.List()
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, n := range names {
		out[bundleMachine(n)]++
	}
	return out, nil
}
