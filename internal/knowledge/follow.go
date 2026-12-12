package knowledge

// SplitLines splits file content into lines, accepting both line endings.
func SplitLines(text string) []string { return splitLines(text) }

// Follow maps a resolved location from the saved lines of a file to an
// edited version of them, such as an unsaved editor buffer.
//
// The two versions are compared by their common beginning and end; what
// lies between is the edited region. A location before or after it keeps
// its lines, shifted by the lines added or removed. A Current location that
// reaches into the region is looked for by its fingerprint among windows
// that overlap the region, nearest first, so reformatted or moved lines are
// found again, but an untouched copy elsewhere does not hide an edit. If it
// is not found, or the location was Changed already, the result is Changed
// with the lines that remain, or Lost if none remain. A Lost result has
// Start set to the line where the lines were and End one less.
func Follow(saved, edited []string, loc Location, fp string) Location {
	if loc.State == Lost || loc.Start < 1 || loc.End < loc.Start || loc.End > len(saved) {
		return loc
	}
	pre, suf := commonEnds(saved, edited)
	savedEnd := len(saved) - suf // last line of the region in saved, 1-based
	editedEnd := len(edited) - suf
	delta := len(edited) - len(saved)

	switch {
	case loc.End <= pre:
		return loc
	case loc.Start > savedEnd:
		loc.Start += delta
		loc.End += delta
		return loc
	}

	n := loc.End - loc.Start + 1
	if loc.State == Current {
		if at := findOverlapping(edited, n, fp, pre+1, editedEnd, loc.Start); at > 0 {
			return Location{State: Current, Path: loc.Path, Start: at, End: at + n - 1}
		}
	}
	start, end := loc.Start, loc.End+delta
	if start > pre {
		start = pre + 1
	}
	if loc.End <= savedEnd {
		end = editedEnd
	}
	if end < start {
		return Location{State: Lost, Path: loc.Path, Start: start, End: start - 1}
	}
	return Location{State: Changed, Path: loc.Path, Start: start, End: end}
}

// commonEnds counts the equal lines at the beginning and, without
// overlapping those, at the end of a and b.
func commonEnds(a, b []string) (pre, suf int) {
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	return pre, suf
}

// findOverlapping returns the 1-based start of the window of n lines with
// fingerprint fp that overlaps first..last and lies nearest to hint, or 0.
func findOverlapping(lines []string, n int, fp string, first, last, hint int) int {
	if last < first {
		return 0 // nothing was added: the lines cannot be there
	}
	best, bestDist := 0, 0
	for at := max(1, first-n+1); at <= last && at+n-1 <= len(lines); at++ {
		if Fingerprint(lines[at-1:at-1+n]) != fp {
			continue
		}
		if d := abs(at - hint); best == 0 || d < bestDist {
			best, bestDist = at, d
		}
	}
	return best
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
