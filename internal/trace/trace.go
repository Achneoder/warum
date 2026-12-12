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
	// First, when set, is the line's blame at Rev, already known from a
	// BlameRange with BlameOptionsFor; the walk starts from it.
	First *history.BlameLine
	// Memo, when set, shares commits and diffs between traces.
	Memo *Memo
}

// Memo remembers commits and diffs read during traces of nearby lines,
// which mostly meet the same commits. It is not safe for concurrent use.
type Memo struct {
	commits map[string]*history.Commit
	diffs   map[string][]history.FileDiff
}

func (m *Memo) commit(ctx context.Context, g *history.Git, sha string) (*history.Commit, error) {
	if m == nil {
		return g.Commit(ctx, sha)
	}
	if c, ok := m.commits[sha]; ok {
		return c, nil
	}
	c, err := g.Commit(ctx, sha)
	if err == nil {
		if m.commits == nil {
			m.commits = map[string]*history.Commit{}
		}
		m.commits[sha] = c
	}
	return c, err
}

func (m *Memo) diff(ctx context.Context, g *history.Git, from, to string) ([]history.FileDiff, error) {
	if m == nil {
		return g.Diff(ctx, from, to)
	}
	key := from + ".." + to
	if d, ok := m.diffs[key]; ok {
		return d, nil
	}
	d, err := g.Diff(ctx, from, to)
	if err == nil {
		if m.diffs == nil {
			m.diffs = map[string][]history.FileDiff{}
		}
		m.diffs[key] = d
	}
	return d, err
}

// BlameOptionsFor are the options a trace blames with at rev: the
// repository's .git-blame-ignore-revs is honoured.
func BlameOptionsFor(g *history.Git, rev string) history.BlameOptions {
	opt := history.BlameOptions{Rev: rev}
	if f := filepath.Join(g.Root, ".git-blame-ignore-revs"); fileExists(f) {
		opt.IgnoreRevsFile = f
	}
	return opt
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
	blameOpt := BlameOptionsFor(g, opt.Rev)

	res := &Result{Path: path, Line: line}
	curPath, curLine := path, line
	first := opt.First
	for {
		b, err := first, error(nil)
		if first != nil {
			first = nil
		} else if b, err = g.Blame(ctx, curPath, curLine, blameOpt); err != nil {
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
		if res.Commit, err = opt.Memo.commit(ctx, g, b.Commit); err != nil {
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
		diffs, err := opt.Memo.diff(ctx, g, parent, b.Commit)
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
