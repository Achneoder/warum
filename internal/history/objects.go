package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Index names the staging area where a revision is expected.
const Index = ":"

// ErrTooLarge is returned for objects above the caller's size limit.
var ErrTooLarge = errors.New("file too large")

// TreeEntry is one file in a directory of a commit.
type TreeEntry struct {
	Path string // slash-separated, relative to the repository root
	Mode string // git file mode, e.g. 100644 or 120000 for a symbolic link
}

// ReadFile returns the content of path at rev, a commit SHA or Index. It
// never follows symbolic links: a link's content is its target. Files above
// limit bytes are not read.
func (g *Git) ReadFile(ctx context.Context, rev, path string, limit int64) ([]byte, error) {
	if path == "" || strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("invalid path %q", path)
	}
	var spec string
	switch {
	case rev == Index:
		spec = ":0:" + path // stage 0, so a path like "1:x" is not read as a stage
	case IsSHA(rev):
		spec = rev + ":" + path
	default:
		return nil, fmt.Errorf("invalid revision %q", rev)
	}
	out, err := g.run(ctx, "cat-file", "-s", spec)
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("cat-file: unexpected size %q", out)
	}
	if size > limit {
		return nil, ErrTooLarge
	}
	return g.run(ctx, "cat-file", "blob", spec)
}

// FileMode returns the git file mode of path at rev, a commit SHA or Index
// (e.g. 100644, or 120000 for a symbolic link), or "" if it is not there.
func (g *Git) FileMode(ctx context.Context, rev, path string) (string, error) {
	var out []byte
	var err error
	switch {
	case rev == Index:
		out, err = g.run(ctx, "ls-files", "-s", "-z", "--", path)
	case IsSHA(rev):
		out, err = g.run(ctx, "ls-tree", "-z", "--full-tree", rev, "--", path)
	default:
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	if err != nil {
		return "", err
	}
	for _, rec := range bytes.Split(out, []byte{0}) {
		meta, p, ok := strings.Cut(string(rec), "\t")
		if ok && p == path {
			if f := strings.Fields(meta); len(f) > 0 {
				return f[0], nil
			}
		}
	}
	return "", nil
}

// ListDir returns the files directly inside dir at commit, without
// descending into subdirectories.
func (g *Git) ListDir(ctx context.Context, commit, dir string) ([]TreeEntry, error) {
	if !IsSHA(commit) {
		return nil, fmt.Errorf("invalid commit %q", commit)
	}
	out, err := g.run(ctx, "ls-tree", "-z", "--full-tree", commit, "--", strings.TrimSuffix(dir, "/")+"/")
	if err != nil {
		return nil, err
	}
	var entries []TreeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		meta, path, ok := strings.Cut(string(rec), "\t")
		if !ok {
			continue
		}
		f := strings.Fields(meta) // mode type object
		if len(f) != 3 || f[1] != "blob" {
			continue
		}
		entries = append(entries, TreeEntry{Path: path, Mode: f[0]})
	}
	return entries, nil
}

// DiffToIndex returns the changes from commit to the staging area, with
// renames detected and no context lines.
func (g *Git) DiffToIndex(ctx context.Context, commit string) ([]FileDiff, error) {
	if !IsSHA(commit) {
		return nil, fmt.Errorf("invalid commit %q", commit)
	}
	out, err := g.run(ctx, append(diffOptions, "--cached", commit, "--")...)
	if err != nil {
		return nil, err
	}
	return parseDiff(out)
}

// MergeBase returns the best common ancestor of two commits.
func (g *Git) MergeBase(ctx context.Context, a, b string) (string, error) {
	if !IsSHA(a) || !IsSHA(b) {
		return "", fmt.Errorf("invalid commits %q, %q", a, b)
	}
	out, err := g.run(ctx, "merge-base", a, b)
	if err != nil {
		return "", fmt.Errorf("no common history between %.12s and %.12s (a shallow clone? fetch with full history)", a, b)
	}
	return strings.TrimSpace(string(out)), nil
}
