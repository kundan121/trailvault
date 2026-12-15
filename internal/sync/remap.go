package sync

import (
	"fmt"
	"sort"
	"strings"
)

// Remap rewrites paths from another machine so they make sense on this one,
// for example /home/a/code to C:\Users\a\code.
type Remap struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ParseRemap reads a FROM=TO flag value.
func ParseRemap(s string) (Remap, error) {
	from, to, ok := strings.Cut(s, "=")
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if !ok || from == "" || to == "" {
		return Remap{}, fmt.Errorf("bad remap %q, want FROM=TO", s)
	}
	return Remap{From: from, To: to}, nil
}

// remapper applies the longest matching rule.
type remapper []Remap

func newRemapper(rules []Remap) remapper {
	r := append(remapper(nil), rules...)
	sort.SliceStable(r, func(i, j int) bool { return len(r[i].From) > len(r[j].From) })
	return r
}

// Path rewrites p with the first (longest) rule whose From is a whole-path
// prefix of p. Separators in the rest of the path are changed to the style
// of To. Windows-style prefixes match case-insensitively.
func (r remapper) Path(p string) string {
	if p == "" {
		return p
	}
	for _, rule := range r {
		rest, ok := cutPathPrefix(p, rule.From)
		if !ok {
			continue
		}
		to := strings.TrimRight(rule.To, `/\`)
		sep := "/"
		if windowsStyle(rule.To) {
			sep = `\`
		}
		if rest == "" {
			if to == "" {
				return sep
			}
			return to
		}
		rest = strings.NewReplacer(`/`, sep, `\`, sep).Replace(rest)
		return to + sep + rest
	}
	return p
}

// cutPathPrefix reports whether prefix is p or a parent directory of p, and
// returns the rest of p without its leading separator.
func cutPathPrefix(p, prefix string) (string, bool) {
	norm := func(s string) string { return strings.ReplaceAll(s, `\`, `/`) }
	np, nf := norm(p), strings.TrimRight(norm(prefix), "/")
	if windowsStyle(prefix) {
		np, nf = asciiLower(np), asciiLower(nf)
	}
	if nf == "" { // the prefix was "/"
		if strings.HasPrefix(np, "/") {
			return strings.TrimLeft(p, `/\`), true
		}
		return "", false
	}
	if !strings.HasPrefix(np, nf) {
		return "", false
	}
	if len(np) == len(nf) {
		return "", true
	}
	if np[len(nf)] != '/' {
		return "", false // /home/al is not a parent of /home/alice
	}
	return strings.TrimLeft(p[len(nf):], `/\`), true
}

// asciiLower lowers A-Z only, so byte offsets stay the same as in s.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// windowsStyle reports whether p looks like a Windows path.
func windowsStyle(p string) bool {
	if len(p) >= 2 && p[1] == ':' && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') {
		return true
	}
	return strings.Contains(p, `\`)
}
