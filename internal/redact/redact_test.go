package redact

import (
	"strings"
	"testing"

	"github.com/kundan121/trailvault/internal/model"
)

// Fake secrets are assembled at run time so no secret-shaped literal sits
// in the repo (and secret scanners don't flag the test file).
func rep(s string, n int) string { return strings.Repeat(s, n) }

func fakes() map[string]string {
	return map[string]string{
		"anthropic-key":     "sk-" + "ant-api03-" + rep("Ab9_", 12),
		"openai-key":        "sk-" + "proj-" + rep("xY7", 12),
		"github-token":      "gh" + "p_" + rep("a1B2", 9),
		"gitlab-token":      "gl" + "pat-" + rep("Zz9", 8),
		"aws-access-key":    "AK" + "IA" + rep("Q7", 8),
		"aws-secret-key":    "aws_secret_access_key = " + rep("wJal", 10),
		"slack-token":       "xo" + "xb-" + "1234567890-" + rep("ab", 8),
		"stripe-key":        "sk" + "_live_" + rep("4eC3", 6),
		"google-api-key":    "AI" + "za" + rep("Sy1", 11) + "xy",
		"jwt":               "ey" + "JhbGciOiJIUzI1NiJ9." + "ey" + "JzdWIiOiIxMjM0In0." + rep("sIg", 6),
		"url-password":      "postgres://app:" + "hunter2hunter2" + "@db.internal:5432/app",
		"bearer-token":      "Authorization: Bearer " + rep("tok3n", 5),
		"secret-assignment": `DB_PASSWORD="` + "c0rrect-h0rse-battery" + `"`,
		"private-key":       "-----BEGIN " + "OPENSSH PRIVATE KEY-----\n" + rep("b3BlbnNzaC1rZXk", 4) + "\n-----END " + "OPENSSH PRIVATE KEY-----",
	}
}

func TestEveryRuleCatchesItsFake(t *testing.T) {
	for rule, secret := range fakes() {
		var r Report
		got := String("before "+secret+" after", &r)
		if !strings.Contains(got, Placeholder(rule)) {
			t.Errorf("%s: not redacted as %s: %q", rule, rule, got)
		}
		if r.Total() != 1 {
			t.Errorf("%s: %d redactions, want 1 (%v)", rule, r.Total(), r.Findings())
		}
		if !strings.HasPrefix(got, "before ") || !strings.HasSuffix(got, " after") {
			t.Errorf("%s: surrounding text damaged: %q", rule, got)
		}
	}
}

func TestKeepsLabelForAssignments(t *testing.T) {
	got := String(`password: "`+"s3cretValue99"+`"`, nil)
	if got != `password: "[REDACTED:secret-assignment]"` {
		t.Errorf("got %q", got)
	}
	got = String("postgres://app:"+"hunter2hunter2"+"@db/x", nil)
	if got != "postgres://app:[REDACTED:url-password]@db/x" {
		t.Errorf("got %q", got)
	}
}

func TestAssignmentValues(t *testing.T) {
	for in, want := range map[string]bool{
		`password="correcthorsebattery"`: true,  // quoted literal, letters only
		`API_KEY=` + "abc123def456ghi":   true,  // unquoted, has digits
		`secret: cfg.ClientSecret`:       false, // identifier
		`password = os.Getenv("X")`:      false, // call
		`passwd=getpass()`:               false,
		// .env / shell lines are literals even when letters only.
		`DB_PASSWORD=` + "correcthorsebattery":            true,
		"export API_KEY=" + "correcthorsebattery\nNEXT=1": true,
		"  CLIENT_SECRET=" + "correcthorsebattery  ":      true,
		`x.password=cfg.dbPassword`:                       true, // .properties line
		`if password=cfg.dbPassword then`:                 false,
		`api_key=$API_KEY_VALUE`:                          false, // variable reference
		`export TOKEN_SECRET=$OTHER_SECRET`:               false,
		`password_reset_url: https://example.com/reset`:   false, // plain URL
		// A URL with a query is not skipped: the query may hold the key.
		`api_key: https://api.example.com/v1?api_key=` + "abcd1234efgh5678": true,
		"AWS_SECRET_ACCESS_KEY=" + rep("A", 40) + "TAIL":                    true,
		// False positives found on the Go standard library (corpus_test.go).
		`SECRETMEM_MAGIC = 0x5345434d`:                               false,
		`"secret": "㊙️",`:                                            false,
		`const extendedMasterSecretLabel = "extended master secret"`: false,
		`// groupname:password:GID:user_list`:                        false,
		`password = 12345678`:                                        false,
		`PIN_PASSWORD=` + "12345678":                                 true, // .env line
		`password: "` + "12345678" + `"`:                             true, // quoted
	} {
		if got := String(in, nil) != in; got != want {
			t.Errorf("%q: redacted=%v, want %v", in, got, want)
		}
	}
}

