// Package trace follows a line back through history to the commit that gave
// it its meaning, looking past commits that only reformatted or moved it
// (see docs/adr/0006-walk-past-cosmetic-commits-by-explicit-hops.md).
package trace

import (
	"context"
	"os"
	"path/filepath"

	"github.com/Achneoder/warum/internal/history"
)

// DefaultMaxDepth bounds how many cosmetic commits are looked past.
const DefaultMaxDepth = 20

// Options tune a trace.
type Options struct {
	// Rev is the full SHA to ask about; empty means the working tree.
	Rev string
	// MaxDepth bounds the number of cosmetic commits skipped. Zero means
	// DefaultMaxDepth.
	MaxDepth int
}

// Skipped is a commit that touched the line without changing its meaning.
type Skipped struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Reason  string `json:"reason"`
}

// Result is where a line came from.
type Result struct {
	Path    string // as asked, relative to the repository root
	Line    int
	Content string // the line as it reads now

	// Origin is the blame of the commit that gave the line its meaning, and
	// Commit that commit's metadata. Both are nil when Uncommitted.
	Origin *history.BlameLine
	Commit *history.Commit

	Skipped     []Skipped
	Uncommitted bool
	// Boundary: the origin is the oldest commit available (shallow clone).
	Boundary bool
	// DepthExhausted: MaxDepth cosmetic commits were skipped; the walk
	// stopped before finding a meaningful change.
	DepthExhausted bool
}

// Run traces line (1-based) of path, a slash-separated path relative to the
// repository root.
//
// Each step blames one line, then asks whether the blamed commit changed the
// line's meaning. If it only reformatted or moved the line, the next step
// blames the line's previous version in that commit's parent.
func Run(ctx context.Context, g *history.Git, path string, line int, opt Options) (*Result, error) {
	maxDepth := opt.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	blameOpt := history.BlameOptions{Rev: opt.Rev}
	if f := filepath.Join(g.Root, ".git-blame-ignore-revs"); fileExists(f) {
		blameOpt.IgnoreRevsFile = f
	}

	res := &Result{Path: path, Line: line}
	curPath, curLine := path, line
	for {
		b, err := g.Blame(ctx, curPath, curLine, blameOpt)
		if err != nil {
			return nil, err
		}
		if res.Origin == nil {
			res.Content = b.Content
		}
		if b.Uncommitted() {
			res.Uncommitted = true
			return res, nil
		}
		res.Origin = b
		if res.Commit, err = g.Commit(ctx, b.Commit); err != nil {
			return nil, err
		}
		if len(res.Commit.Parents) == 0 {
			if res.Boundary, err = g.IsShallowBoundary(ctx, b.Commit); err != nil {
				return nil, err
			}
			return res, nil
		}
		if len(res.Skipped) >= maxDepth {
			res.DepthExhausted = true
			return res, nil
		}

		parent := res.Commit.Parents[0]
		diffs, err := g.Diff(ctx, parent, b.Commit)
		if err != nil {
			return nil, err
		}
		v := history.Classify(diffs, b.Path, b.Line)
		if !v.Cosmetic {
			return res, nil
		}
		res.Skipped = append(res.Skipped, Skipped{SHA: b.Commit, Subject: res.Commit.Subject, Reason: v.Reason})
		blameOpt.Rev, curPath, curLine = parent, v.OldPath, v.OldLine
		if len(v.Joined) > 1 {
			curLine = newestContributor(ctx, g, blameOpt, curPath, curLine, v.Joined)
		}
	}
}

// maxJoined bounds how many lines of a join are blamed to pick one.
const maxJoined = 10

// newestContributor picks, among the old lines a line was joined from, the
// one whose last change came last, so a later fix to part of a statement is
// not hidden behind the line the statement started on. Lines whose commits
// are on unrelated branches, and any git error, keep the earlier choice.
func newestContributor(ctx context.Context, g *history.Git, opt history.BlameOptions, path string, line int, joined []int) int {
	best, err := g.Blame(ctx, path, line, opt)
	if err != nil {
		return line
	}
	for _, l := range joined[:min(len(joined), maxJoined)] {
		if l == line {
			continue
		}
		b, err := g.Blame(ctx, path, l, opt)
		if err != nil || b.Commit == best.Commit {
			continue
		}
		if newer, err := g.IsAncestor(ctx, best.Commit, b.Commit); err == nil && newer {
			best, line = b, l
		}
	}
	return line
}

// fileExists reports whether p is a regular file, not following a symbolic
// link: the file comes from the repository, which may not be trusted.
func fileExists(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
}
