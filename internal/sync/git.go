package sync

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// Remote is a Backend that works on a local copy of a store somewhere else.
// Push and Pull call Fetch before reading and Publish after writing.
type Remote interface {
	Backend
	// Fetch brings the local copy up to date with the remote.
	Fetch() error
	// Publish sends everything written locally that the remote doesn't have
	// yet, including bundles left over from an earlier push that failed.
	Publish() error
}

// DefaultGitBranch is the branch bundles go to when none is set.
const DefaultGitBranch = "main"

// publishTries is how often Publish rebases onto the remote and tries again
// when another machine pushed in between.
const publishTries = 5

var gitBranchRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)

// ValidBranch reports whether b is a branch name trailvault accepts: a
// conservative subset of what git check-ref-format allows, so a bad name
// is caught with a clear message instead of a git error later.
func ValidBranch(b string) bool {
	if !gitBranchRe.MatchString(b) || strings.Contains(b, "..") || strings.HasSuffix(b, ".") {
		return false
	}
	for _, part := range strings.Split(b, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// Git keeps bundles in a git repository, typically a private repo on GitHub,
// GitLab or your own server. It runs the git command, so your SSH keys and
// credential helpers work as usual.
//
// The repo is cloned to a working copy in the trailvault home directory.
// Bundles are written there by the folder code, committed and pushed. Each
// machine only adds new files under its own directory, so rebasing onto
// another machine's commits never conflicts. trailvault never force-pushes
// and never rewrites commits that are already on the remote.
type Git struct {
	url    string
	branch string
	dir    string // the working copy
	folder *Folder
	ready  bool
}

// NewGit uses the repository at url (anything "git clone" accepts) on
// branch, with its working copy in dir.
func NewGit(url, branch, dir string) *Git {
	if branch == "" {
		branch = DefaultGitBranch
	}
	return &Git{url: url, branch: branch, dir: dir, folder: NewFolder(dir)}
}

// gitIdentity is the author and committer of every commit trailvault makes
// (including rebased ones), so commits don't carry the user's name, email
// or host name. Signing is off too: a global commit.gpgsign would either
// fail every commit or stamp the user's key ID on it.
var gitIdentity = []string{"-c", "user.name=trailvault", "-c", "user.email=trailvault@localhost", "-c", "commit.gpgsign=false"}

// noHooksDir is a directory that never exists. Pointing core.hooksPath at
// it keeps the user's global hooks (pre-commit, gitleaks, policy hooks)
// out of trailvault's own commits, rebases and pushes.
const noHooksDir = "trailvault-no-hooks"

// git runs one git command in the working copy.
func (g *Git) git(args ...string) (string, error) {
	hooks := "core.hooksPath=" + filepath.ToSlash(filepath.Join(g.dir, ".git", noHooksDir))
	full := append(gitIdentity[:len(gitIdentity):len(gitIdentity)], "-c", hooks)
	cmd := exec.Command("git", append(full, args...)...)
	cmd.Dir = g.dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		// Don't repeat a password someone put in the URL.
		if safe := SafeURL(g.url); safe != g.url {
			msg = strings.ReplaceAll(msg, g.url, safe)
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// ok runs a git command that answers yes (exit 0) or no (exit 1).
func (g *Git) ok(args ...string) (bool, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = g.dir
	var errb bytes.Buffer
	cmd.Stderr = &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, nil
	default:
		return false, fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(errb.String()+" "+err.Error()))
	}
}

// ensure sets up the working copy the first time and keeps the remote URL
// in step with the config.
func (g *Git) ensure() error {
	if g.ready {
		return nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("the git backend needs git installed and on PATH")
	}
	_, err := os.Stat(filepath.Join(g.dir, ".git"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(g.dir, 0o700); err != nil {
			return err
		}
		steps := [][]string{
			{"init", "-q"},
			{"symbolic-ref", "HEAD", "refs/heads/" + g.branch},
			// Bundles are binary; never let line-ending conversion touch them.
			{"config", "core.autocrlf", "false"},
			{"remote", "add", "--", "origin", g.url},
		}
		for _, s := range steps {
			if _, err := g.git(s...); err != nil {
				return err
			}
		}
	case err != nil:
		return err
	default:
		if _, err := g.git("remote", "set-url", "--", "origin", g.url); err != nil {
			return err
		}
	}
	g.ready = true
	return nil
}

func (g *Git) remoteRef() string { return "refs/remotes/origin/" + g.branch }

// hasRef reports whether ref names a commit.
func (g *Git) hasRef(ref string) (bool, error) {
	return g.ok("rev-parse", "-q", "--verify", ref+"^{commit}")
}

// Branch is the branch bundles go to, with the default filled in.
func (g *Git) Branch() string { return g.branch }

// OtherBranches returns the remote's branches as of the last Fetch, but
// only when this machine's branch isn't among them. A non-empty result
// usually means a mistyped --branch: this machine would see nothing from
// the others and push to a branch of its own.
func (g *Git) OtherBranches() ([]string, error) {
	out, err := g.git("for-each-ref", "--format=%(refname)", "refs/remotes/origin/")
	if err != nil {
		return nil, err
	}
	var others []string
	for _, ref := range strings.Fields(out) {
		b := strings.TrimPrefix(ref, "refs/remotes/origin/")
		switch b {
		case g.branch:
			return nil, nil
		case "HEAD":
		default:
			others = append(others, b)
		}
	}
	return others, nil
}

// Fetch implements Remote. Local commits that haven't been pushed yet are
// rebased onto what the other machines pushed.
func (g *Git) Fetch() error {
	if err := g.ensure(); err != nil {
		return err
	}
	if _, err := g.git("fetch", "-q", "origin"); err != nil {
		return err
	}
	remote, err := g.hasRef(g.remoteRef())
	if err != nil || !remote {
		return err // an empty repo: nothing to bring in yet
	}
	local, err := g.hasRef("HEAD")
	if err != nil {
		return err
	}
	if !local {
		_, err := g.git("merge", "-q", "--ff-only", g.remoteRef())
		return err
	}
	if _, err := g.git("rebase", "-q", g.remoteRef()); err != nil {
		// Only abort a rebase that actually started; otherwise git's
		// "No rebase in progress?" would bury the real error.
		if g.rebasing() {
			if _, aerr := g.git("rebase", "--abort"); aerr != nil {
				err = errors.Join(err, aerr)
			}
		}
		return err
	}
	return nil
}

// rebasing reports whether a rebase is stopped half way in the working copy.
func (g *Git) rebasing() bool {
	for _, d := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(filepath.Join(g.dir, ".git", d)); err == nil {
			return true
		}
	}
	return false
}

// Publish implements Remote. It commits any bundles not committed yet and
// pushes. If another machine pushed first, it rebases and tries again.
func (g *Git) Publish() error {
	if err := g.ensure(); err != nil {
		return err
	}
	if _, err := g.git("add", "--", ":(glob)"+storeDir+"/*/*.age"); err != nil {
		return err
	}
	clean, err := g.ok("diff", "--cached", "--quiet")
	if err != nil {
		return err
	}
	if !clean {
		if _, err := g.git("commit", "-q", "--no-verify", "-m", "trailvault: add bundles"); err != nil {
			return err
		}
	}
	if local, err := g.hasRef("HEAD"); err != nil || !local {
		return err // nothing has ever been written here
	}
	var pushErr error
	for i := 0; i < publishTries; i++ {
		if remote, err := g.hasRef(g.remoteRef()); err != nil {
			return err
		} else if remote {
			head, err := g.git("rev-parse", "HEAD")
			if err != nil {
				return err
			}
			theirs, err := g.git("rev-parse", g.remoteRef())
			if err != nil {
				return err
			}
			if head == theirs {
				return nil
			}
		}
		if _, pushErr = g.git("push", "-q", "--no-verify", "origin", "HEAD:refs/heads/"+g.branch); pushErr == nil {
			// Record what the remote now has without another round trip.
			_, err := g.git("update-ref", g.remoteRef(), "HEAD")
			return err
		}
		// Most likely another machine pushed in between. Bring its commits
		// in and try again; if fetching fails too, report both.
		if err := g.Fetch(); err != nil {
			return errors.Join(pushErr, err)
		}
	}
	return pushErr
}

// List implements Backend. It lists the working copy as of the last Fetch.
func (g *Git) List() ([]string, error) {
	if err := g.ensure(); err != nil {
		return nil, err
	}
	return g.folder.List()
}

// Read implements Backend.
func (g *Git) Read(name string) ([]byte, error) { return g.folder.Read(name) }

// Write implements Backend. The bundle is only written to the working copy;
// Publish commits and pushes it.
func (g *Git) Write(name string, data []byte) error {
	if err := g.ensure(); err != nil {
		return err
	}
	return g.folder.Write(name, data)
}

// SafeURL hides a user name or password written into an https URL, for
// printing.
func SafeURL(u string) string {
	scheme, rest, ok := strings.Cut(u, "://")
	if !ok {
		return u
	}
	if at := strings.LastIndex(strings.SplitN(rest, "/", 2)[0], "@"); at >= 0 {
		return scheme + "://***@" + rest[at+1:]
	}
	return u
}
