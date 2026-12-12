package history

import (
	"slices"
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
	// Joined lists, for a line joined from several, every old line that
	// contributed something comparable, OldLine among them. Each may have
	// its own history.
	Joined []int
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
// meaning: whitespace outside string literals, single versus double quotes
// (backticks are kept: template literals and raw strings mean something
// else), trailing semicolons and trailing commas (at the end of the line or
// before a closing bracket). Punctuation is kept: "hello, world" and
// "hello world" differ, and so do "a b" and "ab", because formatters never
// change the inside of a string.
//
// Strings are recognised without knowing the language: a quote that closes
// on the same line, where a ' opens one only if no letter or digit comes
// right before it (so "don't" in a comment is not one). A misread string
// only makes the comparison stricter.
func Normalize(s string) string {
	rs := []rune(s)
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case unicode.IsSpace(r):
		case (r == '"' || r == '`' || r == '\'' && opensQuote(rs, i)) && closesOnLine(rs, i):
			end := closesAt(rs, i)
			out = append(out, quoteOf(r))
			out = append(out, rs[i+1:end]...)
			out = append(out, quoteOf(r))
			i = end
		case r == ',' && closesBracketOrEnds(rs, i+1):
		default:
			out = append(out, quoteOf(r))
		}
	}
	return strings.TrimRight(string(out), ";,")
}

// quoteOf maps double quotes to single ones; other runes stay.
func quoteOf(r rune) rune {
	if r == '"' {
		return '\''
	}
	return r
}

// opensQuote reports whether the ' at i can start a string: not right after
// a letter or digit, as in "don't".
func opensQuote(rs []rune, i int) bool {
	return i == 0 || !unicode.IsLetter(rs[i-1]) && !unicode.IsDigit(rs[i-1])
}

func closesOnLine(rs []rune, i int) bool { return closesAt(rs, i) > 0 }

// closesAt returns the index of the quote that closes the one at i on the
// same line, honouring backslash escapes, or -1.
func closesAt(rs []rune, i int) int {
	for j := i + 1; j < len(rs); j++ {
		switch rs[j] {
		case '\\':
			j++
		case '\n':
			return -1
		case rs[i]:
			return j
		}
	}
	return -1
}

// closesBracketOrEnds reports whether only whitespace stands between i and
// a closing bracket or the end: a comma there is a trailing comma.
func closesBracketOrEnds(rs []rune, i int) bool {
	for ; i < len(rs); i++ {
		if !unicode.IsSpace(rs[i]) {
			return strings.ContainsRune(")]}", rs[i])
		}
	}
	return true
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
	if src, from, ok := rewrapSource(hunk.Removed, hunk.Added, line-hunk.NewStart); ok {
		p, l := at(file, hunk, src)
		v := Verdict{Cosmetic: true, Reason: "re-wrapped", OldPath: p, OldLine: l}
		if len(from) > 1 {
			for _, i := range from {
				_, fl := at(file, hunk, i)
				v.Joined = append(v.Joined, fl)
			}
		}
		return v
	}
	if len(n) < minMoved {
		return Verdict{}
	}

	// Somewhere else in the commit: moved, possibly adapted on the way. A
	// line that matches in more than one place is ambiguous: large
	// refactorings remove "accountId: string," many times, and following
	// an arbitrary copy would invent an origin. The walk stops there.
	var moved, adapted []Verdict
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
					moved = append(moved, Verdict{Cosmetic: true, Reason: "moved", OldPath: p, OldLine: l})
					continue
				}
				// A line edited in place is only cosmetic if its formatting
				// alone changed; resemblance to a line elsewhere proves
				// nothing about it.
				if len(moved) > 0 || len(hunk.Removed) > 0 || len(n) < minAdapted || len(m) < minAdapted {
					continue
				}
				sim := similarity(n, m)
				if sim < minAdaptedSimilarity || sim < bestSim {
					continue
				}
				if sim > bestSim {
					adapted, bestSim = adapted[:0], sim
				}
				p, l := at(fd, h, i)
				adapted = append(adapted, Verdict{Cosmetic: true, Reason: "moved and adapted", OldPath: p, OldLine: l})
			}
		}
	}
	switch {
	case len(moved) == 1:
		return moved[0]
	case len(moved) == 0 && len(adapted) == 1:
		return adapted[0]
	}
	return Verdict{}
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

// maxWrap bounds how many lines one statement may be wrapped across.
const maxWrap = 50

// rewrapSource decides whether added[idx] is part of a run of whole lines
// that reads the same as a run of whole removed lines once normalised: the
// lines were only joined or split. Runs are matched from the start of the
// hunk and from its end, so a real change elsewhere in the hunk does not
// hide a rewrap before or after it, and a removed word (await x() to x())
// is never cosmetic. It returns the removed line where added[idx] starts and
// the removed lines it draws on.
func rewrapSource(removed, added []string, idx int) (int, []int, bool) {
	if src, from, ok := alignRuns(removed, added, idx, false); ok {
		return src, from, true
	}
	return alignRuns(removed, added, idx, true)
}

// alignRuns cuts both sides into runs that normalise to the same text,
// working forwards or backwards, until they stop matching.
func alignRuns(removed, added []string, idx int, backwards bool) (int, []int, bool) {
	r, a := removed, added
	if backwards {
		r, a = reversed(removed), reversed(added)
		idx = len(added) - 1 - idx
	}
	// join normalises lines lo..hi-1 of side in their original order.
	join := func(side []string, lo, hi int) string {
		part := side[lo:hi]
		if backwards {
			part = reversed(part)
		}
		return Normalize(strings.Join(part, "\n"))
	}
	i, k := 0, 0
	for k <= idx {
		si, sk := i, k
		var x, y string // the removed and added run so far
		for x != y || x == "" {
			switch {
			case len(x) <= len(y) && i < len(r) && i-si < maxWrap:
				i++
				x = join(r, si, i)
			case k < len(a) && k-sk < maxWrap:
				k++
				y = join(a, sk, k)
			case i < len(r) && i-si < maxWrap:
				i++
				x = join(r, si, i)
			default:
				return 0, nil, false
			}
			if !extends(x, y, backwards) && !extends(y, x, backwards) {
				return 0, nil, false
			}
		}
		if idx >= k {
			continue
		}
		// The run holds added[idx]: find the removed lines under it, by
		// offsets into the run's text in its original order.
		start := len(join(a, sk, idx))
		if backwards {
			start = len(y) - len(join(a, sk, idx+1))
		}
		end := start + len(Normalize(a[idx]))
		src, srcLo := -1, -1
		var from []int
		for j := si; j < i; j++ {
			lo, hi := len(join(r, si, j)), len(join(r, si, j+1))
			orig := j
			if backwards {
				lo, hi = len(x)-hi, len(x)-lo
				orig = len(r) - 1 - j
			}
			if hi <= lo {
				continue
			}
			if lo <= start && lo > srcLo {
				src, srcLo = orig, lo
			}
			if lo < end && hi > start && len(Normalize(r[j])) >= minComparable {
				from = append(from, orig)
			}
		}
		if src < 0 {
			return 0, nil, false
		}
		if !slices.Contains(from, src) {
			from = append(from, src)
		}
		slices.Sort(from)
		return src, from, true
	}
	return 0, nil, false
}

// extends reports whether long continues short in the direction the runs
// grow: at the end when working forwards, at the start when backwards.
func extends(long, short string, backwards bool) bool {
	if backwards {
		return strings.HasSuffix(long, short)
	}
	return strings.HasPrefix(long, short)
}

func reversed(s []string) []string {
	out := slices.Clone(s)
	slices.Reverse(out)
	return out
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
