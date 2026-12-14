package index

import "strings"

// FindLimit is how many prefix matches Find lists.
const FindLimit = 20

// Find returns sessions whose id is ref or starts with ref, exact match
// first, then newest first. Commands use it so people can type the first
// few characters of an id. Up to FindLimit+1 hits come back, so callers
// can tell when there are more than FindLimit.
func (ix *Index) Find(ref string) ([]Hit, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, nil
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(ref)
	rows, err := ix.db.Query(`SELECT `+hitColumns+`, '', 0 FROM sessions s
		WHERE s.id = ? OR s.id LIKE ? ESCAPE '\'
		ORDER BY (s.id = ?) DESC, s.started DESC
		LIMIT ?`, ref, esc+"%", ref, FindLimit+1)
	if err != nil {
		return nil, err
	}
	return collectHits(rows)
}
