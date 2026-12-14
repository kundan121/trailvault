package index

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/kundan121/agenttrail/internal/model"
	"github.com/kundan121/agenttrail/internal/sources"
)

// Root is one agent's data directory to index.
type Root struct {
	Source sources.Source
	Dir    string
}

// UpdateResult says what an Update did.
type UpdateResult struct {
	Scanned   int               `json:"scanned"`
	Indexed   int               `json:"indexed"`
	Unchanged int               `json:"unchanged"`
	Removed   int               `json:"removed"`
	Failed    int               `json:"failed"`
	Warnings  []sources.Warning `json:"warnings"`
}

// Update brings the index in line with the files under roots. A file is
// parsed again only if its size or modification time changed since it was
// last indexed. Index entries for files that are gone from a scanned root
// are dropped (the files themselves are never touched).
func (ix *Index) Update(roots []Root) (UpdateResult, error) {
	var res UpdateResult
	known, err := ix.States()
	if err != nil {
		return res, err
	}

	type job struct {
		src  sources.Source
		path string
		st   FileState
	}
	var jobs []job
	seen := map[string]bool{}
	var scannedDirs []string
	for _, r := range roots {
		files, err := r.Source.Discover(r.Dir)
		if err != nil {
			// One unreadable root shouldn't stop the other agents. Its
			// entries stay in the index because the root wasn't scanned.
			res.Failed++
			res.Warnings = append(res.Warnings, sources.Warning{Path: r.Dir, Msg: "cannot scan: " + err.Error()})
			continue
		}
		scannedDirs = append(scannedDirs, r.Dir)
		for _, f := range files {
			fi, err := os.Stat(f)
			if err != nil {
				res.Failed++
				continue
			}
			res.Scanned++
			seen[f] = true
			st := FileState{Size: fi.Size(), MTime: fi.ModTime().UnixNano()}
			if old, ok := known[f]; ok && old == st {
				res.Unchanged++
				continue
			}
			jobs = append(jobs, job{r.Source, f, st})
		}
	}

	type parsed struct {
		job
		s    *model.Session
		warn []sources.Warning
		err  error
	}
	in := make(chan job)
	out := make(chan parsed)
	var wg sync.WaitGroup
	for i := 0; i < runtime.GOMAXPROCS(0); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range in {
				s, w, err := j.src.Parse(j.path)
				out <- parsed{j, s, w, err}
			}
		}()
	}
	go func() {
		for _, j := range jobs {
			in <- j
		}
		close(in)
		wg.Wait()
		close(out)
	}()

	b, err := ix.Begin()
	if err != nil {
		// Drain so the workers can exit.
		for range out {
		}
		return res, err
	}
	defer b.Rollback()
	var firstErr error
	for p := range out {
		if firstErr != nil {
			continue // drain
		}
		if p.err != nil {
			res.Failed++
			res.Warnings = append(res.Warnings, sources.Warning{Path: p.path, Msg: p.err.Error()})
			// Don't keep serving the old content of a file we can no
			// longer read.
			if err := b.Remove(p.path); err != nil {
				firstErr = err
			}
			continue
		}
		res.Warnings = append(res.Warnings, p.warn...)
		if err := b.Put(p.s, p.st, len(p.warn)); err != nil {
			firstErr = err
			continue
		}
		res.Indexed++
	}
	if firstErr != nil {
		return res, firstErr
	}
	for path := range known {
		if !seen[path] && under(path, scannedDirs) {
			if err := b.Remove(path); err != nil {
				return res, err
			}
			res.Removed++
		}
	}
	return res, b.Commit()
}

// under reports whether path is inside one of dirs.
func under(path string, dirs []string) bool {
	for _, d := range dirs {
		rel, err := filepath.Rel(d, path)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}
