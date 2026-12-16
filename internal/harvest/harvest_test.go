package harvest

import (
	"context"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func at(minute int) time.Time { return t0.Add(time.Duration(minute) * time.Minute) }

const hunk = "@@ -1,3 +1,4 @@\n export function total(items) {\n+  // per line, like the tax authority\n+  return items.reduce((s, i) => s + round(i), 0);"

// repo has src/total.ts as the pull request left it, committed; head is
// that commit.
func repo(t *testing.T) (*gittest.Repo, *knowledge.Store, string) {
	t.Helper()
	r := gittest.New(t)
	r.Write("src/total.ts",
		"export function total(items) {",
		"  // per line, like the tax authority",
		"  return items.reduce((s, i) => s + round(i), 0);",
		"}")
	head := r.Commit("total")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return r, &knowledge.Store{Root: r.Dir, Git: g}, head
}

func askedAndAnswered(head string) []forge.ReviewComment {
	return []forge.ReviewComment{
		{ID: 10, Path: "src/total.ts", Line: 3, StartLine: 2, CommitID: head, OriginalLine: 3, OriginalStartLine: 2, OriginalCommitID: head,
			Side: "RIGHT", DiffHunk: hunk, Body: "Why round each item instead of the sum?", Author: "rev", CreatedAt: at(1)},
		{ID: 11, InReplyTo: 10, Path: "src/total.ts", Body: "The tax authority rounds per line; see #398.", Author: "dev", CreatedAt: at(2)},
	}
}

func TestAnAnswerIsFromAnotherAccountEvenUnderTheSameName(t *testing.T) {
	ask := forge.ReviewComment{ID: 1, Body: "Why?", Author: "alex", AuthorID: "acc-1"}
	reply := forge.ReviewComment{ID: 2, InReplyTo: 1, Body: "Because.", Author: "alex", AuthorID: "acc-2"}
	if Answer(Thread{Comments: []forge.ReviewComment{ask, reply}}) != 1 {
		t.Error("a reply by another account with the same name is not an answer")
	}
	reply.AuthorID = "acc-1"
	if Answer(Thread{Comments: []forge.ReviewComment{ask, reply}}) != -1 {
		t.Error("the asker's own follow-up counts as an answer")
	}
}

func TestThreadsGroupRepliesAndNumberByStart(t *testing.T) {
	cs := []forge.ReviewComment{
		{ID: 30, Body: "later root", CreatedAt: at(5)},
		{ID: 31, InReplyTo: 20, Body: "second reply", CreatedAt: at(4)},
		{ID: 20, Body: "first root", CreatedAt: at(1)},
		{ID: 21, InReplyTo: 20, Body: "first reply", CreatedAt: at(2)},
		{ID: 40, InReplyTo: 99, Body: "reply to a comment not listed"},
	}
	ts := Threads(cs)
	if len(ts) != 2 || ts[0].N != 1 || ts[0].Root().ID != 20 || ts[1].N != 2 || ts[1].Root().ID != 30 {
		t.Fatalf("threads = %+v", ts)
	}
	if got := ts[0].Comments; len(got) != 3 || got[1].ID != 21 || got[2].ID != 31 {
		t.Errorf("replies not in order: %+v", got)
	}
}

func TestAnAnsweredQuestionIsFoundWhereItsLinesAreNow(t *testing.T) {
	r, s, head := repo(t)
	// Since the review, lines were added above.
	r.Write("src/total.ts",
		"import { round } from './round';",
		"",
		"export function total(items) {",
		"  // per line, like the tax authority",
		"  return items.reduce((s, i) => s + round(i), 0);",
		"}")
	r.Commit("import")

	cs := Candidates(context.Background(), Threads(askedAndAnswered(head)), s, nil, false)
	if len(cs) != 1 {
		t.Fatalf("candidates = %+v", cs)
	}
	c := cs[0]
	if c.Outdated || c.Followed || c.Location != (knowledge.Location{State: knowledge.Current, Path: "src/total.ts", Start: 4, End: 5}) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestTheReviewedLinesAreFoundByContentWithoutTheCommit(t *testing.T) {
	_, s, _ := repo(t)
	cs := askedAndAnswered("0123456789012345678901234567890123456789") // a commit this clone lacks (squash merge)
	got := Candidates(context.Background(), Threads(cs), s, nil, false)
	if len(got) != 1 || got[0].Location.State != knowledge.Current || got[0].Location.Start != 2 {
		t.Errorf("candidates = %+v", got)
	}
}

func TestEditedLinesAreReportedAsChanged(t *testing.T) {
	r, s, head := repo(t)
	r.Write("src/total.ts",
		"export function total(items) {",
		"  // per line, like the tax authority",
		"  return round(items.reduce((s, i) => s + i, 0));",
		"}")
	r.Commit("round once")
	got := Candidates(context.Background(), Threads(askedAndAnswered(head)), s, nil, false)
	if len(got) != 1 || got[0].Location.State != knowledge.Changed {
		t.Errorf("candidates = %+v", got)
	}
}

func TestOnlyDiscussionsPeopleStartedAndOthersAnsweredOnLinesHereAreOfferedByDefault(t *testing.T) {
	_, s, head := repo(t)
	q := askedAndAnswered(head)
	tests := map[string]struct {
		comments  []forge.ReviewComment
		byDefault bool
		all       bool // offered with --all
	}{
		"unanswered": {comments: q[:1], all: false},
		"answered only by the asker": {comments: []forge.ReviewComment{
			q[0], {ID: 11, InReplyTo: 10, Body: "Never mind.", Author: "rev"}}, all: false},
		"answered only by a bot": {comments: []forge.ReviewComment{
			q[0], {ID: 11, InReplyTo: 10, Body: "Because.", Author: "helper[bot]", AuthorIsBot: true}}, all: false},
		"asked by a bot": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Author, c[0].AuthorIsBot = "Copilot", true
			return c
		}(), all: true},
		"a remark, not a question": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Body = "[NON-BLOCKING] This rounds each item, not the sum."
			return c
		}(), byDefault: true, all: true},
		"outdated, its lines still here": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Line, c[0].StartLine = 0, 0
			return c
		}(), byDefault: true, all: true},
		"on lines not in the working tree": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].DiffHunk = "@@ -1 +1,2 @@\n+gone();\n+  return gone();"
			c[0].CommitID = "0123456789012345678901234567890123456789" // squashed away: found by content
			return c
		}(), all: true},
		"on removed lines": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Side = "LEFT"
			return c
		}(), all: false},
		"on a path outside the repository": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Path = "../etc/passwd"
			return c
		}(), all: false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			if got := Candidates(ctx, Threads(tc.comments), s, nil, false); (len(got) == 1) != tc.byDefault {
				t.Errorf("by default: %d candidates, want offered=%v", len(got), tc.byDefault)
			}
			if got := Candidates(ctx, Threads(tc.comments), s, nil, true); (len(got) == 1) != tc.all {
				t.Errorf("with all: %d candidates, want offered=%v", len(got), tc.all)
			}
		})
	}
}

