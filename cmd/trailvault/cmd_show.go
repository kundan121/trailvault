package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kundan121/trailvault/internal/index"
	"github.com/kundan121/trailvault/internal/model"
	"github.com/kundan121/trailvault/internal/redact"
	"github.com/kundan121/trailvault/internal/render"
	"github.com/kundan121/trailvault/internal/sources"
	"github.com/kundan121/trailvault/internal/sources/claudecode"
	"github.com/kundan121/trailvault/internal/sources/codex"
	"github.com/kundan121/trailvault/internal/sources/synced"
)

var sourceFor = map[model.Agent]sources.Source{
	model.ClaudeCode: claudecode.Source{},
	model.Codex:      codex.Source{},
}

// loadSession finds a session by id or id prefix in the index and reads it
// fresh from its file.
func loadSession(dbPath, ref string) (*model.Session, error) {
	ix, _, err := openIndex(dbPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = ix.Close() }()
	hits, err := ix.Find(ref)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 {
		return nil, fmt.Errorf("no session matches %q (run \"trailvault index\" if it's new)", ref)
	}
	if len(hits) > 1 && hits[0].ID != ref {
		var b strings.Builder
		n := fmt.Sprint(len(hits))
		if len(hits) > index.FindLimit {
			n = fmt.Sprintf("more than %d", index.FindLimit)
			hits = hits[:index.FindLimit]
		}
		fmt.Fprintf(&b, "%q matches %s sessions, use more of the id:", ref, n)
		for _, h := range hits {
			fmt.Fprintf(&b, "\n  %s  %s", h.ID, h.Title)
		}
		return nil, errors.New(b.String())
	}
	return parseHit(hits[0])
}

// parseHit reads the session file behind an index hit.
func parseHit(h index.Hit) (*model.Session, error) {
	src, ok := sourceFor[h.Agent]
	if synced.Owns(h.Path) {
		src, ok = synced.Source{}, true
	}
	if !ok {
		return nil, fmt.Errorf("no reader for agent %q", h.Agent)
	}
	s, _, err := src.Parse(h.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", h.Path, err)
	}
	return s, nil
}

type renderFlags struct {
	context, noReasoning *bool
	tools                *int
}

func addRenderFlags(fs *flag.FlagSet) renderFlags {
	return renderFlags{
		context:     fs.Bool("context", false, "include agent-injected messages (slash commands, environment blocks)"),
		noReasoning: fs.Bool("no-reasoning", false, "leave out thinking / reasoning summaries"),
		tools:       fs.Int("tools", render.DefaultOptions.ToolLines, "lines of each tool output to show (0 hides output, -1 shows all)"),
	}
}

func (r renderFlags) options() render.Options {
	return render.Options{Context: *r.context, Reasoning: !*r.noReasoning, ToolLines: *r.tools}
}

func (a *app) show(args []string) int {
	fs := newFlags("show", "trailvault show [flags] <id>: print a session in the terminal.\n\nThe id can be a unique prefix. Text is shown as is; use --redact before sharing your screen.", a.stderr)
	db := dbFlag(fs)
	rf := addRenderFlags(fs)
	doRedact := fs.Bool("redact", false, "hide secrets")
	asJSON := fs.Bool("json", false, "print the normalized session as JSON")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return usageErr(err)
	}
	if len(pos) != 1 {
		fs.Usage()
		return 2
	}
	s, err := loadSession(*db, pos[0])
	if err != nil {
		return a.errorf("%v", err)
	}
	var rep redact.Report
	if *doRedact {
		s = redact.Session(s, &rep)
	}
	if *asJSON {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(s); err != nil {
			return a.errorf("%v", err)
		}
	} else {
		a.printf("%s", render.Text(s, rf.options()))
	}
	if *doRedact {
		a.reportRedactions(&rep)
	}
	return 0
}

func (a *app) export(args []string) int {
	fs := newFlags("export", "trailvault export [flags] <id>: write a session as Markdown.\n\nSecrets are redacted unless you pass --no-redact.", a.stderr)
	db := dbFlag(fs)
	rf := addRenderFlags(fs)
	_ = fs.Bool("md", true, "Markdown output (the only format for now)")
	out := fs.String("o", "", "write to this file instead of stdout")
	force := fs.Bool("force", false, "overwrite the -o file if it exists")
	noRedact := fs.Bool("no-redact", false, "keep secrets in the output")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return usageErr(err)
	}
	if len(pos) != 1 {
		fs.Usage()
		return 2
	}
	s, err := loadSession(*db, pos[0])
	if err != nil {
		return a.errorf("%v", err)
	}
	var rep redact.Report
	if !*noRedact {
		s = redact.Session(s, &rep)
	}
	md := render.Markdown(s, rf.options())

	if *out == "" {
		a.printf("%s", md)
	} else {
		flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		if *force {
			flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		}
		f, err := os.OpenFile(*out, flags, 0o600)
		if errors.Is(err, os.ErrExist) {
			return a.errorf("%s exists (use --force to overwrite)", *out)
		}
		if err != nil {
			return a.errorf("%v", err)
		}
		_, werr := f.WriteString(md)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			return a.errorf("write %s: %v", *out, errors.Join(werr, cerr))
		}
		_, _ = fmt.Fprintf(a.stderr, "wrote %s\n", *out)
	}
	if *noRedact {
		_, _ = fmt.Fprintln(a.stderr, "warning: redaction is off, the output may contain secrets")
	} else {
		a.reportRedactions(&rep)
	}
	return 0
}

func (a *app) reportRedactions(rep *redact.Report) {
	if rep.Total() == 0 {
		return
	}
	var parts []string
	for _, f := range rep.Findings() {
		parts = append(parts, fmt.Sprintf("%s %d", f.Rule, f.Count))
	}
	_, _ = fmt.Fprintf(a.stderr, "redacted %d secrets (%s)\n", rep.Total(), strings.Join(parts, ", "))
}
