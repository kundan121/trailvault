package main

import (
	"encoding/json"
	"flag"
	"time"

	"github.com/kundan121/trailvault/internal/sources"
)

func (a *app) index(args []string) int {
	fs := newFlags("index", "trailvault index: scan session files and update the search index.\n\nOnly files whose size or modification time changed are read again.", a.stderr)
	db := dbFlag(fs)
	rf := addRootFlags(fs)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	verbose := fs.Bool("v", false, "list every skipped line")
	if _, err := parseInterspersed(fs, args); err != nil {
		return usageErr(err)
	}
	roots, err := rf.roots()
	if err != nil {
		return a.errorf("%v", err)
	}
	ix, path, err := openIndex(*db)
	if err != nil {
		return a.errorf("%v", err)
	}
	defer func() { _ = ix.Close() }()

	start := time.Now()
	res, err := ix.Update(roots)
	if err != nil {
		return a.errorf("index: %v", err)
	}
	took := time.Since(start)
	st, err := ix.Stats()
	if err != nil {
		return a.errorf("%v", err)
	}

	if *asJSON {
		if res.Warnings == nil {
			res.Warnings = []sources.Warning{}
		}
		out := struct {
			DB       string         `json:"db"`
			Sessions int            `json:"sessions"`
			ByAgent  map[string]int `json:"by_agent"`
			TookMS   int64          `json:"took_ms"`
			Update   any            `json:"update"`
		}{path, st.Sessions, st.ByAgent, took.Milliseconds(), res}
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			return a.errorf("%v", err)
		}
		return 0
	}

	a.printf("%d sessions in the index (claude-code %d, codex %d)\n", st.Sessions, st.ByAgent["claude-code"], st.ByAgent["codex"])
	a.printf("scanned %d files in %s: %d indexed, %d unchanged, %d removed", res.Scanned, took.Round(time.Millisecond), res.Indexed, res.Unchanged, res.Removed)
	if res.Failed > 0 {
		a.printf(", %d failed", res.Failed)
	}
	a.printf("\n")
	if n := len(res.Warnings); n > 0 {
		if *verbose {
			for _, w := range res.Warnings {
				a.printf("  skipped %s\n", w)
			}
		} else {
			a.printf("skipped %d unreadable lines (run with -v to list them)\n", n)
		}
	}
	return 0
}

// usageErr maps flag errors to exit codes: -h is success, anything else is
// a usage error. The flag package has already printed the message.
func usageErr(err error) int {
	if err == flag.ErrHelp {
		return 0
	}
	return 2
}
