package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	tsync "github.com/kundan121/trailvault/internal/sync"
)

const syncUsage = `trailvault sync: copy sessions between your machines, encrypted.

Usage:
  trailvault sync init --folder DIR [flags]   set up this machine with a shared folder
  trailvault sync init --git URL [flags]      or with a private git repo
  trailvault sync push                        send new and changed sessions
  trailvault sync pull                        fetch other machines' sessions and index them
  trailvault sync status                      show the setup and what is in the folder

DIR is a folder your machines already share (Syncthing, Dropbox, OneDrive,
a network share). URL is a git repo only you can read, in any form "git clone"
takes; trailvault runs git, so your SSH keys and credential helpers apply.
Sessions are redacted, then encrypted with age before they leave this machine.
Each machine only ever adds new files under its own directory; nothing is
changed or deleted, and trailvault never force-pushes.

Run "trailvault sync <command> -h" for a command's flags.
`

func (a *app) sync(args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(a.stderr, syncUsage)
		return 2
	}
	switch args[0] {
	case "init":
		return a.syncInit(args[1:])
	case "push":
		return a.syncPush(args[1:])
	case "pull":
		return a.syncPull(args[1:])
	case "status":
		return a.syncStatus(args[1:])
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(a.stdout, syncUsage)
		return 0
	default:
		_, _ = fmt.Fprintf(a.stderr, "trailvault: unknown sync command %q\n\n%s", args[0], syncUsage)
		return 2
	}
}

// remapFlags collects repeated --remap FROM=TO flags.
type remapFlags []tsync.Remap

func (r *remapFlags) String() string { return "" }
func (r *remapFlags) Set(s string) error {
	m, err := tsync.ParseRemap(s)
	if err != nil {
		return err
	}
	*r = append(*r, m)
	return nil
}

