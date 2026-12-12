package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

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
	// AtPath and At say, for Lost lines that history shows were deleted
	// from a file that still exists, before which line of AtPath they
	// were. At is 0 when that is unknown.
	AtPath string `json:"-"`
	At     int    `json:"-"`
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
//  2. following the recorded commit's diff to now (see through);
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
			return through(diffs, Location{State: Current, Path: a.Path, Start: a.Start, End: a.End}, a.Fingerprint, src.Lines)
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

// Trace is Resolve for an anchor whose commit is the evidence: when the
// commit is known here, history decides where the lines are, and a line
// equal to the anchored one that moved into its place cannot stand in for
// it. Only if this clone lacks the commit does it fall back to Resolve's
// content search; any other failure to diff leaves the lines Lost.
// Resolve checks the old place first because a record's anchor is usually
// still there and reading the file is cheaper than a diff.
func Trace(ctx context.Context, a Anchor, src Source) Location {
	if a.Commit != "" {
		diffs, err := src.Changes(ctx, a.Commit)
		if err == nil {
			return through(diffs, Location{State: Current, Path: a.Path, Start: a.Start, End: a.End}, a.Fingerprint, src.Lines)
		}
		if !errors.Is(err, history.ErrUnknownCommit) {
			return Location{State: Lost}
		}
		a.Commit = ""
	}
	return Resolve(ctx, a, src)
}

// through follows a location through diffs, given the lines it had then
// (fingerprint fp) and the files as they are after the diffs:
//
//   - lines no hunk touches keep their state, at their new place and path;
//   - a Current location is found again unchanged where history puts it,
//     or among the lines the diffs added (a move), or as the same tokens
//     wrapped differently (a formatter);
//   - otherwise the lines that remain are Changed, or the location is Lost,
//     with where the lines were deleted if the file is still there.
//
// Only the lines history leads to, or lines the diffs added, are looked
// at: an untouched copy elsewhere must not hide an edit.
func through(diffs []history.FileDiff, loc Location, fp string, linesOf func(string) ([]string, bool)) Location {
	n := loc.End - loc.Start + 1
	newPath, start, end, ok := mapRange(diffs, loc.Path, loc.Start, loc.End)
	if !ok {
		if loc.State == Current {
			// Deleted where they were; maybe moved within the file.
			if lines, ok := linesOf(loc.Path); ok {
				if at := findAdded(diffs, loc.Path, lines, n, fp, loc.Start); at > 0 {
					return Location{State: Current, Path: loc.Path, Start: at, End: at + n - 1}
				}
			}
		}
		lost := Location{State: Lost}
		if newPath != "" {
			lost.AtPath, lost.At = newPath, deletedAt(diffs, loc.Path, loc.Start)
		}
		return lost
	}
	if !Touched(diffs, loc) {
		return Location{State: loc.State, Path: newPath, Start: start, End: start + n - 1}
	}
	if loc.State == Current {
		if newLines, ok := linesOf(newPath); ok {
			if start+n-1 <= len(newLines) && Fingerprint(newLines[start-1:start-1+n]) == fp {
				return Location{State: Current, Path: newPath, Start: start, End: start + n - 1}
			}
			if at := findAdded(diffs, newPath, newLines, n, fp, start); at > 0 {
				return Location{State: Current, Path: newPath, Start: at, End: at + n - 1}
			}
		}
		if s, e, ok := rewrapped(diffs, loc); ok {
			return Location{State: Current, Path: newPath, Start: s, End: e}
		}
	}
	// Some of the lines were edited: the reason may be stale.
	return Location{State: Changed, Path: newPath, Start: start, End: end}
}

// fileDiff returns the diff of the file that was at path, or nil if the
// diffs leave it alone.
func fileDiff(diffs []history.FileDiff, path string) *history.FileDiff {
	for i := range diffs {
		if diffs[i].OldPath == path {
			return &diffs[i]
		}
	}
	return nil
}

// Touched reports whether the diffs delete, replace or insert lines within
// loc, or change its file in a way that shows no lines.
func Touched(diffs []history.FileDiff, loc Location) bool {
	fd := fileDiff(diffs, loc.Path)
	if fd == nil {
		return false
	}
	if fd.NewPath == "" || fd.Binary {
		return true
	}
	for _, h := range fd.Hunks {
		if HunkOverlaps(h, loc) {
			return true
		}
	}
	return false
}

// HunkOverlaps reports whether h deletes or replaces a line of loc, or
// inserts lines between two of them.
func HunkOverlaps(h history.Hunk, loc Location) bool {
	if h.OldLines == 0 {
		return h.OldStart >= loc.Start && h.OldStart < loc.End
	}
	return h.OldStart <= loc.End && h.OldStart+h.OldLines-1 >= loc.Start
}

// Rewrapped reports whether every hunk that touches loc keeps the same
// tokens, as a formatter wrapping a call over several lines does.
func Rewrapped(diffs []history.FileDiff, loc Location) bool {
	_, _, ok := rewrapped(diffs, loc)
	return ok
}

// rewrapped is Rewrapped, also returning the range the lines take now:
// the mapped location widened to the new lines of those hunks.
func rewrapped(diffs []history.FileDiff, loc Location) (start, end int, ok bool) {
	fd := fileDiff(diffs, loc.Path)
	if fd == nil || fd.Binary || fd.NewPath == "" {
		return 0, 0, false // nothing to compare, or deleted
	}
	_, start, end, mapped := mapRange(diffs, loc.Path, loc.Start, loc.End)
	if !mapped {
		return 0, 0, false
	}
	found := false
	for _, h := range fd.Hunks {
		if !HunkOverlaps(h, loc) {
			continue
		}
		found = true
		if history.Normalize(strings.Join(h.Removed, "")) != history.Normalize(strings.Join(h.Added, "")) {
			return 0, 0, false
		}
		if h.NewLines > 0 {
			start = min(start, h.NewStart)
			end = max(end, h.NewStart+h.NewLines-1)
		}
	}
	return start, end, found
}

// deletedAt returns the line of the new file before which old line of
// path was deleted, or 0 if unknown.
func deletedAt(diffs []history.FileDiff, path string, line int) int {
	fd := fileDiff(diffs, path)
	if fd == nil || fd.Binary || fd.NewPath == "" {
		return 0
	}
	for _, h := range fd.Hunks {
		if h.OldLines > 0 && line >= h.OldStart && line < h.OldStart+h.OldLines && h.NewLines == 0 {
			return h.NewStart + 1
		}
	}
	return 0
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