func TestLinesOutsideTheReviewedHunkAreNotGuessed(t *testing.T) {
	_, s, head := repo(t)
	q := askedAndAnswered(head)
	q[0].StartLine, q[0].OriginalStartLine = 1, 1 // three lines; the hunk shows one
	q[0].Line, q[0].OriginalLine = 3, 3
	q[0].DiffHunk = "@@ -1 +1,2 @@\n+  return items.reduce((s, i) => s + round(i), 0);"
	got := Candidates(context.Background(), Threads(q), s, nil, true)
	if len(got) != 1 || got[0].Location.State != knowledge.Lost {
		t.Errorf("candidates = %+v, want the lines not found", got)
	}
}

func TestReviewedLines(t *testing.T) {
	h := "@@ -1,4 +1,4 @@\n a\n-b\n+B\n c\n\\ No newline at end of file"
	if got := reviewedLines(h, 2); len(got) != 2 || got[0] != "B" || got[1] != "c" {
		t.Errorf("reviewedLines = %q", got)
	}
	if got := reviewedLines(h, 4); got != nil {
		t.Errorf("more lines than shown: %q", got)
	}
}

func TestAnEqualLineMovingIntoTheReviewedPlaceDoesNotStandInForIt(t *testing.T) {
	r := gittest.New(t)
	r.Write("src/count.ts", "a();", "b();", "  x++;", "c();", "  x++;")
	head := r.Commit("count")
	// The reviewed x++ (line 3) is rewritten; the other one moves to line 3.
	r.Write("src/count.ts", "  y--;", "c();", "  x++;")
	r.Commit("rewrite")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	cs := []forge.ReviewComment{
		{ID: 1, Path: "src/count.ts", Line: 3, CommitID: head, Side: "RIGHT",
			DiffHunk: "@@ -0,0 +1,3 @@\n+a();\n+b();\n+  x++;", Body: "Why increment here?", Author: "rev", CreatedAt: at(1)},
		{ID: 2, InReplyTo: 1, Body: "It counts the retry.", Author: "dev", CreatedAt: at(2)},
	}
	got := Candidates(context.Background(), Threads(cs), s, nil, false)
	if len(got) != 1 || got[0].Location.State == knowledge.Current {
		t.Errorf("candidates = %+v, want the reviewed line not found unchanged", got)
	}
}

