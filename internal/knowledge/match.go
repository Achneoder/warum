package knowledge

import "context"

// Match is a record with one anchor resolved to the code as it is now.
type Match struct {
	Record   *Record
	Anchor   Anchor
	Location Location
}

// ResolveAll resolves every anchor of every record.
func ResolveAll(ctx context.Context, records []*Record, src Source) []Match {
	var out []Match
	for _, r := range records {
		for _, a := range r.Anchors {
			out = append(out, Match{Record: r, Anchor: a, Location: Resolve(ctx, a, src)})
		}
	}
	return out
}

// At returns the matches whose anchored lines are now at path:line.
func At(matches []Match, path string, line int) []Match {
	var out []Match
	for _, m := range matches {
		if m.Location.Contains(path, line) {
			out = append(out, m)
		}
	}
	return out
}

// Overlapping returns the matches whose anchored lines are now within
// start..end of path, even partly.
func Overlapping(matches []Match, path string, start, end int) []Match {
	var out []Match
	for _, m := range matches {
		l := m.Location
		if l.State != Lost && l.Path == path && l.Start <= end && l.End >= start {
			out = append(out, m)
		}
	}
	return out
}
