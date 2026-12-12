// Package harvest finds review discussions that explain code: a question
// asked on lines of a pull request and answered there, so that a person can
// record the answer as the lines' reason (see
// docs/adr/0012-harvest-reasons-from-review-discussions.md).
package harvest

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

// Thread is a review comment with its replies, oldest first.
type Thread struct {
	// N numbers the thread among all threads of the pull request, in the
	// order they were started. It stays the same whatever is listed.
	N        int
	Comments []forge.ReviewComment
}

// Root is the comment that started the thread.
func (t Thread) Root() forge.ReviewComment { return t.Comments[0] }

// Candidate is a thread with where its lines are now.
type Candidate struct {
	Thread
	// Asks is true if a person started the thread with a question.
	Asks bool
	// Outdated is true if the pull request changed the lines after the
	// discussion: the answer may be about code that never landed.
	Outdated bool
	// Reviewed is where the discussed lines were in the review, with their
	// fingerprint then. Empty if the comment does not say.
	Reviewed knowledge.Anchor
	// ReviewedLines are the discussed lines as the review showed them.
	ReviewedLines []string
	// Location is where the discussed lines are in the working tree. Lost
	// if they cannot be found.
	Location knowledge.Location
}

// Threads groups review comments into threads, numbered in the order they
// were started. Replies to unknown comments are dropped.
func Threads(comments []forge.ReviewComment) []Thread {
	byRoot := map[int64]*Thread{}
	var roots []int64
	for _, c := range comments {
		if c.InReplyTo == 0 {
			byRoot[c.ID] = &Thread{Comments: []forge.ReviewComment{c}}
			roots = append(roots, c.ID)
		}
	}
	for _, c := range comments {
		if t, ok := byRoot[c.InReplyTo]; ok && c.InReplyTo != 0 {
			t.Comments = append(t.Comments, c)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i] < roots[j] })
	out := make([]Thread, 0, len(roots))
	for i, id := range roots {
		t := byRoot[id]
		sort.SliceStable(t.Comments[1:], func(a, b int) bool {
			return t.Comments[1+a].CreatedAt.Before(t.Comments[1+b].CreatedAt)
		})
		t.N = i + 1
		out = append(out, *t)
	}
	return out
}

// question matches text that asks something.
var question = regexp.MustCompile(`(?i)\?|\b(why|warum|wieso|weshalb|reason)\b`)

// Answer returns the index of the first reply by someone other than the
// asker that is not a bot's, or -1 if there is none.
func Answer(t Thread) int {
	root := t.Root()
	for i, c := range t.Comments[1:] {
		if c.Author != root.Author && !c.AuthorIsBot {
			return i + 1
		}
	}
	return -1
}

// Answered returns every answered thread on lines of the new code, not yet
// located. It reads nothing, so listing what was left out costs nothing.
// Threads on removed lines are never candidates: there is no code to
// anchor to.
func Answered(threads []Thread) []Candidate {
	var out []Candidate
	for _, t := range threads {
		root := t.Root()
		if root.Side == "LEFT" || Answer(t) < 0 || !knowledge.ValidPath(root.Path) {
			continue
		}
		out = append(out, Candidate{
			Thread:   t,
			Asks:     !root.AuthorIsBot && question.MatchString(root.Body),
			Outdated: root.Line == 0,
		})
	}
	return out
}

// Wanted reports whether a candidate is listed by default: a question from
// a person, answered by someone else, on lines the pull request kept.
func (c Candidate) Wanted() bool { return c.Asks && !c.Outdated }

// Candidates returns the threads worth recording, with where their lines
// are now: the wanted ones, or with all every answered thread.
func Candidates(ctx context.Context, threads []Thread, src Source, all bool) []Candidate {
	var out []Candidate
	for _, c := range Answered(threads) {
		if all || c.Wanted() {
			out = append(out, Locate(ctx, c, src))
		}
	}
	return out
}

// Locate finds the lines a candidate is about in the working tree and sets
// its Reviewed anchor and Location. The diff hunk shows how the lines read
// in the review (or, without a hunk, the comment's commit does); the
// comment's commit lets history follow them. Only if
// this clone lacks the commit (a squash merge) are they looked for by
// content.
func Locate(ctx context.Context, c Candidate, src Source) Candidate {
	c.Location = knowledge.Location{State: knowledge.Lost}
	root := c.Root()
	commit, start, end := root.CommitID, root.StartLine, root.Line
	if end == 0 {
		commit, start, end = root.OriginalCommitID, root.OriginalStartLine, root.OriginalLine
	}
	if start == 0 {
		start = end
	}
	if end < 1 || start < 1 || start > end || end-start >= knowledge.MaxAnchorLines {
		return c
	}
	lines := reviewedLines(root.DiffHunk, end-start+1)
	if root.DiffHunk == "" && commit != "" {
		// The host shows no hunk (GitLab): read the lines in the commit.
		if all, ok := src.LinesAt(ctx, commit, root.Path); ok && end <= len(all) {
			lines = all[start-1 : end]
		}
	}
	if lines == nil {
		return c
	}
	c.ReviewedLines = lines
	c.Reviewed = knowledge.Anchor{Path: root.Path, Start: start, End: end, Fingerprint: knowledge.Fingerprint(lines), Commit: commit}
	c.Location = knowledge.Trace(ctx, c.Reviewed, src)
	return c
}

// reviewedLines returns the last n lines of the new side of a diff hunk:
// the lines a comment ending there is about. nil if the hunk shows fewer.
func reviewedLines(hunk string, n int) []string {
	var newSide []string
	for _, l := range strings.Split(strings.TrimRight(hunk, "\n"), "\n") {
		if l == "" || strings.HasPrefix(l, "@@") || strings.HasPrefix(l, "-") || strings.HasPrefix(l, `\`) {
			continue
		}
		newSide = append(newSide, l[1:])
	}
	if len(newSide) < n {
		return nil
	}
	return newSide[len(newSide)-n:]
}

// Source is where candidates are located: the working tree, its history,
// and files as they were in a commit (for hosts that show no diff hunk).
type Source interface {
	knowledge.Source
	LinesAt(ctx context.Context, commit, path string) ([]string, bool)
}

// Memo returns src with the changes since each commit computed once: the
// threads of a pull request mostly share a few commits, and each diff
// reads the whole repository.
func Memo(src Source) Source {
	return &memo{Source: src, diffs: map[string][]history.FileDiff{}}
}

type memo struct {
	Source
	diffs map[string][]history.FileDiff
}

func (m *memo) Changes(ctx context.Context, commit string) ([]history.FileDiff, error) {
	if d, ok := m.diffs[commit]; ok {
		return d, nil
	}
	d, err := m.Source.Changes(ctx, commit)
	if err == nil {
		m.diffs[commit] = d
	}
	return d, err
}
