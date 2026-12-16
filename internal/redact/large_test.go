package redact

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// goSum and gitLog build one big multi-line string, the way a tool result
// with a lockfile or a long git log reaches String. Per-line tests can't show
// costs that grow with the length of the whole input.
func goSum(r *rand.Rand, lines int) string {
	var b strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&b, "github.com/example/mod%d v1.%d.%d h1:%s=\n", i, i%40, i%9, randFrom(r, b64, 43))
		fmt.Fprintf(&b, "github.com/example/mod%d v1.%d.%d/go.mod h1:%s=\n", i, i%40, i%9, randFrom(r, b64, 43))
	}
	return b.String()
}

func gitLog(r *rand.Rand, commits int) string {
	var b strings.Builder
	for i := 0; i < commits; i++ {
		fmt.Fprintf(&b, "commit %s\nAuthor: Dev <dev@example.com>\nDate:   Mon Dec 14 10:%02d:00 2026 +0000\n\n    fix retry budget in worker %d\n\n", randFrom(r, lowHex, 40), i%60, i)
	}
	return b.String()
}

func TestLargeInputIsFast(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	for _, tc := range []struct {
		name string
		text string
	}{
		{"go.sum", goSum(r, 2000)},
		{"git log", gitLog(r, 3000)},
	} {
		start := time.Now()
		var rep Report
		out := String(tc.text, &rep)
		took := time.Since(start)
		t.Logf("%s: %d KB in %s", tc.name, len(tc.text)>>10, took.Round(time.Millisecond))
		if len(tc.text) < 250<<10 {
			t.Fatalf("%s input is only %d KB", tc.name, len(tc.text)>>10)
		}
		if rep.Total() != 0 || out != tc.text {
			t.Errorf("%s: %d redactions in checksums/hashes, want 0 (%v)", tc.name, rep.Total(), rep.Findings())
		}
		// Linear code does this in well under a second; the quadratic
		// version took minutes. Under -race in Docker this input takes about 5s;
		// the bound leaves room for slow CI runners.
		if took > 60*time.Second {
			t.Errorf("%s: redacting %d KB took %s", tc.name, len(tc.text)>>10, took)
		}
	}
}

func BenchmarkLargeGoSum(b *testing.B) {
	text := goSum(rand.New(rand.NewPCG(3, 3)), 2000)
	b.SetBytes(int64(len(text)))
	for i := 0; i < b.N; i++ {
		String(text, nil)
	}
}

// caughtToken returns a random token the fallback rule catches on its own.
func caughtToken(t *testing.T, r *rand.Rand) string {
	t.Helper()
	for i := 0; i < 100; i++ {
		tok := mixed(r, 40)
		if strings.Contains(String(" "+tok+" ", nil), Placeholder("high-entropy")) {
			return tok
		}
	}
	t.Fatal("no catchable token in 100 tries")
	return ""
}

func TestTokenAtSentenceEnd(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 11))
	tok := caughtToken(t, r)
	for _, in := range []string{
		"my key is " + tok + ".",
		"key: " + tok + ". Next line",
		"use " + tok + ".\nthen",
	} {
		if got := String(in, nil); strings.Contains(got, tok) {
			t.Errorf("token before a full stop survived: %q", got)
		}
	}
	// A dot followed by more token text is part of a longer name.
	if got := String("pkg."+tok+".Field", nil); !strings.Contains(got, tok) {
		t.Errorf("dotted name was redacted: %q", got)
	}
}

func TestQuotedSecretWithPunctuation(t *testing.T) {
	for _, tc := range []struct{ in, gone string }{
		{`password: "Sup3rS3cret;x9"`, "Sup3rS3cret"},
		{`password = "hunter22(abc)xyz"`, "hunter22"},
		{`api_key = 'q8W2e7R5t;yy'`, "q8W2e7R5t"},
	} {
		got := String(tc.in, nil)
		if strings.Contains(got, tc.gone) {
			t.Errorf("%s: secret survived: %q", tc.in, got)
		}
	}
	// A quoted phrase is still left alone.
	in := `"extended master secret" is a TLS extension`
	if got := String(in, nil); got != in {
		t.Errorf("phrase redacted: %q", got)
	}
}