// countingSource counts diffs.
type countingSource struct {
	knowledge.Source
	diffs int
}

func (c *countingSource) Changes(ctx context.Context, commit string) ([]history.FileDiff, error) {
	c.diffs++
	return c.Source.Changes(ctx, commit)
}

func TestThreadsOfOneCommitDiffTheRepositoryOnce(t *testing.T) {
	_, s, head := repo(t)
	counter := &countingSource{Source: s}
	src := Memo(counter)
	q := askedAndAnswered(head)
	second := []forge.ReviewComment{q[0], q[1]}
	second[0].ID, second[1].ID, second[1].InReplyTo = 20, 21, 20
	if got := Candidates(context.Background(), Threads(append(q, second...)), src, nil, false); len(got) != 2 {
		t.Fatalf("candidates = %+v", got)
	}
	if counter.diffs != 1 {
		t.Errorf("diffed %d times, want once", counter.diffs)
	}
}

// fix is the pull request's last version of src/total.ts: the author
// rewrote the reviewed line in answer to the review.
var fix = []string{
	"export function total(items) {",
	"  // per line, like the tax authority",
	"  return items",
	"    .map(round)",
	"    .reduce((s, i) => s + i, 0);",
	"}",
}

// reviewedVersion is src/total.ts as the reviewer saw it.
var reviewedVersion = []string{
	"export function total(items) {",
	"  // per line, like the tax authority",
	"  return items.reduce((s, i) => s + round(i), 0);",
	"}",
}

const (
	reviewedCommit = "1111111111111111111111111111111111111111" // squashed away
	lastCommit     = "2222222222222222222222222222222222222222"
)

// outdatedThread is a remark on line 3 of reviewedCommit that the author
// answered by changing the lines; the host reports it outdated, with the
// pull request's last commit.
func outdatedThread() []forge.ReviewComment {
	return []forge.ReviewComment{
		{ID: 10, Path: "src/total.ts", OriginalLine: 3, OriginalCommitID: reviewedCommit, CommitID: lastCommit,
			Side: "RIGHT", DiffHunk: hunk, Body: "[NON-BLOCKING] round once per line, readable?", Author: "rev", CreatedAt: at(1)},
		{ID: 11, InReplyTo: 10, Path: "src/total.ts", Body: "Split into map and reduce in abc123.", Author: "dev", CreatedAt: at(2)},
	}
}

// hostRevisions serves the two versions, as the code host would, and
// counts the reads.
func hostRevisions(reads *int) Revisions {
	return func(_ context.Context, commit, path string) ([]string, bool) {
		*reads++
		switch {
		case path != "src/total.ts":
			return nil, false
		case commit == reviewedCommit:
			return reviewedVersion, true
		case commit == lastCommit:
			return fix, true
		}
		return nil, false
	}
}

