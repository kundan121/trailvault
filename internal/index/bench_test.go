package index

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kundan121/agenttrail/internal/model"
)

// The benchmark corpus is generated, never real: 10,000 sessions of
// made-up words with a Zipf distribution (a few very common words, a long
// tail of rare ones), a mix of agents and projects, tool calls with output,
// and a handful of planted words to search for.

const benchSessions = 10000

var (
	benchOnce sync.Once
	benchDir  string
	benchIx   *Index
	benchErr  error
	benchTook time.Duration
	benchSize int64
)

func TestMain(m *testing.M) {
	code := m.Run()
	if benchIx != nil {
		_ = benchIx.Close()
	}
	if benchDir != "" {
		_ = os.RemoveAll(benchDir)
	}
	os.Exit(code)
}

// vocabulary makes n distinct pronounceable fake words plus some common
// programming words, so queries look like real ones.
func vocabulary(r *rand.Rand, n int) []string {
	common := strings.Fields(`the a to and of in is it for that this with on be fix error test file function
		return value config auth token user request response build run go api server client bug update add
		remove change type string list map key path query index search session data cache timeout retry`)
	syl := strings.Fields("ka lo mi ne ru sa ti vo be da fe go hu ji ko la mo nu pi qu re si to ul va we xi yo za")
	seen := map[string]bool{}
	words := append([]string(nil), common...)
	for _, w := range common {
		seen[w] = true
	}
	for len(words) < n {
		var b strings.Builder
		for i := 0; i < 2+r.Intn(3); i++ {
			b.WriteString(syl[r.Intn(len(syl))])
		}
		if w := b.String(); !seen[w] {
			seen[w] = true
			words = append(words, w)
		}
	}
	return words
}

func genSession(r *rand.Rand, z *rand.Zipf, vocab []string, i int) *model.Session {
	text := func(n int) string {
		w := make([]string, n)
		for k := range w {
			w[k] = vocab[z.Uint64()]
		}
		return strings.Join(w, " ")
	}
	agent := model.ClaudeCode
	if i%3 == 0 {
		agent = model.Codex
	}
	project := fmt.Sprintf("proj%02d", i%40)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * 47 * time.Minute)
	s := &model.Session{
		ID:      fmt.Sprintf("bench-%05d", i),
		Agent:   agent,
		Project: project,
		CWD:     "/home/dev/" + project,
		Path:    fmt.Sprintf("/bench/%05d.jsonl", i),
		Started: start,
		Model:   "model-x",
	}
	turns := 5 + r.Intn(20)
	for t := 0; t < turns; t++ {
		at := start.Add(time.Duration(t) * time.Minute)
		s.Messages = append(s.Messages, model.Message{Role: model.User, Time: at, Text: text(8 + r.Intn(30))})
		m := model.Message{Role: model.Assistant, Time: at, Text: text(20 + r.Intn(100))}
		for c := 0; c < r.Intn(3); c++ {
			m.ToolCalls = append(m.ToolCalls, model.ToolCall{Name: "Bash", Input: text(8), Output: text(30 + r.Intn(80))})
		}
		s.Messages = append(s.Messages, m)
	}
	s.Ended = s.Messages[len(s.Messages)-1].Time
	// Planted words: "xylophonebug" in 10 sessions, "quasarleak" in 1.
	if i%1000 == 7 {
		s.Messages[1].Text += " the xylophonebug came back after the retry change"
	}
	if i == 4242 {
		s.Messages[0].Text += " quasarleak in the auth token refresh path"
	}
	s.Finish()
	return s
}

func benchIndex(tb testing.TB) *Index {
	tb.Helper()
	benchOnce.Do(func() {
		benchDir, benchErr = os.MkdirTemp("", "agenttrail-bench-")
		if benchErr != nil {
			return
		}
		path := filepath.Join(benchDir, "index.db")
		benchIx, benchErr = Open(path)
		if benchErr != nil {
			return
		}
		r := rand.New(rand.NewSource(1))
		vocab := vocabulary(r, 20000)
		z := rand.NewZipf(r, 1.1, 1, uint64(len(vocab)-1))
		start := time.Now()
		b, err := benchIx.Begin()
		if err != nil {
			benchErr = err
			return
		}
		defer b.Rollback()
		for i := 0; i < benchSessions; i++ {
			if err := b.Put(genSession(r, z, vocab, i), FileState{Size: 1, MTime: 1}, 0); err != nil {
				benchErr = err
				return
			}
		}
		if benchErr = b.Commit(); benchErr != nil {
			return
		}
		benchTook = time.Since(start)
		if fi, err := os.Stat(path); err == nil {
			benchSize = fi.Size()
		}
	})
	if benchErr != nil {
		tb.Fatal(benchErr)
	}
	return benchIx
}

var benchQueries = []struct {
	name string
	q    Query
	min  int // hits expected, to make sure the query really does work
}{
	{"common_word", Query{Text: "error"}, 20},
	{"two_common_words", Query{Text: "auth token"}, 20},
	{"rare_planted", Query{Text: "quasarleak"}, 1},
	{"ten_planted", Query{Text: "xylophonebug"}, 10},
	{"phrase", Query{Text: `"retry change"`}, 10},
	{"prefix", Query{Text: "xylo*"}, 10},
	{"filtered", Query{Text: "config", Agent: model.Codex, Project: "proj07", Since: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}, 1},
	{"list_recent", Query{}, 20},
}

// BenchmarkSearch10k measures search over 10,000 generated sessions.
// Run: go test -run '^$' -bench Search10k ./internal/index/
func BenchmarkSearch10k(b *testing.B) {
	ix := benchIndex(b)
	b.Logf("corpus: %d sessions, built in %s, db %.1f MB", benchSessions, benchTook.Round(time.Millisecond), float64(benchSize)/1e6)
	for _, bq := range benchQueries {
		b.Run(bq.name, func(b *testing.B) {
			hits, err := ix.Search(bq.q)
			if err != nil {
				b.Fatal(err)
			}
			if len(hits) < bq.min {
				b.Fatalf("%d hits, want at least %d", len(hits), bq.min)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := ix.Search(bq.q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestSearchUnder100ms checks the v0.1 target on the 10k corpus. It builds
// a big index, so it only runs when AGENTTRAIL_BENCH=1.
func TestSearchUnder100ms(t *testing.T) {
	if os.Getenv("AGENTTRAIL_BENCH") == "" {
		t.Skip("set AGENTTRAIL_BENCH=1 to run")
	}
	ix := benchIndex(t)
	t.Logf("corpus: %d sessions, built in %s, db %.1f MB", benchSessions, benchTook.Round(time.Millisecond), float64(benchSize)/1e6)
	for _, bq := range benchQueries {
		const runs = 20
		var worst, total time.Duration
		for i := 0; i < runs; i++ {
			start := time.Now()
			hits, err := ix.Search(bq.q)
			d := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if len(hits) < bq.min {
				t.Fatalf("%s: %d hits, want at least %d", bq.name, len(hits), bq.min)
			}
			total += d
			if d > worst {
				worst = d
			}
		}
		avg := total / runs
		t.Logf("%-17s avg %8s  worst %8s", bq.name, avg.Round(10*time.Microsecond), worst.Round(10*time.Microsecond))
		if avg > 100*time.Millisecond {
			t.Errorf("%s: average %s is over the 100ms target", bq.name, avg)
		}
	}
}