func (a *app) syncInit(args []string) int {
	fs := newFlags("sync init", `trailvault sync init --folder DIR | --git URL: set up sync on this machine.

The first machine makes a new key (identity.txt in the trailvault home dir).
Copy that file to each other machine and pass it with --identity there.
Or use --passphrase on every machine instead (read from
$TRAILVAULT_PASSPHRASE, or asked for).`, a.stderr)
	folder := fs.String("folder", "", "shared folder to sync through")
	gitURL := fs.String("git", "", "git repo to sync through (keep it private)")
	branch := fs.String("branch", tsync.DefaultGitBranch, "branch to use with --git")
	name := fs.String("name", "", "a name for this machine, stored only inside the encrypted bundles (default: host name)")
	identity := fs.String("identity", "", "use the key file from your first machine")
	pass := fs.Bool("passphrase", false, "use a passphrase instead of a key file")
	var remaps remapFlags
	fs.Var(&remaps, "remap", "rewrite paths from other machines, FROM=TO (repeatable), e.g. /home/me/code=C:\\Users\\me\\code")
	if _, err := parseInterspersed(fs, args); err != nil {
		return usageErr(err)
	}
	if (*folder == "") == (*gitURL == "") {
		if *folder != "" {
			return a.errorf("use either --folder or --git, not both")
		}
		fs.Usage()
		return 2
	}
	if *pass && *identity != "" {
		return a.errorf("use either --identity or --passphrase, not both")
	}
	home, err := tsync.Home()
	if err != nil {
		return a.errorf("%v", err)
	}
	if _, err := tsync.LoadConfig(home); err == nil {
		return a.errorf("sync is already set up here; edit %s to change it", tsync.ConfigPath(home))
	} else if !errors.Is(err, tsync.ErrNotConfigured) {
		return a.errorf("%v", err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return a.errorf("%v", err)
	}
	id, err := tsync.NewMachineID()
	if err != nil {
		return a.errorf("%v", err)
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	cfg := &tsync.Config{Backend: "folder", MachineID: id, MachineName: *name, Key: tsync.KeyIdentity, Remap: remaps}
	if *gitURL != "" {
		cfg.Backend = "git"
		cfg.Git = &tsync.GitConfig{URL: *gitURL, Branch: *branch}
	} else {
		dir, err := filepath.Abs(*folder)
		if err != nil {
			return a.errorf("%v", err)
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return a.errorf("%s is not a folder", dir)
		}
		cfg.Folder = dir
	}
	if err := cfg.Validate(); err != nil {
		return a.errorf("%v", err)
	}
	store := cfg.Store(home)
	if r, ok := store.(tsync.Remote); ok {
		// Check the repo can be reached before anything is saved.
		if err := r.Fetch(); err != nil {
			return a.errorf("%v", err)
		}
	}
	if g, ok := store.(*tsync.Git); ok {
		others, err := g.OtherBranches()
		if err != nil {
			return a.errorf("%v", err)
		}
		if len(others) > 0 {
			_, _ = fmt.Fprintf(a.stderr, "warning: the repo has no branch %q, only %s.\nIf your other machines sync to one of those, set git.branch in %s.\n",
				g.Branch(), strings.Join(others, ", "), tsync.ConfigPath(home))
		}
	}

	idPath := tsync.IdentityPath(home)
	newKey := false
	switch {
	case *pass:
		cfg.Key = tsync.KeyPassphrase
		if _, err := a.passphraseKey(); err != nil {
			return a.errorf("%v", err)
		}
	case *identity != "":
		if _, err := os.Stat(idPath); err == nil {
			return a.errorf("%s already exists; not replacing it", idPath)
		}
		pub, err := tsync.CopyIdentity(*identity, idPath)
		if err != nil {
			return a.errorf("%v", err)
		}
		a.printf("using key %s\n", pub)
	default:
		if _, err := os.Stat(idPath); err == nil {
			if _, err := tsync.LoadIdentity(idPath); err != nil {
				return a.errorf("%v", err)
			}
			a.printf("using the existing key in %s\n", idPath)
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return a.errorf("%v", err)
		}
		pub, err := tsync.GenerateIdentity(idPath)
		if err != nil {
			return a.errorf("%v", err)
		}
		newKey = true
		a.printf("made a new key %s\nin %s\nCopy that file to your other machines and run \"trailvault sync init --identity <file>\" there.\nKeep it private: anyone with it can read your synced sessions.\n", pub, idPath)
	}
	if err := tsync.SaveConfig(home, cfg); err != nil {
		return a.errorf("%v", err)
	}
	a.printf("sync set up: machine %s (%s), %s\n", cfg.MachineName, cfg.MachineID, cfg.Where())
	if newKey {
		if names, err := store.List(); err == nil && len(names) > 0 {
			_, _ = fmt.Fprintf(a.stderr, "warning: the store already has bundles from other machines. A new key can't read them;\nif they were made with another key, copy that identity.txt here instead.\n")
		}
	}
	return 0
}

// syncSetup loads the config and key.
func (a *app) syncSetup() (string, *tsync.Config, *tsync.Key, error) {
	home, err := tsync.Home()
	if err != nil {
		return "", nil, nil, err
	}
	cfg, err := tsync.LoadConfig(home)
	if err != nil {
		return "", nil, nil, err
	}
	var key *tsync.Key
	if cfg.Key == tsync.KeyPassphrase {
		key, err = a.passphraseKey()
	} else {
		key, err = tsync.LoadIdentity(tsync.IdentityPath(home))
	}
	return home, cfg, key, err
}

// passphraseKey reads the passphrase from $TRAILVAULT_PASSPHRASE or the
// terminal.
func (a *app) passphraseKey() (*tsync.Key, error) {
	pass, ok := os.LookupEnv("TRAILVAULT_PASSPHRASE")
	if !ok {
		fd := int(os.Stdin.Fd())
		if !term.IsTerminal(fd) {
			return nil, errors.New("set TRAILVAULT_PASSPHRASE or run in a terminal to enter the passphrase")
		}
		_, _ = fmt.Fprint(a.stderr, "sync passphrase: ")
		b, err := term.ReadPassword(fd)
		_, _ = fmt.Fprintln(a.stderr)
		if err != nil {
			return nil, err
		}
		pass = string(b)
	}
	return tsync.PassphraseKey(pass)
}

func (a *app) syncPush(args []string) int {
	fs := newFlags("sync push", "trailvault sync push: send sessions that are new or changed since the last push.\n\nSecrets are redacted first; the redacted sessions are encrypted before they are written to the folder or repo.", a.stderr)
	rf := addRootFlags(fs)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if _, err := parseInterspersed(fs, args); err != nil {
		return usageErr(err)
	}
	home, cfg, key, err := a.syncSetup()
	if err != nil {
		return a.errorf("%v", err)
	}
	roots, err := rf.agentRoots()
	if err != nil {
		return a.errorf("%v", err)
	}
	res, err := tsync.Push(home, cfg, key, cfg.Store(home), roots, time.Now())
	if err != nil {
		return a.errorf("push: %v", err)
	}
	if *asJSON {
		return a.writeJSON(res)
	}
	a.printf("pushed %d sessions in %d bundles (%d unchanged", res.Sent, len(res.Bundles), res.Unchanged)
	if res.Failed > 0 {
		a.printf(", %d failed", res.Failed)
	}
	a.printf(")\n")
	if len(res.Redacted) > 0 {
		var parts []string
		total := 0
		for _, f := range res.Redacted {
			parts = append(parts, fmt.Sprintf("%s %d", f.Rule, f.Count))
			total += f.Count
		}
		_, _ = fmt.Fprintf(a.stderr, "redacted %d secrets before encrypting (%s)\n", total, strings.Join(parts, ", "))
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(a.stderr, "warning: %s\n", w)
	}
	return 0
}

func (a *app) syncPull(args []string) int {
	fs := newFlags("sync pull", "trailvault sync pull: fetch sessions other machines pushed, then update the index.", a.stderr)
	db := dbFlag(fs)
	rf := addRootFlags(fs)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if _, err := parseInterspersed(fs, args); err != nil {
		return usageErr(err)
	}
	home, cfg, key, err := a.syncSetup()
	if err != nil {
		return a.errorf("%v", err)
	}
	res, err := tsync.Pull(home, cfg, key, cfg.Store(home))
	if err != nil {
		return a.errorf("pull: %v", err)
	}
	roots, err := rf.roots()
	if err != nil {
		return a.errorf("%v", err)
	}
	ix, _, err := openIndex(*db)
	if err != nil {
		return a.errorf("%v", err)
	}
	defer func() { _ = ix.Close() }()
	if _, err := ix.Update(roots); err != nil {
		return a.errorf("index: %v", err)
	}
	// Bundles that couldn't be read are reported after the rest is in, and
	// make the exit status 1 so cron jobs notice.
	code := 0
	if len(res.Failed) > 0 {
		code = 1
	}
	if *asJSON {
		if c := a.writeJSON(res); c != 0 {
			return c
		}
		return code
	}
	if res.Bundles == 0 {
		a.printf("nothing new from other machines\n")
	} else {
		a.printf("pulled %d sessions from %d bundles (%s) and updated the index\n", res.Sessions, res.Bundles, strings.Join(res.Machines, ", "))
	}
	if res.Older > 0 {
		a.printf("kept %d newer copies over sessions from bundles that arrived late\n", res.Older)
	}
	for _, f := range res.Failed {
		_, _ = fmt.Fprintf(a.stderr, "trailvault: skipped bundle %s: %s\n", f.Name, f.Error)
	}
	if len(res.Failed) > 0 {
		_, _ = fmt.Fprintf(a.stderr, "trailvault: %d bundles could not be read; they will be tried again on the next pull\n", len(res.Failed))
	}
	return code
}

func (a *app) syncStatus(args []string) int {
	fs := newFlags("sync status", "trailvault sync status: show the sync setup and how many bundles each machine has written.", a.stderr)
	if _, err := parseInterspersed(fs, args); err != nil {
		return usageErr(err)
	}
	home, err := tsync.Home()
	if err != nil {
		return a.errorf("%v", err)
	}
	cfg, err := tsync.LoadConfig(home)
	if err != nil {
		return a.errorf("%v", err)
	}
	a.printf("machine  %s (%s)\nstore    %s\nkey      %s\n", cfg.MachineName, cfg.MachineID, cfg.Where(), cfg.Key)
	for _, r := range cfg.Remap {
		a.printf("remap    %s -> %s\n", r.From, r.To)
	}
	store := cfg.Store(home)
	counts, err := tsync.MachineCount(store)
	if err != nil {
		return a.errorf("%v", err)
	}
	if _, ok := store.(tsync.Remote); ok {
		a.printf("(bundle counts are from the local copy, as of the last push or pull)\n")
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		me := ""
		if id == cfg.MachineID {
			me = " (this machine)"
		}
		a.printf("bundles  %s: %d%s\n", id, counts[id], me)
	}
	if len(ids) == 0 {
		a.printf("bundles  none yet\n")
	}
	return 0
}

func (a *app) writeJSON(v any) int {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return a.errorf("%v", err)
	}
	return 0
}