func TestADiscussionIsFollowedToWhatThePullRequestMadeOfItsLines(t *testing.T) {
	r := gittest.New(t)
	r.Write("src/total.ts", append([]string{"import { round } from './round';", ""}, fix...)...)
	r.Commit("squash-merged, then an import above")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	reads := 0
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Read: hostRevisions(&reads)}, false)
	if len(got) != 1 {
		t.Fatalf("an answered remark whose lines the pull request rewrote is not offered: %+v", got)
	}
	c := got[0]
	if !c.Followed || c.Location != (knowledge.Location{State: knowledge.Current, Path: "src/total.ts", Start: 5, End: 7}) {
		t.Errorf("followed=%v to %+v, want the three lines that replaced the reviewed one", c.Followed, c.Location)
	}
	if c.Reviewed.Commit != lastCommit || len(c.ReviewedLines) != 3 || c.ReviewedLines[1] != "    .map(round)" {
		t.Errorf("reviewed = %+v %q", c.Reviewed, c.ReviewedLines)
	}
}

func TestADiscussionIsNotFollowedFromLinesThatReadOtherwise(t *testing.T) {
	_, s, _ := repo(t)
	reads := 0
	revs := func(ctx context.Context, commit, path string) ([]string, bool) {
		if commit == reviewedCommit {
			return []string{"something", "else", "entirely", "here"}, true // not what the review showed
		}
		return hostRevisions(&reads)(ctx, commit, path)
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Read: revs}, true)
	if len(got) != 1 || got[0].Followed {
		t.Errorf("followed from lines that are not the reviewed ones: %+v", got)
	}
}

func TestADiscussionWhoseLinesWereDeletedIsNotFollowed(t *testing.T) {
	without := []string{"export function total(items) {", "  // per line, like the tax authority", "}"}
	r := gittest.New(t)
	r.Write("src/total.ts", without...)
	r.Commit("squash-merged")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	revs := func(_ context.Context, commit, _ string) ([]string, bool) {
		if commit == reviewedCommit {
			return reviewedVersion, true
		}
		return without, true
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Read: revs}, true)
	if len(got) != 1 || got[0].Followed || got[0].Location.State == knowledge.Current {
		t.Errorf("deleted lines followed to their neighbours: %+v", got)
	}
}

func TestDiscussionsBotsStartedAreNotReadForUnlessAllAreAsked(t *testing.T) {
	_, s, _ := repo(t)
	cs := outdatedThread()
	cs[0].Author, cs[0].AuthorIsBot = "Copilot", true
	reads := 0
	if got := Candidates(context.Background(), Threads(cs), s, &Fix{Read: hostRevisions(&reads)}, false); len(got) != 0 || reads != 0 {
		t.Errorf("%d candidates after %d file reads", len(got), reads)
	}
	if got := Candidates(context.Background(), Threads(cs), s, &Fix{Read: hostRevisions(&reads)}, true); len(got) != 1 || !got[0].Followed {
		t.Errorf("with all: %+v", got)
	}
}

func TestADiscussionIsFollowedToWhatLandedBeforeThePullRequestsLastCommit(t *testing.T) {
	const (
		mergeCommit = "3333333333333333333333333333333333333333"
		unreadable  = "4444444444444444444444444444444444444444"
	)
	landed := append([]string{"// landed after a second look", ""}, fix...)
	r := gittest.New(t)
	r.Write("src/total.ts", landed...)
	r.Commit("merged")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	reads := 0
	revs := func(ctx context.Context, commit, path string) ([]string, bool) {
		if commit == mergeCommit || commit == "not-a-commit" { // a reader that takes any name
			reads++
			return landed, true
		}
		return hostRevisions(&reads)(ctx, commit, path)
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s,
		&Fix{Ends: []string{"", "not-a-commit", unreadable, mergeCommit}, Read: revs}, false)
	if len(got) != 1 || !got[0].Followed || got[0].Reviewed.Commit != mergeCommit {
		t.Fatalf("not followed to the merge commit, which comes before the last commit the comment names: %+v", got)
	}
	if got[0].Reviewed.Start != 5 || got[0].Location.Start != 5 {
		t.Errorf("reviewed %+v, located %+v; want the lines as the merge left them", got[0].Reviewed, got[0].Location)
	}
}

