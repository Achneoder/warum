package history

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// FileDiff is the change one commit made to one file.
type FileDiff struct {
	OldPath string
	NewPath string
	Hunks   []Hunk
	// Binary is set when git showed no lines, only that the file changed:
	// binary content, or a file marked -diff in .gitattributes.
	Binary bool
}

// Hunk is one contiguous change, without context lines.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	Removed            []string
	Added              []string
}

// Diff returns the changes between two commits, with renames detected and
// no context lines.
func (g *Git) Diff(ctx context.Context, from, to string) ([]FileDiff, error) {
	if !IsSHA(from) || !IsSHA(to) {
		return nil, fmt.Errorf("invalid diff range %q..%q", from, to)
	}
	out, err := g.run(ctx, append(diffOptions, from, to, "--")...)
	if err != nil {
		return nil, err
	}
	return parseDiff(out)
}

// diffOptions fix everything about the output that user configuration could
// change: no colour, external tools or text conversion, fixed prefixes, and
// hunks with no context lines that are not merged (diff.interHunkContext).
var diffOptions = []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv",
	"--src-prefix=a/", "--dst-prefix=b/", "-M", "-U0", "--inter-hunk-context=0"}

var binaryChange = regexp.MustCompile(`^Binary files ("a/.*"|a/.*|/dev/null) and ("b/.*"|b/.*|/dev/null) differ$`)

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

func parseDiff(out []byte) ([]FileDiff, error) {
	var (
		files       []FileDiff
		cur         *FileDiff
		hunk        *Hunk
		left, right int // lines still expected in the current hunk
	)
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		l := sc.Text()
		if hunk != nil && (left > 0 || right > 0) {
			switch {
			case strings.HasPrefix(l, "-"):
				hunk.Removed = append(hunk.Removed, l[1:])
				left--
			case strings.HasPrefix(l, "+"):
				hunk.Added = append(hunk.Added, l[1:])
				right--
			case strings.HasPrefix(l, " "): // context, should git show any
				left--
				right--
			}
			continue // "\ No newline at end of file" and anything else
		}
		switch {
		case strings.HasPrefix(l, "diff --git "):
			files = append(files, FileDiff{})
			cur = &files[len(files)-1]
			hunk = nil
		case cur == nil:
			continue
		case strings.HasPrefix(l, "rename from "):
			cur.OldPath = unquotePath(strings.TrimPrefix(l, "rename from "))
		case strings.HasPrefix(l, "rename to "):
			cur.NewPath = unquotePath(strings.TrimPrefix(l, "rename to "))
		case strings.HasPrefix(l, "--- "):
			cur.OldPath = diffPath(strings.TrimPrefix(l, "--- "), "a/")
		case strings.HasPrefix(l, "+++ "):
			cur.NewPath = diffPath(strings.TrimPrefix(l, "+++ "), "b/")
		case strings.HasPrefix(l, "Binary files "):
			if m := binaryChange.FindStringSubmatch(l); m != nil {
				cur.OldPath, cur.NewPath = diffPath(m[1], "a/"), diffPath(m[2], "b/")
				cur.Binary = true
			}
		case strings.HasPrefix(l, "@@ "):
			m := hunkHeader.FindStringSubmatch(l)
			if m == nil {
				return nil, fmt.Errorf("malformed hunk header %q", l)
			}
			h := Hunk{
				OldStart: atoi(m[1]), OldLines: count(m[2]),
				NewStart: atoi(m[3]), NewLines: count(m[4]),
			}
			cur.Hunks = append(cur.Hunks, h)
			hunk = &cur.Hunks[len(cur.Hunks)-1]
			left, right = h.OldLines, h.NewLines
		}
	}
	return files, sc.Err()
}

func diffPath(raw, prefix string) string {
	// git ends an unquoted name that contains a space with a tab; a tab in
	// the name itself would have made git quote it.
	p := unquotePath(strings.TrimSuffix(raw, "\t"))
	if p == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(p, prefix)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func count(s string) int {
	if s == "" {
		return 1
	}
	return atoi(s)
}

// DiffToWorktree returns the changes from commit to the working tree, with
// renames detected and no context lines. Untracked files are not included.
func (g *Git) DiffToWorktree(ctx context.Context, commit string) ([]FileDiff, error) {
	if !IsSHA(commit) {
		return nil, fmt.Errorf("invalid commit %q", commit)
	}
	out, err := g.run(ctx, append(diffOptions, commit, "--")...)
	if err != nil {
		if ctx.Err() == nil && !g.hasCommit(ctx, commit) {
			return nil, fmt.Errorf("%w: %s", ErrUnknownCommit, commit)
		}
		return nil, err
	}
	return parseDiff(out)
}

// ErrUnknownCommit is returned when a commit is not in this clone (e.g.
// squash-merged away, or beyond a shallow clone's boundary).
var ErrUnknownCommit = errors.New("commit not in this clone")

// hasCommit reports whether commit is in this clone.
func (g *Git) hasCommit(ctx context.Context, commit string) bool {
	_, err := g.run(ctx, "cat-file", "-e", commit+"^{commit}")
	return err == nil
}
