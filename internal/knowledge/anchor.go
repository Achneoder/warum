package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/Achneoder/warum/internal/history"
)

// MaxAnchorLines bounds the size of an anchored range. A reason for more
// than this belongs in an ADR that the code links to.
const MaxAnchorLines = 200

// Fingerprint identifies a block of lines independently of formatting, so a
// formatter run does not detach a record from its code.
func Fingerprint(lines []string) string {
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(history.Normalize(l)))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// State says how an anchor relates to the code as it is now.
type State string

const (
	// Current means the anchored lines are present, possibly moved or
	// reformatted.
	Current State = "current"
	// Changed means the anchored lines were edited since the record was
	// confirmed; the reason may no longer hold.
	Changed State = "changed"
	// Lost means the anchored lines cannot be found any more.
	Lost State = "lost"
)

// Location is where an anchor resolves to now.
type Location struct {
	State      State  `json:"state"`
	Path       string `json:"path,omitempty"`
	Start, End int    `json:"-"`
}

// Contains reports whether line of path falls inside the location.
func (l Location) Contains(path string, line int) bool {
	return l.State != Lost && l.Path == path && line >= l.Start && line <= l.End
}

// Source gives access to the current content of files and, when available,
// to what changed since a commit.
type Source interface {
	// Lines returns the current lines of path, or ok=false if it cannot be
	// read (missing, not a regular file).
	Lines(path string) (lines []string, ok bool)
	// Changes returns the changes from commit to now.
	Changes(ctx context.Context, commit string) ([]history.FileDiff, error)
}

// Resolve finds where an anchor's lines are now:
//
//  1. at the recorded place, unchanged (modulo formatting);
//  2. following the recorded commit's diff to now: at their new place and
//     path if unchanged (shifted, file renamed, moved nearby), or marked
//     Changed if the lines themselves were edited;
//  3. without usable history, elsewhere in the same file by content;
//  4. otherwise Lost.
//
// The diff comes before a search by content because a line may occur more
// than once: the copy the record is about is the one history leads to.
func Resolve(ctx context.Context, a Anchor, src Source) Location {
	n := a.End - a.Start + 1
	lines, haveLines := src.Lines(a.Path)
	if haveLines && a.End <= len(lines) && Fingerprint(lines[a.Start-1:a.End]) == a.Fingerprint {
		return Location{State: Current, Path: a.Path, Start: a.Start, End: a.End}
	}
	if a.Commit != "" {
		if diffs, err := src.Changes(ctx, a.Commit); err == nil {
			newPath, start, end, ok := mapRange(diffs, a.Path, a.Start, a.End)
			if !ok {
				// Deleted where they were; maybe moved within the file.
				if haveLines {
					if at := findAdded(diffs, a.Path, lines, n, a.Fingerprint, a.Start); at > 0 {
						return Location{State: Current, Path: a.Path, Start: at, End: at + n - 1}
					}
				}
				return Location{State: Lost}
			}
			// History says where the lines went. Only they count, or the
			// same lines added elsewhere by the change (a move); an
			// untouched copy must not hide that they were edited.
			if newLines, ok := src.Lines(newPath); ok {
				if start+n-1 <= len(newLines) && Fingerprint(newLines[start-1:start-1+n]) == a.Fingerprint {
					return Location{State: Current, Path: newPath, Start: start, End: start + n - 1}
				}
				if at := findAdded(diffs, newPath, newLines, n, a.Fingerprint, start); at > 0 {
					return Location{State: Current, Path: newPath, Start: at, End: at + n - 1}
				}
			}
			// Some of the lines were edited: the reason may be stale.
			return Location{State: Changed, Path: newPath, Start: start, End: end}
		}
		// The commit is unknown here (e.g. squash-merged away): fall back
		// to the content.
	}
	if haveLines {
		if at := find(lines, n, a.Fingerprint, a.Start); at > 0 {
			return Location{State: Current, Path: a.Path, Start: at, End: at + n - 1}
		}
	}
	return Location{State: Lost}
}

// findAdded is find restricted to windows of lines that the change added
// to path: where lines that disappeared from their place were moved to.
func findAdded(diffs []history.FileDiff, path string, lines []string, n int, fp string, hint int) int {
	best, bestDist := 0, 0
	for _, fd := range diffs {
		if fd.NewPath != path {
			continue
		}
		for _, h := range fd.Hunks {
			for at := h.NewStart; at+n <= h.NewStart+h.NewLines && at+n-1 <= len(lines); at++ {
				if at < 1 || Fingerprint(lines[at-1:at-1+n]) != fp {
					continue
				}
				dist := max(at-hint, hint-at)
				if best == 0 || dist < bestDist {
					best, bestDist = at, dist
				}
			}
		}
	}
	return best
}

// find returns the 1-based start of an n-line window of lines whose
// fingerprint is fp, preferring the one closest to hint, or 0.
func find(lines []string, n int, fp string, hint int) int {
	if n <= 0 || n > len(lines) {
		return 0
	}
	if hint >= 1 && hint+n-1 <= len(lines) && Fingerprint(lines[hint-1:hint-1+n]) == fp {
		return hint
	}
	best, bestDist := 0, 0
	for i := 0; i+n <= len(lines); i++ {
		if Fingerprint(lines[i:i+n]) != fp {
			continue
		}
		at := i + 1
		dist := at - hint
		if dist < 0 {
			dist = -dist
		}
		if best == 0 || dist < bestDist {
			best, bestDist = at, dist
		}
	}
	return best
}

// mapRange follows lines start..end of path through diffs and returns where
// they are now, edited or not. ok is false if the file or every line was
// deleted.
func mapRange(diffs []history.FileDiff, path string, start, end int) (string, int, int, bool) {
	var fd *history.FileDiff
	for i := range diffs {
		if diffs[i].OldPath == path {
			fd = &diffs[i]
			break
		}
	}
	if fd == nil {
		return path, start, end, true // file untouched
	}
	if fd.NewPath == "" {
		return "", 0, 0, false // deleted
	}
	newStart, newEnd := -1, -1
	for line := start; line <= end; line++ {
		newLine, ok := mapLine(fd.Hunks, line)
		if !ok {
			continue
		}
		if newStart < 0 {
			newStart = newLine
		}
		newEnd = newLine
	}
	if newStart < 0 {
		return fd.NewPath, 0, 0, false
	}
	return fd.NewPath, newStart, newEnd, true
}

// mapLine returns where old line now is. A line replaced by a hunk maps
// into the hunk's new lines; ok is false only if it was deleted.
func mapLine(hunks []history.Hunk, line int) (int, bool) {
	offset := 0
	for _, h := range hunks {
		switch {
		case h.OldLines == 0: // pure insertion after old line OldStart
			if h.OldStart < line {
				offset += h.NewLines
			}
		case line >= h.OldStart && line < h.OldStart+h.OldLines:
			if h.NewLines == 0 {
				return 0, false
			}
			return h.NewStart + min(line-h.OldStart, h.NewLines-1), true
		case h.OldStart+h.OldLines <= line:
			offset += h.NewLines - h.OldLines
		}
	}
	return line + offset, true
}

// Count returns how many n-line windows of lines have fingerprint fp.
func Count(lines []string, n int, fp string) int {
	c := 0
	for i := 0; n > 0 && i+n <= len(lines); i++ {
		if Fingerprint(lines[i:i+n]) == fp {
			c++
		}
	}
	return c
}
