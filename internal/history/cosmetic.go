package history

import (
	"strings"
	"unicode"
)

// Verdict says whether a commit changed what a line means or only how it
// looks or where it is. For cosmetic changes it also says where the line was
// before, so the search can continue from there.
type Verdict struct {
	Cosmetic bool
	// Reason is "reformatted", "re-wrapped", "moved" or "moved and adapted"
	// when Cosmetic.
	Reason string
	// OldPath and OldLine locate the line in the commit's parent.
	OldPath string
	OldLine int
}

const (
	// Lines shorter than this, once normalised ("}", "end", ""), say too
	// little to recognise them in an older version.
	minComparable = 4
	// A line found elsewhere in the commit only counts as moved if it is
	// distinctive enough not to match by accident.
	minMoved = 12
	// Moved lines may also be adapted to their new place (renamed variable,
	// dropped prefix) if they stay at least this similar and this long.
	minAdaptedSimilarity = 0.8
	minAdapted           = 16
	maxCompareLen        = 400
)

// Normalize strips what formatters typically change without changing
// meaning: whitespace, quote style, trailing semicolons and trailing commas
// (at the end of the line or before a closing bracket). Punctuation inside
// the line is kept: "hello, world" and "hello world" differ.
func Normalize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
		case r == '"', r == '`':
			b.WriteRune('\'')
		default:
			b.WriteRune(r)
		}
	}
	out := []rune(b.String())
	kept := out[:0]
	for i, r := range out {
		if r == ',' && (i+1 == len(out) || strings.ContainsRune(")]}", out[i+1])) {
			continue
		}
		kept = append(kept, r)
	}
	return strings.TrimRight(string(kept), ";,")
}

// Classify decides whether the commit described by diffs changed the meaning
// of line (1-based, in the commit's version of path) or only its formatting
// or position.
//
// The test is deliberately conservative: when in doubt the commit is treated
// as meaningful, because skipping a real change would hide the true reason.
// In particular, a line that was edited in place counts as meaningful unless
// only its formatting changed; only lines that come from somewhere else may
// also have been adapted slightly.
func Classify(diffs []FileDiff, path string, line int) Verdict {
	file, hunk := locate(diffs, path, line)
	if hunk == nil || line-hunk.NewStart >= len(hunk.Added) {
		return Verdict{}
	}
	n := Normalize(hunk.Added[line-hunk.NewStart])
	if len(n) < minComparable {
		return Verdict{}
	}
	at := func(fd *FileDiff, h *Hunk, i int) (string, int) { return fd.OldPath, h.OldStart + i }

	// Same place, new formatting.
	for i, r := range hunk.Removed {
		if Normalize(r) == n {
			p, l := at(file, hunk, i)
			return Verdict{Cosmetic: true, Reason: "reformatted", OldPath: p, OldLine: l}
		}
	}
	// Same place, joined from or split across several lines.
	if i := rewrapSource(hunk.Removed, n); i >= 0 {
		p, l := at(file, hunk, i)
		return Verdict{Cosmetic: true, Reason: "re-wrapped", OldPath: p, OldLine: l}
	}
	if len(n) < minMoved {
		return Verdict{}
	}

	// Somewhere else in the commit: moved, possibly adapted on the way.
	best := Verdict{}
	bestSim := 0.0
	for fi := range diffs {
		fd := &diffs[fi]
		for hi := range fd.Hunks {
			h := &fd.Hunks[hi]
			if h == hunk {
				continue
			}
			for i, r := range h.Removed {
				m := Normalize(r)
				if m == n {
					p, l := at(fd, h, i)
					return Verdict{Cosmetic: true, Reason: "moved", OldPath: p, OldLine: l}
				}
				if len(n) < minAdapted || len(m) < minAdapted {
					continue
				}
				if sim := similarity(n, m); sim >= minAdaptedSimilarity && sim > bestSim {
					p, l := at(fd, h, i)
					best, bestSim = Verdict{Cosmetic: true, Reason: "moved and adapted", OldPath: p, OldLine: l}, sim
				}
			}
		}
	}
	return best
}

func locate(diffs []FileDiff, path string, line int) (*FileDiff, *Hunk) {
	for fi := range diffs {
		fd := &diffs[fi]
		if fd.NewPath != path {
			continue
		}
		for hi := range fd.Hunks {
			h := &fd.Hunks[hi]
			if h.NewLines > 0 && line >= h.NewStart && line < h.NewStart+h.NewLines {
				return fd, h
			}
		}
		return fd, nil
	}
	return nil, nil
}

// rewrapSource finds where n came from if the hunk only re-wrapped lines:
// n is part of the removed lines joined together, or a removed line is part
// of n. It returns the index of the removed line n starts in, or -1.
func rewrapSource(removed []string, n string) int {
	norm := make([]string, len(removed))
	starts := make([]int, len(removed))
	var joined strings.Builder
	for i, r := range removed {
		norm[i] = Normalize(r)
		starts[i] = joined.Len()
		joined.WriteString(norm[i])
	}
	if pos := strings.Index(joined.String(), n); pos >= 0 {
		for i := len(starts) - 1; i >= 0; i-- {
			if starts[i] <= pos && norm[i] != "" {
				return i
			}
		}
	}
	return -1
}

// similarity is 1 minus the normalised edit distance of a and b.
func similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) > maxCompareLen || len(rb) > maxCompareLen {
		return 0
	}
	longest := max(len(ra), len(rb))
	if longest == 0 {
		return 1
	}
	if lenDiff := max(len(ra), len(rb)) - min(len(ra), len(rb)); float64(lenDiff) > float64(longest)*(1-minAdaptedSimilarity) {
		return 0 // cannot reach the threshold; skip the quadratic work
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(rb)])/float64(longest)
}