func TestAWSSecretKeyNoTail(t *testing.T) {
	in := "aws_secret_access_key = " + rep("Ab1/", 10) + "\n"
	if got := String(in, nil); got != "aws_secret_access_key = [REDACTED:aws-secret-key]\n" {
		t.Errorf("got %q", got)
	}
	in = "aws_secret_access_key = " + rep("Ab1/", 11)
	if got := String(in, nil); strings.Contains(got, "Ab1/") {
		t.Errorf("part of a longer value left: %q", got)
	}
}

func TestNormalTextUntouched(t *testing.T) {
	normal := []string{
		"The password field must be at least 8 characters.",
		"Set the token TTL to 24 hours in middleware/auth.go.",
		"const tokenTTL = 24 * time.Hour",
		"func (s *Session) Secret() string { return s.secret }",
		"git commit -m \"fix: rotate api key handling\"",
		"see https://example.com/docs/auth#tokens for details",
		"sha256:3b1f0c9e2d4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c",
		"uuid 019a4c2e-7b1d-7f30-9a52-3c8e1d0f2a11",
		"the skeleton key-value store",
		"password = os.Getenv(\"DB_PASSWORD\")",
	}
	for _, s := range normal {
		var r Report
		if got := String(s, &r); got != s {
			t.Errorf("false positive (%v):\n  in:  %q\n  out: %q", r.Findings(), s, got)
		}
	}
}

func TestIdempotent(t *testing.T) {
	once := String("key "+fakes()["github-token"], nil)
	var r Report
	if twice := String(once, &r); twice != once || r.Total() != 0 {
		t.Errorf("second pass changed text or counted again: %q (%d)", twice, r.Total())
	}
}

func TestReportFindingsSorted(t *testing.T) {
	var r Report
	f := fakes()
	String(f["jwt"]+" "+f["aws-access-key"]+" "+f["aws-access-key"], &r)
	got := r.Findings()
	if len(got) != 2 || got[0].Rule != "aws-access-key" || got[0].Count != 2 || got[1].Rule != "jwt" {
		t.Errorf("findings %+v", got)
	}
}

func TestSessionCopies(t *testing.T) {
	tok := fakes()["github-token"]
	s := &model.Session{
		Title: "push with " + tok,
		Path:  "/home/u/.claude/projects/-tmp-" + tok + "/s.jsonl",
		CWD:   "/tmp/" + tok, Project: tok, GitBranch: "fix/" + tok,
		Files: []string{"/tmp/" + tok + "/a.go"},
		Messages: []model.Message{{
			Role: model.User, Text: "use " + tok,
			ToolCalls: []model.ToolCall{{Name: "Bash", Input: "export GH=" + tok, Output: tok}},
		}},
	}
	var r Report
	c := Session(s, &r)
	if r.Total() != 9 {
		t.Errorf("redacted %d, want 9", r.Total())
	}
	if strings.Contains(c.Path+c.Title+c.CWD+c.Project+c.GitBranch+c.Files[0]+c.Messages[0].Text+c.Messages[0].ToolCalls[0].Input+c.Messages[0].ToolCalls[0].Output, tok) {
		t.Error("token left in copy")
	}
	if !strings.Contains(s.Messages[0].ToolCalls[0].Output, tok) || !strings.Contains(s.Files[0], tok) {
		t.Error("original was modified")
	}
}

// A title cut from the first prompt can stop in the middle of a secret,
// leaving a stub no rule matches. It must come from the redacted prompt.
func TestDerivedTitleCutsNoSecret(t *testing.T) {
	tok := fakes()["github-token"]
	prompt := "Why does the nightly billing job retry forever? The deploy uses " + tok + " to pull"
	s := &model.Session{Messages: []model.Message{{Role: model.User, Text: prompt}}}
	s.Finish()
	if !strings.Contains(s.Title, tok[:6]) || strings.Contains(s.Title, tok) {
		t.Fatalf("test setup: want the title to hold a stub of the token, got %q", s.Title)
	}
	var r Report
	c := Session(s, &r)
	if strings.Contains(c.Title, tok[:6]) {
		t.Errorf("title still holds part of the token: %q", c.Title)
	}
	if !strings.HasPrefix(c.Title, "Why does the nightly billing job") {
		t.Errorf("title = %q", c.Title)
	}
	if r.Total() != 1 {
		t.Errorf("counted %d redactions, want 1", r.Total())
	}
	// A title the agent stored itself is redacted as text.
	s2 := &model.Session{Title: "deploy with " + tok, Messages: s.Messages}
	if c := Session(s2, nil); strings.Contains(c.Title, tok) {
		t.Errorf("stored title not redacted: %q", c.Title)
	}
}
