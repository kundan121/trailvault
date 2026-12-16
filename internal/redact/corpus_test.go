package redact

import (
	"bufio"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The fake-secret corpus is generated, not committed: every secret is
// built from a seeded random source at run time, so the repo holds no
// secret-shaped strings.

const (
	alnum  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b64    = alnum + "+/"
	urlB64 = alnum + "_-"
	lowHex = "0123456789abcdef"
)

func randFrom(r *rand.Rand, set string, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = set[r.IntN(len(set))]
	}
	return string(b)
}

// mixed is random alnum with at least two upper, lower and digit
// characters, like most real API tokens.
func mixed(r *rand.Rand, n int) string {
	for {
		s := randFrom(r, alnum, n)
		var u, l, d int
		for _, c := range s {
			switch {
			case c >= 'A' && c <= 'Z':
				u++
			case c >= 'a' && c <= 'z':
				l++
			default:
				d++
			}
		}
		if u >= 2 && l >= 2 && d >= 2 {
			return s
		}
	}
}

// fakeSecret is one generated secret: text is what appears in the input,
// secret is the part that must not survive redaction.
type fakeSecret struct{ text, secret string }

func same(s string) fakeSecret { return fakeSecret{s, s} }

// generators makes one fake per rule. Prefixes are split so the source
// file itself contains no complete token prefix.
var generators = map[string]func(r *rand.Rand) fakeSecret{
	"anthropic-key": func(r *rand.Rand) fakeSecret { return same("sk-" + "ant-api03-" + randFrom(r, urlB64, 93)) },
	"openai-key": func(r *rand.Rand) fakeSecret {
		return same("sk-" + []string{"", "proj-", "svcacct-"}[r.IntN(3)] + randFrom(r, urlB64, 48))
	},
	"github-token": func(r *rand.Rand) fakeSecret {
		if r.IntN(2) == 0 {
			return same("gh" + string("pousr"[r.IntN(5)]) + "_" + randFrom(r, alnum, 36))
		}
		return same("github_" + "pat_" + randFrom(r, alnum, 22) + "_" + randFrom(r, alnum, 59))
	},
	"gitlab-token": func(r *rand.Rand) fakeSecret { return same("gl" + "pat-" + randFrom(r, urlB64, 20)) },
	"aws-access-key": func(r *rand.Rand) fakeSecret {
		return same([]string{"AK" + "IA", "AS" + "IA"}[r.IntN(2)] + randFrom(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", 16))
	},
	"aws-secret-key": func(r *rand.Rand) fakeSecret {
		v := randFrom(r, b64, 40)
		label := []string{"aws_secret_access_key = ", "AWS_SECRET_ACCESS_KEY=", `"aws_secret_access_key": "`, "awsSecretAccessKey: "}[r.IntN(4)]
		return fakeSecret{label + v, v}
	},
	"slack-token": func(r *rand.Rand) fakeSecret {
		return same("xo" + "x" + string("bpas"[r.IntN(4)]) + "-" + randFrom(r, "0123456789", 12) + "-" + mixed(r, 24))
	},
	"stripe-key":        func(r *rand.Rand) fakeSecret { return same([]string{"sk", "rk"}[r.IntN(2)] + "_live_" + mixed(r, 24)) },
	"google-api-key":    func(r *rand.Rand) fakeSecret { return same("AI" + "za" + randFrom(r, urlB64, 35)) },
	"npm-token":         func(r *rand.Rand) fakeSecret { return same("npm" + "_" + mixed(r, 36)) },
	"huggingface-token": func(r *rand.Rand) fakeSecret { return same("hf" + "_" + mixed(r, 34)) },
	"pypi-token":        func(r *rand.Rand) fakeSecret { return same("pypi-" + "AgE" + randFrom(r, urlB64, 120)) },
	"sendgrid-key": func(r *rand.Rand) fakeSecret {
		return same("S" + "G." + randFrom(r, urlB64, 22) + "." + randFrom(r, urlB64, 43))
	},
	"digitalocean-token": func(r *rand.Rand) fakeSecret {
		return same("do" + string("por"[r.IntN(3)]) + "_v1_" + randFrom(r, lowHex, 64))
	},
	"slack-webhook": func(r *rand.Rand) fakeSecret {
		p := "T" + randFrom(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", 10) + "/B" + randFrom(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", 10) + "/" + mixed(r, 24)
		return fakeSecret{"https://hooks." + "slack.com/services/" + p, p}
	},
	"discord-webhook": func(r *rand.Rand) fakeSecret {
		p := randFrom(r, "0123456789", 18) + "/" + randFrom(r, urlB64, 68)
		return fakeSecret{"https://discord." + "com/api/webhooks/" + p, p}
	},
	"jwt": func(r *rand.Rand) fakeSecret {
		return same("ey" + "J" + randFrom(r, urlB64, 30) + ".ey" + "J" + randFrom(r, urlB64, 60) + "." + randFrom(r, urlB64, 43))
	},
	"url-password": func(r *rand.Rand) fakeSecret {
		pw := mixed(r, 8+r.IntN(16))
		scheme := []string{"postgres", "mysql", "redis", "amqp", "https", "mongodb+srv"}[r.IntN(6)]
		return fakeSecret{scheme + "://app_user:" + pw + "@db" + fmt.Sprint(r.IntN(9)) + ".internal:5432/main", pw}
	},
	"bearer-token": func(r *rand.Rand) fakeSecret {
		t := randFrom(r, urlB64+".~", 20+r.IntN(40))
		return fakeSecret{[]string{"Authorization: Bearer ", "authorization: bearer ", "AUTHORIZATION: Bearer "}[r.IntN(3)] + t, t}
	},
	"secret-assignment": func(r *rand.Rand) fakeSecret {
		v := mixed(r, 10+r.IntN(20))
		name := []string{"DB_PASSWORD", "password", "client_secret", "API_KEY", "apiKey", "access_token", "SMTP_PASSWD", "app.secret"}[r.IntN(8)]
		form := []string{"%s=%s", `%s="%s"`, "%s: %s", `"%s": "%s"`, "%s = '%s'"}[r.IntN(5)]
		return fakeSecret{fmt.Sprintf(form, name, v), v}
	},
	"private-key": func(r *rand.Rand) fakeSecret {
		kind := []string{"RSA ", "EC ", "OPENSSH ", ""}[r.IntN(4)]
		var body strings.Builder
		for range 3 + r.IntN(10) {
			body.WriteString(randFrom(r, b64, 64) + "\n")
		}
		s := "-----BEGIN " + kind + "PRIVATE KEY-----\n" + body.String() + "-----END " + kind + "PRIVATE KEY-----"
		return fakeSecret{s, strings.TrimSpace(body.String())}
	},
	// Uniform random base62, with no help: see TestHighEntropyRecall.
	"high-entropy": func(r *rand.Rand) fakeSecret { return same(randFrom(r, alnum, 32+r.IntN(33))) },
}

// contexts are the places a secret shows up in agent sessions. Each takes
// the generated text.
var contexts = []func(s string) string{
	func(s string) string { return s },
	func(s string) string { return "using " + s + " for now" },
	func(s string) string { return "TOKEN=" + s },
	func(s string) string { return "export TOKEN=" + s + "\n" },
	func(s string) string { return `{"token": "` + s + `", "ok": true}` },
	func(s string) string { return "token: " + s + "\nregion: eu-west-1" },
	func(s string) string { return `curl -H "X-Token: ` + s + `" https://api.example.com/v1/items` },
	func(s string) string { return `const token = "` + s + `";` },
	func(s string) string { return "2026-11-20T10:00:00Z INFO auth ok key=" + s + " user=dev" },
	func(s string) string { return "| `" + s + "` |" },
}

func TestFakeSecretCorpus(t *testing.T) {
	const perRule = 300
	r := rand.New(rand.NewPCG(20261215, 1))
	rules := make([]string, 0, len(generators))
	for name := range generators {
		rules = append(rules, name)
	}
	sort.Strings(rules)
	for _, rule := range Rules {
		if generators[rule.Name] == nil {
			t.Errorf("rule %s has no generator", rule.Name)
		}
	}
	total, caught, wrongRule := 0, 0, 0
	for _, name := range rules {
		if name == "high-entropy" {
			continue // a fallback with a measured recall, not a 100% rule
		}
		missed := 0
		for i := 0; i < perRule; i++ {
			fake := generators[name](r)
			in := contexts[i%len(contexts)](fake.text)
			var rep Report
			out := String(in, &rep)
			total++
			if strings.Contains(out, fake.secret) {
				missed++
				if missed <= 3 {
					t.Errorf("%s: secret survived\n  in:  %q\n  out: %q", name, in, out)
				}
				continue
			}
			caught++
			if !strings.Contains(out, Placeholder(name)) {
				wrongRule++
				if wrongRule <= 5 {
					t.Logf("%s caught by another rule: %v in %q", name, rep.Findings(), out)
				}
			}
		}
		if missed > 0 {
			t.Errorf("%s: %d of %d missed", name, missed, perRule)
		}
	}
	t.Logf("fake-secret corpus: %d/%d caught (%.1f%%), %d labelled by a different rule, %d known-format rules x %d samples over %d contexts",
		caught, total, 100*float64(caught)/float64(total), wrongRule, len(rules)-1, perRule, len(contexts))
}

// TestHighEntropyRecall measures the fallback rule on uniformly random
// base62 tokens of 32 to 64 characters. Some are left alone on purpose
// (no digit, or word-like by chance), so this checks a floor rather than
// 100%.
func TestHighEntropyRecall(t *testing.T) {
	const n = 5000
	r := rand.New(rand.NewPCG(7, 7))
	caught := 0
	for i := 0; i < n; i++ {
		fake := generators["high-entropy"](r)
		in := contexts[i%len(contexts)](fake.text)
		if out := String(in, nil); !strings.Contains(out, fake.secret) {
			caught++
		}
	}
	recall := float64(caught) / n
	t.Logf("high-entropy recall on random base62 (32-64 chars): %d/%d = %.1f%%", caught, n, 100*recall)
	if recall < 0.95 {
		t.Errorf("recall %.1f%% is below the 95%% floor", 100*recall)
	}
}

// TestNormalCorpus runs the committed sample of everyday agent output
// (testdata/normal.txt): build and test logs, git output, lockfiles, hashes,
// UUIDs, code. Nothing in it is a secret, so nothing may be redacted.
func TestNormalCorpus(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "normal.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	hits := 0
	for i, line := range lines {
		var rep Report
		if out := String(line, &rep); out != line {
			hits++
			t.Errorf("line %d false positive %v:\n  %q\n  %q", i+1, rep.Findings(), line, out)
		}
	}
	t.Logf("normal corpus: %d lines, %d bytes, %d false positives", len(lines), len(b), hits)
}

// TestFalsePositiveRate measures how often redaction fires on a directory
// of ordinary text, by default skipped. Point it at real source code with
// no secrets in it, e.g. the Go standard library inside the Go image:
//
//	TRAILVAULT_FP_DIR=$(go env GOROOT)/src go test -run FalsePositiveRate -v ./internal/redact/
//
// Test files and testdata directories are skipped (they hold test keys on
// purpose). Every hit on this corpus is counted as a false positive.
func TestFalsePositiveRate(t *testing.T) {
	dir := os.Getenv("TRAILVAULT_FP_DIR")
	if dir == "" {
		t.Skip("set TRAILVAULT_FP_DIR to measure")
	}
	exts := map[string]bool{".go": true, ".md": true, ".txt": true, ".json": true, ".yaml": true, ".yml": true, ".sh": true, ".html": true, ".s": true}
	var files, lines, size int
	perRule := map[string]int{}
	var samples []string
	sampled := map[string]int{}
	perRuleSamples := 5
	if n, err := strconv.Atoi(os.Getenv("TRAILVAULT_FP_SAMPLES")); err == nil {
		perRuleSamples = n
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !exts[filepath.Ext(p)] || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer func() { _ = f.Close() }()
		files++
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			lines++
			size += len(line) + 1
			var rep Report
			if out := String(line, &rep); out != line {
				for _, fd := range rep.Findings() {
					perRule[fd.Rule] += fd.Count
				}
				first := rep.Findings()[0].Rule
				sampled[first]++
				if sampled[first] <= perRuleSamples {
					rel, _ := filepath.Rel(dir, p)
					samples = append(samples, fmt.Sprintf("%s: %v\n    %.160q", rel, rep.Findings(), line))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hits := 0
	names := make([]string, 0, len(perRule))
	for k, v := range perRule {
		hits += v
		names = append(names, k)
	}
	sort.Strings(names)
	for _, s := range samples {
		t.Log(s)
	}
	t.Logf("scanned %d files, %d lines, %.1f MB", files, lines, float64(size)/1e6)
	t.Logf("false positives: %d (%.2f per 10k lines, %.2f per MB)", hits, 1e4*float64(hits)/float64(max(lines, 1)), float64(hits)/(float64(size)/1e6))
	for _, k := range names {
		t.Logf("  %-20s %d", k, perRule[k])
	}
}
