package knowledge

import "github.com/Achneoder/warum/internal/history"

// SplitLines splits file content into lines, accepting both line endings.
func SplitLines(text string) []string { return splitLines(text) }

// Follow maps a resolved location from the saved lines of a file to an
// edited version of them, such as an unsaved editor buffer. The two are
// compared line by line, and the location is followed through the
// differences as Resolve follows anchors through history (see through):
// untouched lines keep their state, a Current location is found again if
// its lines were only moved or rewrapped, and otherwise the lines that
// remain are Changed or, if none remain, Lost with At set to the line
// before which they were.
//
// A Lost location that knows where its lines were deleted is mapped too.
func Follow(saved, edited []string, loc Location, fp string) Location {
	if loc.State == Lost {
		if loc.At > 0 {
			loc.At = mapPoint(diffLines(saved, edited), loc.At, len(saved), len(edited))
		}
		return loc
	}
	if loc.Start < 1 || loc.End < loc.Start || loc.End > len(saved) {
		return loc
	}
	path := loc.Path
	diffs := []history.FileDiff{{OldPath: path, NewPath: path, Hunks: diffLines(saved, edited)}}
	return through(diffs, loc, fp, func(p string) ([]string, bool) {
		return edited, p == path
	})
}

// mapPoint maps the position before old line at (len(old)+1 for the end)
// to the new version.
func mapPoint(hunks []history.Hunk, at, oldLen, newLen int) int {
	if at > oldLen {
		return newLen + 1
	}
	if line, ok := mapLine(hunks, at); ok {
		return line
	}
	for _, h := range hunks {
		if at >= h.OldStart && at < h.OldStart+h.OldLines {
			return h.NewStart + 1
		}
	}
	return at
}

// Became returns what the lines at loc of the version before became in
// the version after: where history puts them, widened to all the lines of
// every hunk that replaced them or inserted between them, as when an
// author rewrites reviewed lines. It is Current if no hunk touched them,
// else Changed; ok is false if they were deleted with nothing in their
// place, or what they became is longer than an anchor may be.
func Became(before, after []string, loc Location) (Location, bool) {
	if loc.Start < 1 || loc.End < loc.Start || loc.End > len(before) {
		return Location{}, false
	}
	hunks := diffLines(before, after)
	diffs := []history.FileDiff{{OldPath: loc.Path, NewPath: loc.Path, Hunks: hunks}}
	_, start, end, ok := mapRange(diffs, loc.Path, loc.Start, loc.End)
	if !ok {
		return Location{}, false
	}
	if !Touched(diffs, loc) {
		return Location{State: Current, Path: loc.Path, Start: start, End: start + loc.End - loc.Start}, true
	}
	for _, h := range hunks {
		if HunkOverlaps(h, loc) && h.NewLines > 0 {
			start = min(start, h.NewStart)
			end = max(end, h.NewStart+h.NewLines-1)
		}
	}
	if end-start >= MaxAnchorLines || end > len(after) {
		return Location{}, false
	}
	return Location{State: Changed, Path: loc.Path, Start: start, End: end}, true
}

// SavedLine returns which line of the saved file line of an edited
// version, such as an unsaved editor buffer, is. ok is false if the line
// is not in the saved file as it is: added or edited by the unsaved
// changes, or beyond the end.
func SavedLine(saved, edited []string, line int) (int, bool) {
	return SavedLines(saved, edited, line, line)
}

// SavedLines is SavedLine for the lines first..last of the edited version,
// with one diff: it returns the saved line of first, and ok only if every
// line is in the saved file as it is and they stay together there.
func SavedLines(saved, edited []string, first, last int) (int, bool) {
	if first < 1 || last < first || last > len(edited) {
		return 0, false
	}
	hunks := diffLines(edited, saved)
	start := 0
	for line := first; line <= last; line++ {
		for _, h := range hunks {
			if h.OldLines > 0 && line >= h.OldStart && line < h.OldStart+h.OldLines {
				return 0, false
			}
		}
		got, ok := mapLine(hunks, line)
		switch {
		case !ok:
			return 0, false
		case line == first:
			start = got
		case got != start+line-first:
			return 0, false
		}
	}
	return start, true
}