func TestADiscussionIsNotFollowedPastWhatLandedWithoutItsLines(t *testing.T) {
	const mergeCommit = "3333333333333333333333333333333333333333"
	_, s, _ := repo(t)
	reads := 0
	revs := func(ctx context.Context, commit, path string) ([]string, bool) {
		if commit == mergeCommit {
			return []string{"export function total(items) {", "  // per line, like the tax authority", "}"}, true
		}
		return hostRevisions(&reads)(ctx, commit, path)
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Ends: []string{mergeCommit}, Read: revs}, true)
	if len(got) != 1 || got[0].Followed {
		t.Errorf("followed to the last commit although what landed has no such lines: %+v", got)
	}
}

func TestLinesDeletedByWhatLandedAreNotFoundByTheirOldText(t *testing.T) {
	const mergeCommit = "3333333333333333333333333333333333333333"
	r := gittest.New(t)
	// The merge deleted the reviewed line; a later copy of it elsewhere in
	// the file must not take the discussion.
	r.Write("src/total.ts", "export function total(items) {", "  // per line, like the tax authority", "}",
		"export function legacyTotal(items) {", "  return items.reduce((s, i) => s + round(i), 0);", "}")
	r.Commit("squash-merged, later a copy of the old line")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	reads := 0
	revs := func(ctx context.Context, commit, path string) ([]string, bool) {
		if commit == mergeCommit {
			return []string{"export function total(items) {", "  // per line, like the tax authority", "}"}, true
		}
		return hostRevisions(&reads)(ctx, commit, path)
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Ends: []string{mergeCommit}, Read: revs}, true)
	if len(got) != 1 || got[0].Location.State != knowledge.Lost {
		t.Errorf("a discussion whose lines the merge deleted was placed on a copy of them: %+v", got)
	}
}

// gitlabThread is outdatedThread as GitLab reports it: no outdated mark, the
// line and commit of the version the comment was written on.
func gitlabThread() []forge.ReviewComment {
	th := outdatedThread()
	th[0].Line, th[0].CommitID = 3, reviewedCommit
	return th
}

func TestADiscussionWithoutAnOutdatedMarkIsFollowedFromAnEarlierVersion(t *testing.T) {
	r := gittest.New(t)
	r.Write("src/total.ts", fix...)
	r.Commit("squash-merged")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	reads := 0
	got := Candidates(context.Background(), Threads(gitlabThread()), s, &Fix{Ends: []string{lastCommit}, Read: hostRevisions(&reads)}, false)
	if len(got) != 1 || !got[0].Followed || got[0].Location.State != knowledge.Current || got[0].Reviewed.Commit != lastCommit {
		t.Errorf("a discussion on an earlier version was not followed to the end: %+v", got)
	}
}

func TestADiscussionTheHostPlacedOnTheEndIsNotReadAgain(t *testing.T) {
	_, s, _ := repo(t)
	th := gitlabThread()
	reads := 0
	Candidates(context.Background(), Threads(th), s, &Fix{Ends: []string{"", reviewedCommit}, Read: hostRevisions(&reads)}, true)
	Candidates(context.Background(), Threads(th), s, &Fix{Read: hostRevisions(&reads)}, true)
	if reads != 0 {
		t.Errorf("%d file reads for discussions already on the pull request's end, or with no end known", reads)
	}
}

func TestLinesThePullRequestOnlyMovedAreNotMarkedAsChanged(t *testing.T) {
	moved := append([]string{"import { round } from './round';", ""}, reviewedVersion...)
	r := gittest.New(t)
	r.Write("src/total.ts", moved...)
	r.Commit("squash-merged")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &knowledge.Store{Root: r.Dir, Git: g}
	revs := func(_ context.Context, commit, _ string) ([]string, bool) {
		if commit == reviewedCommit {
			return reviewedVersion, true
		}
		return moved, commit == lastCommit
	}
	got := Candidates(context.Background(), Threads(outdatedThread()), s, &Fix{Read: revs}, true)
	if len(got) != 1 || got[0].Followed || got[0].Reviewed.Start != 5 || got[0].Location.State != knowledge.Current {
		t.Errorf("lines that only moved: %+v", got)
	}
}

