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
