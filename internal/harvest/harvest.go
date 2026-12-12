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
	// Asks is true if the first comment asks something and someone else
	// answered.
	Asks bool
	// Outdated is true if the pull request changed the lines after the
	// discussion: the answer may be about code that never landed.
	Outdated bool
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

// answered reports whether someone other than the asker, and not a bot,
// replied.
func answered(t Thread) bool {
	root := t.Root()
	for _, c := range t.Comments[1:] {
		if c.Author != root.Author && !c.AuthorIsBot {
			return true
		}
	}
	return false
}

// Candidates returns the threads worth recording, with where their lines
// are now. By default these are questions from people, answered by someone
// else, on lines the pull request kept; all adds every answered thread.
// Threads on removed lines are never candidates: there is no code to
// anchor to.
func Candidates(ctx context.Context, threads []Thread, src knowledge.Source, all bool) []Candidate {
	var out []Candidate
	for _, t := range threads {
		root := t.Root()
		if root.Side == "LEFT" || !answered(t) || !knowledge.ValidPath(root.Path) {
			continue
		}
		c := Candidate{
			Thread:   t,
			Asks:     !root.AuthorIsBot && question.MatchString(root.Body),
			Outdated: root.Line == 0,
		}
		if !all && (!c.Asks || c.Outdated) {
			continue
		}
		c.Location = locate(ctx, root, src)
		out = append(out, c)
	}
	return out
}

// locate finds the lines a comment is about in the working tree. The diff
// hunk shows how they read in the review; the comment's commit lets history
// follow them. If this clone lacks the commit (a squash merge), Resolve
// looks for them by content.
func locate(ctx context.Context, c forge.ReviewComment, src knowledge.Source) knowledge.Location {
	commit, start, end := c.CommitID, c.StartLine, c.Line
	if end == 0 {
		commit, start, end = c.OriginalCommitID, c.OriginalStartLine, c.OriginalLine
	}
	if start == 0 {
		start = end
	}
	if end < 1 || start < 1 || start > end || end-start >= knowledge.MaxAnchorLines {
		return knowledge.Location{State: knowledge.Lost}
	}
	lines := reviewedLines(c.DiffHunk, end-start+1)
	if lines == nil {
		return knowledge.Location{State: knowledge.Lost}
	}
	a := knowledge.Anchor{Path: c.Path, Start: start, End: end, Fingerprint: knowledge.Fingerprint(lines), Commit: commit}
	return knowledge.Resolve(ctx, a, src)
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