// integrated is the commit that merged the integration branch, with the
// pull request's lines and an import added above them on the branch.
const integrated = "3333333333333333333333333333333333333333"

func throughTheBranch(reads *int, onBranch []string) Revisions {
	return func(ctx context.Context, commit, path string) ([]string, bool) {
		if commit == integrated && path == "src/total.ts" {
			*reads++
			return onBranch, onBranch != nil
		}
		return hostRevisions(reads)(ctx, commit, path)
	}
}

func TestADiscussionOfAnIntegratedPullRequestIsFollowedOnToWhereItsBranchWasMerged(t *testing.T) {
	_, s, _ := repo(t)
	reads := 0
	onBranch := append([]string{"import { round } from './round';", ""}, fix...)
	got := Candidates(context.Background(), Threads(outdatedThread()), s,
		&Fix{Read: throughTheBranch(&reads, onBranch), Then: []string{"", integrated}}, true)
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	c := got[0]
	if !c.Followed || c.Reviewed.Commit != integrated || c.Reviewed.Start != 5 || c.Reviewed.End != 7 {
		t.Errorf("followed=%v, reviewed = %+v; want the lines as the branch was merged, and that the pull request changed them", c.Followed, c.Reviewed)
	}
}

func TestADiscussionOfAnIntegratedPullRequestWhoseLinesTheBranchDeletedIsLost(t *testing.T) {
	_, s, _ := repo(t)
	reads := 0
	got := Candidates(context.Background(), Threads(outdatedThread()), s,
		&Fix{Read: throughTheBranch(&reads, []string{"export function total(items) {", "}"}), Then: []string{integrated}}, true)
	if len(got) != 1 || got[0].Location.State != knowledge.Lost || got[0].Reviewed.Commit != lastCommit {
		t.Errorf("got %+v", got)
	}
}

func TestADiscussionIsNotFollowedOnWhereTheBranchCannotBeRead(t *testing.T) {
	_, s, _ := repo(t)
	reads := 0
	got := Candidates(context.Background(), Threads(outdatedThread()), s,
		&Fix{Read: throughTheBranch(&reads, nil), Then: []string{integrated}}, true)
	if len(got) != 1 || got[0].Reviewed.Commit != lastCommit || !got[0].Followed {
		t.Errorf("got %+v", got)
	}
}

func TestADiscussionOnThePullRequestsLastCommitIsFollowedThroughItsMergeBeforeTheBranchMerge(t *testing.T) {
	_, s, _ := repo(t)
	const merge = "4444444444444444444444444444444444444444"
	// Not outdated: on the pull request's last commit, reviewedCommit.
	cs := []forge.ReviewComment{
		{ID: 10, Path: "src/total.ts", Line: 3, CommitID: reviewedCommit, OriginalLine: 3, OriginalCommitID: reviewedCommit,
			Side: "RIGHT", DiffHunk: hunk, Body: "Why per line?", Author: "rev", CreatedAt: at(1)},
		{ID: 11, InReplyTo: 10, Path: "src/total.ts", Body: "The tax authority.", Author: "dev", CreatedAt: at(2)},
	}
	// Its merge into the branch dropped the lines; the branch, merged,
	// has them again, from another pull request.
	read := func(_ context.Context, commit, _ string) ([]string, bool) {
		switch commit {
		case merge:
			return []string{"export function total(items) {", "}"}, true
		case reviewedCommit, integrated:
			return reviewedVersion, true
		}
		return nil, false
	}
	got := Candidates(context.Background(), Threads(cs), s, &Fix{Ends: []string{merge, reviewedCommit}, Read: read, Then: []string{integrated}}, true)
	if len(got) != 1 || got[0].Location.State != knowledge.Lost {
		t.Errorf("got %+v; lines the merge dropped were taken for those another pull request brought back", got)
	}
}
