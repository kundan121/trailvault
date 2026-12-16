package sync

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// Backend stores bundles. Names are slash-separated: "<machine-id>/<file>".
type Backend interface {
	// List returns every bundle name in the store, sorted.
	List() ([]string, error)
	// Read returns one bundle.
	Read(name string) ([]byte, error)
	// Write stores a new bundle. It never replaces an existing one.
	Write(name string, data []byte) error
}

// storeDir is the directory trailvault owns inside the user's folder. The
// version lets a later format live next to this one.
const storeDir = "trailvault-sync/v1"

var (
	machineIDRe  = regexp.MustCompile(`^[0-9a-f]{16}$`)
	bundleNameRe = regexp.MustCompile(`^([0-9a-f]{16})/([0-9]{20}-[0-9a-f]{8}\.age)$`)
)

// NewMachineID returns a random id for this machine. The store uses it as
// the directory name, so the folder doesn't show host names.
func NewMachineID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// bundleName makes a new name for a bundle from machine at t. Names sort in
// the order they were written.
func bundleName(machine string, t time.Time) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%020d-%s.age", machine, t.UnixNano(), hex.EncodeToString(b[:])), nil
}

// bundleMachine returns the machine id in a bundle name, or "" if the name
// isn't one of ours.
func bundleMachine(name string) string {
	m := bundleNameRe.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	return m[1]
}

// Folder keeps bundles in a directory, typically one that Syncthing,
// Dropbox, OneDrive or a network share copies between machines.
type Folder struct {
	root string
}

// NewFolder uses dir (the user's shared folder) as the store.
func NewFolder(dir string) *Folder {
	return &Folder{root: filepath.Join(dir, filepath.FromSlash(storeDir))}
}

// List implements Backend. Files that don't look like bundles (temp files,
// sync-tool conflict copies, notes) are ignored.
func (f *Folder) List() ([]string, error) {
	machines, err := os.ReadDir(f.root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range machines {
		if !m.IsDir() || !machineIDRe.MatchString(m.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(f.root, m.Name()))
		if err != nil {
			return nil, err
		}
		for _, e := range files {
			name := path.Join(m.Name(), e.Name())
			if e.Type().IsRegular() && bundleNameRe.MatchString(name) {
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func (f *Folder) file(name string) (string, error) {
	if !bundleNameRe.MatchString(name) {
		return "", fmt.Errorf("bad bundle name %q", name)
	}
	return filepath.Join(f.root, filepath.FromSlash(name)), nil
}

// Read implements Backend.
func (f *Folder) Read(name string) ([]byte, error) {
	p, err := f.file(name)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// Write implements Backend. The bundle is written to a temp file and renamed
// into place, so a sync tool never copies half a bundle.
func (f *Folder) Write(name string, data []byte) error {
	p, err := f.file(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("bundle %s already exists", name)
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp.Name()) // our own temp file
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}
