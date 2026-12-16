// Package harvest finds review discussions that explain code: a person's
// remark on lines of a pull request, answered there by someone else, so
// that a person can record it as the lines' reason (see
// docs/adr/0012-harvest-reasons-from-review-discussions.md and
// docs/adr/0017-follow-reviewed-lines-through-the-fix.md).
package harvest

import (
	"context"
	"slices"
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
	// Outdated is true if the pull request changed the lines after the
	// discussion, often in answer to it.
	Outdated bool
	// Followed is true if the pull request changed the discussed lines
	// after the review, and they were followed to what it made of them.
	Followed bool
	// Reviewed is where the discussed lines were in the review, with their
	// fingerprint then; for a Followed discussion, what they became by the
	// pull request's last commit. Empty if the comment does not say.
	Reviewed knowledge.Anchor
	// ReviewedLines are the lines Reviewed covers.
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

// Answer returns the index of the first reply by someone other than the
// asker that is not a bot's, or -1 if there is none.
func Answer(t Thread) int {
	root := t.Root()
	for i, c := range t.Comments[1:] {
		if c.Identity() != root.Identity() && !c.AuthorIsBot {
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
		out = append(out, Candidate{Thread: t, Outdated: root.Line == 0})
	}
	return out
}

// Wanted reports whether a located candidate is listed by default: a
// person started it, someone else answered, and its lines are in the
// working tree. Remarks count as much as questions: reviewers state
// findings, and the answer says why the code is as it is.
func (c Candidate) Wanted() bool {
	return !c.Root().AuthorIsBot && c.Location.State != knowledge.Lost
}

// Revisions reads a file as it was in a commit, which the clone may lack
// (from the code host); ok is false if it cannot.
type Revisions func(ctx context.Context, commit, path string) (lines []string, ok bool)

// Fix tells Locate how to follow lines a pull request changed after their
// review to what it made of them.
type Fix struct {
	// Ends are commits that hold the pull request's last version of its
	// files, best first: its merge commit (in this clone's history), then
	// its last commit.
	Ends []string
	// Then are commits the lines went on to, best first, once followed
	// to an end: for a pull request merged into an integration branch,
	// the commit that merged the branch into this clone's history, from
	// where its history takes over.
	Then []string
	Read Revisions
}

// Candidates returns the threads worth recording, located: the wanted
// ones, or with all every answered thread. Only threads people started are
// located unless all is set.
func Candidates(ctx context.Context, threads []Thread, src knowledge.Source, fix *Fix, all bool) []Candidate {
	var out []Candidate
	for _, c := range Answered(threads) {
		if !all && c.Root().AuthorIsBot {
			continue
		}
		if c = Locate(ctx, c, src, fix); all || c.Wanted() {
			out = append(out, c)
		}
	}
	return out
}

// Locate finds the lines a candidate is about in the working tree and sets
// its Reviewed anchor and Location. The diff hunk shows how the lines read
// in the review; the comment's commit lets history follow them. Only if
// this clone lacks the commit (a squash merge) are they looked for by
// content. Lines the pull request changed after the review are first
// followed, through fix, to what the pull request made of them.
func Locate(ctx context.Context, c Candidate, src knowledge.Source, fix *Fix) Candidate {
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
	if lines == nil {
		return c
	}
	c.ReviewedLines = lines
	c.Reviewed = knowledge.Anchor{Path: root.Path, Start: start, End: end, Fingerprint: knowledge.Fingerprint(lines), Commit: commit}
	c, gone := followFix(ctx, c, fix)
	if !gone && fix != nil && fix.Read != nil && len(fix.Then) > 0 {
		// On to the merge commit first, if followFix stopped short of it
		// (a comment on the last commit): the integration branch went on
		// from there.
		if len(fix.Ends) > 0 {
			c, gone = followOn(ctx, c, fix.Read, fix.Ends[:1])
		}
		if !gone {
			c, gone = followOn(ctx, c, fix.Read, fix.Then)
		}
	}
	if gone {
		return c
	}
	c.Location = knowledge.Trace(ctx, c.Reviewed, src)
	return c
}

// followFix moves a candidate's Reviewed anchor from the commit the
// comment was written on to what the lines became where the pull request
// ended: the first of fix.Ends that can be read, or else the comment's
// CommitID (where the host last placed it). Hosts do not all say whether a
// comment is outdated (GitLab keeps the line of the version it was written
// on), so this is tried whenever the comment's commit is not an end.
//
// Unchanged if that cannot be done: no later commit, a file not readable at
// both, or lines that no longer read as reviewed. gone reports that the end
// was read and the lines did not survive it (deleted, or grown past an
// anchor): then they must not be looked for by their old text, which an
// untouched copy elsewhere may still match.
func followFix(ctx context.Context, c Candidate, fix *Fix) (_ Candidate, gone bool) {
	root := c.Root()
	from := c.Reviewed.Commit
	if fix == nil || fix.Read == nil || !history.IsSHA(from) {
		return c, false
	}
	var ends []string
	for _, to := range append(append([]string(nil), fix.Ends...), root.CommitID) {
		if history.IsSHA(to) {
			ends = append(ends, to)
		}
	}
	if !c.Outdated && (len(fix.Ends) == 0 || slices.Contains(fix.Ends, from)) {
		return c, false // on the pull request's end already, or no end known
	}
	return follow(ctx, c, fix.Read, ends)
}

// followOn moves a candidate's Reviewed anchor on from where followFix
// left it to the first of then, other than where it is, that can be read,
// as followFix does. Unchanged if the lines are not readable where they
// are, or no commit of then is; gone if they did not survive.
func followOn(ctx context.Context, c Candidate, read Revisions, then []string) (_ Candidate, gone bool) {
	from := c.Reviewed.Commit
	if len(then) == 0 || !history.IsSHA(from) {
		return c, false
	}
	return follow(ctx, c, read, then)
}

// follow moves a candidate's Reviewed anchor to the first of ends, other
// than where it is, at which its file can be read. Unchanged if its lines
// cannot be read where it is; gone if they did not survive.
func follow(ctx context.Context, c Candidate, read Revisions, ends []string) (_ Candidate, gone bool) {
	from := c.Reviewed.Commit
	before, ok := read(ctx, from, c.Reviewed.Path)
	if !ok || c.Reviewed.Start < 1 || c.Reviewed.End > len(before) ||
		knowledge.Fingerprint(before[c.Reviewed.Start-1:c.Reviewed.End]) != c.Reviewed.Fingerprint {
		return c, false
	}
	for _, to := range ends {
		if to == from || !history.IsSHA(to) {
			continue
		}
		after, ok := read(ctx, to, c.Reviewed.Path)
		if !ok {
			continue
		}
		at := knowledge.Location{State: knowledge.Current, Path: c.Reviewed.Path, Start: c.Reviewed.Start, End: c.Reviewed.End}
		became, ok := knowledge.Became(before, after, at)
		if !ok {
			return c, true
		}
		lines := after[became.Start-1 : became.End]
		c.Followed = c.Followed || became.State == knowledge.Changed
		c.ReviewedLines = lines
		c.Reviewed = knowledge.Anchor{Path: c.Reviewed.Path, Start: became.Start, End: became.End,
			Fingerprint: knowledge.Fingerprint(lines), Commit: to}
		return c, false
	}
	return c, false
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

// Memo returns src with the changes since each commit computed once: the
// threads of a pull request mostly share a few commits, and each diff
// reads the whole repository.
func Memo(src knowledge.Source) knowledge.Source {
	return &memo{Source: src, diffs: map[string][]history.FileDiff{}}
}

type memo struct {
	knowledge.Source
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
