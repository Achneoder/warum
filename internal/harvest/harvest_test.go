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

	cs := Candidates(context.Background(), Threads(askedAndAnswered(head)), s, false)
	if len(cs) != 1 {
		t.Fatalf("candidates = %+v", cs)
	}
	c := cs[0]
	if !c.Asks || c.Outdated || c.Location != (knowledge.Location{State: knowledge.Current, Path: "src/total.ts", Start: 4, End: 5}) {
		t.Errorf("candidate = %+v", c)
	}
}

func TestTheReviewedLinesAreFoundByContentWithoutTheCommit(t *testing.T) {
	_, s, _ := repo(t)
	cs := askedAndAnswered("0123456789012345678901234567890123456789") // a commit this clone lacks (squash merge)
	got := Candidates(context.Background(), Threads(cs), s, false)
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
	got := Candidates(context.Background(), Threads(askedAndAnswered(head)), s, false)
	if len(got) != 1 || got[0].Location.State != knowledge.Changed {
		t.Errorf("candidates = %+v", got)
	}
}

func TestOnlyAnsweredQuestionsFromPeopleOnKeptLinesAreOfferedByDefault(t *testing.T) {
	_, s, head := repo(t)
	q := askedAndAnswered(head)
	tests := map[string]struct {
		comments []forge.ReviewComment
		all      bool // still offered with --all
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
		"no question": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Body = "Nice."
			return c
		}(), all: true},
		"outdated": {comments: func() []forge.ReviewComment {
			c := append([]forge.ReviewComment(nil), q...)
			c[0].Line, c[0].StartLine = 0, 0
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
			if got := Candidates(ctx, Threads(tc.comments), s, false); len(got) != 0 {
				t.Errorf("offered by default: %+v", got)
			}
			if got := Candidates(ctx, Threads(tc.comments), s, true); (len(got) == 1) != tc.all {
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
	got := Candidates(context.Background(), Threads(q), s, false)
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
	got := Candidates(context.Background(), Threads(cs), s, false)
	if len(got) != 1 || got[0].Location.State == knowledge.Current {
		t.Errorf("candidates = %+v, want the reviewed line not found unchanged", got)
	}
}

// countingSource counts diffs.
type countingSource struct {
	Source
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
	if got := Candidates(context.Background(), Threads(append(q, second...)), src, false); len(got) != 2 {
		t.Fatalf("candidates = %+v", got)
	}
	if counter.diffs != 1 {
		t.Errorf("diffed %d times, want once", counter.diffs)
	}
}

func TestWithoutAHunkTheLinesComeFromTheCommit(t *testing.T) {
	_, s, head := repo(t)
	cs := askedAndAnswered(head)
	cs[0].DiffHunk = ""
	got := Candidates(context.Background(), Threads(cs), s, false)
	if len(got) != 1 || got[0].Location.State != knowledge.Current || got[0].Location.Start != 2 {
		t.Errorf("candidates = %+v", got)
	}
	// Without the commit there is nothing to tell what was reviewed.
	cs = askedAndAnswered("0123456789012345678901234567890123456789")
	cs[0].DiffHunk = ""
	if got := Candidates(context.Background(), Threads(cs), s, false); len(got) != 1 || got[0].Location.State != knowledge.Lost {
		t.Errorf("without hunk or commit: %+v", got)
	}
}
