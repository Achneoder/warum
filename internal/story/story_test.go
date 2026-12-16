package story

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/trace"
	"github.com/Achneoder/warum/internal/tracker"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

type fakeProvider struct {
	repo     forge.Repo
	prs      []forge.PullRequest
	prsErr   error
	pulls    map[int]*forge.PullRequest
	comments []forge.ReviewComment
	issues   map[int]*forge.Issue
	issueErr error
	asked    []int
	listed   int
	// syntax, if set, reads references (e.g. GitLab's); else GitHub's.
	syntax forge.Provider
}

func (f *fakeProvider) Repo() forge.Repo { return f.repo }
func (f *fakeProvider) PullRequestsForCommit(context.Context, string) ([]forge.PullRequest, error) {
	f.listed++
	return f.prs, f.prsErr
}
func (f *fakeProvider) PullRequest(_ context.Context, n int) (*forge.PullRequest, error) {
	if p, ok := f.pulls[n]; ok {
		return p, nil
	}
	return nil, forge.ErrNotFound
}
func (f *fakeProvider) ReviewComments(context.Context, int) ([]forge.ReviewComment, error) {
	return f.comments, nil
}
func (f *fakeProvider) Issue(_ context.Context, n int) (*forge.Issue, error) {
	f.asked = append(f.asked, n)
	if f.issueErr != nil {
		return nil, f.issueErr
	}
	if is, ok := f.issues[n]; ok {
		return is, nil
	}
	return nil, forge.ErrNotFound
}

func traced(subject, body string) *trace.Result {
	return &trace.Result{
		Path: "src/billing.ts", Line: 42, Content: "  return round(total, 'line');",
		Origin: &history.BlameLine{Commit: sha, Path: "src/billing.ts", Line: 40},
		Commit: &history.Commit{SHA: sha, Subject: subject, Body: body, Author: "Ada", AuthorTime: time.Unix(0, 0)},
	}
}

var shop = forge.Repo{Host: "github.com", Owner: "acme", Name: "shop"}

func TestBuildCollectsPullRequestDiscussionAndResolvedIssues(t *testing.T) {
	merged := time.Unix(100, 0)
	p := &fakeProvider{
		repo: shop,
		prs: []forge.PullRequest{
			{Number: 1, Title: "unmerged attempt"},
			{Number: 412, Title: "Round per line item", Body: "Fixes #398. See also #12 and #412.", MergedAt: &merged},
		},
		comments: []forge.ReviewComment{
			{ID: 1, Path: "src/billing.ts", OriginalLine: 90, DiffHunk: "@@ -1 +1 @@\n+  return round(total, \"line\")", Body: "why per line?", CreatedAt: time.Unix(1, 0)},
			{ID: 2, InReplyTo: 1, Path: "src/billing.ts", Body: "tax authority does it this way", CreatedAt: time.Unix(2, 0)},
			{ID: 3, Path: "src/other.ts", Line: 40, Body: "unrelated file", CreatedAt: time.Unix(3, 0)},
			{ID: 4, Path: "src/billing.ts", Line: 41, Body: "nit nearby", CreatedAt: time.Unix(4, 0)},
			{ID: 5, Path: "src/billing.ts", Line: 200, Body: "far away", CreatedAt: time.Unix(5, 0)},
		},
		issues: map[int]*forge.Issue{
			398: {Number: 398, Title: "Totals off by a cent"},
			12:  {Number: 12, Title: "Billing epic"},
		},
	}
	s := Build(context.Background(), traced("fix: rounding", ""), p)

	if s.PullRequest == nil || s.PullRequest.Number != 412 {
		t.Fatalf("pull request = %+v; the merged one must win", s.PullRequest)
	}
	if len(s.Discussion) != 2 {
		t.Fatalf("discussion = %+v", s.Discussion)
	}
	first := s.Discussion[0]
	if first.Match != "on this line" || len(first.Comments) != 2 || first.Comments[1].Body != "tax authority does it this way" {
		t.Errorf("first thread = %+v; the thread quoting the line, with its reply, must come first", first)
	}
	if s.Discussion[1].Match != "near this line" {
		t.Errorf("second thread = %+v", s.Discussion[1])
	}
	if len(s.Issues) != 2 || s.Issues[0].Number != 398 || !s.Issues[0].Closes || s.Issues[1].Closes {
		t.Errorf("issues = %+v; the resolved issue first, then mentions", s.Issues)
	}
	for _, n := range p.asked {
		if n == 412 {
			t.Error("the pull request itself was fetched again as an issue")
		}
	}
}

// reviewed is a merged pull request #412 with comments on src/billing.ts,
// the file of the traced line.
func reviewed(comments ...forge.ReviewComment) *fakeProvider {
	merged := time.Unix(100, 0)
	return &fakeProvider{repo: shop, comments: comments,
		prs: []forge.PullRequest{{Number: 412, Title: "Round per line item", MergedAt: &merged}}}
}

func TestADiscussionAboutTheLinesFileIsToldAfterThoseAboutTheLine(t *testing.T) {
	p := reviewed(
		forge.ReviewComment{ID: 1, Path: "src/billing.ts", OnFile: true, Body: "why one file for all totals?", CreatedAt: time.Unix(1, 0)},
		forge.ReviewComment{ID: 2, InReplyTo: 1, Path: "src/billing.ts", Body: "the tax rules read them together", CreatedAt: time.Unix(2, 0)},
		forge.ReviewComment{ID: 3, Path: "src/billing.ts", Line: 41, Body: "nit nearby", CreatedAt: time.Unix(3, 0)},
		forge.ReviewComment{ID: 4, Path: "src/billing.ts", OriginalLine: 90, DiffHunk: "@@ -1 +1 @@\n+  return round(total, \"line\")",
			Body: "why per line?", CreatedAt: time.Unix(4, 0)},
	)
	s := Build(context.Background(), traced("fix: rounding", ""), p)
	var got []string
	for _, th := range s.Discussion {
		got = append(got, th.Match)
	}
	if strings.Join(got, ", ") != "on this line, near this line, about this file" {
		t.Fatalf("discussion = %v; want the line's own threads before the file's, though the file's came first", got)
	}
	if c := s.Discussion[2].Comments; len(c) != 2 || c[1].Body != "the tax rules read them together" {
		t.Errorf("the file thread = %+v; want it with its answer", c)
	}
}

func TestADiscussionAboutAnotherFileIsNotTold(t *testing.T) {
	p := reviewed(forge.ReviewComment{ID: 1, Path: "src/other.ts", OnFile: true, Body: "split this file", CreatedAt: time.Unix(1, 0)})
	if s := Build(context.Background(), traced("fix: rounding", ""), p); len(s.Discussion) != 0 {
		t.Errorf("discussion = %+v; the comment is on another file", s.Discussion)
	}
}

func TestAFileCommentIsNotTakenForOneOnTheLineByItsLineFields(t *testing.T) {
	// A comment on the file has no line, but should a host give one, the
	// whole file is still what it is about.
	p := reviewed(forge.ReviewComment{ID: 1, Path: "src/billing.ts", OnFile: true, Line: 42, OriginalLine: 42,
		DiffHunk: "@@ -1 +1 @@\n+  return round(total, \"line\")", Body: "about the file", CreatedAt: time.Unix(1, 0)})
	s := Build(context.Background(), traced("fix: rounding", ""), p)
	if len(s.Discussion) != 1 || s.Discussion[0].Match != "about this file" {
		t.Errorf("discussion = %+v", s.Discussion)
	}
}

func TestBuildNeverFetchesReferencesIntoOtherRepositories(t *testing.T) {
	p := &fakeProvider{
		repo:   shop,
		prs:    []forge.PullRequest{{Number: 9, Body: "Fixes evil/repo#1 and https://github.com/other/shop/issues/2, relates to acme/shop#3"}},
		issues: map[int]*forge.Issue{1: {Number: 1}, 2: {Number: 2}, 3: {Number: 3}},
	}
	s := Build(context.Background(), traced("x", ""), p)
	if len(p.asked) != 1 || p.asked[0] != 3 || len(s.Issues) != 1 {
		t.Errorf("fetched %v, issues %+v; only acme/shop#3 belongs to this repository", p.asked, s.Issues)
	}
}

func TestBuildFallsBackToTheSquashSubjectAndCommitMessage(t *testing.T) {
	p := &fakeProvider{
		repo:   shop,
		pulls:  map[int]*forge.PullRequest{77: {Number: 77, Title: "from subject"}},
		issues: map[int]*forge.Issue{5: {Number: 5, Title: "from body"}},
	}
	s := Build(context.Background(), traced("fix: thing (#77)", "Closes #5"), p)
	if s.PullRequest == nil || s.PullRequest.Number != 77 {
		t.Errorf("pull request = %+v", s.PullRequest)
	}
	if len(s.Issues) != 1 || !s.Issues[0].Closes {
		t.Errorf("issues = %+v", s.Issues)
	}
}

func TestBuildSaysSoWhenThereIsNoPullRequest(t *testing.T) {
	s := Build(context.Background(), traced("direct push", ""), &fakeProvider{repo: shop})
	if s.PullRequest != nil || !hasNote(s, "No pull request found") {
		t.Errorf("story = %+v", s)
	}
}

func TestBuildDegradesToGitOnlyWhenTheHostFails(t *testing.T) {
	p := &fakeProvider{repo: shop, prsErr: errors.New("GitHub unreachable: timeout")}
	s := Build(context.Background(), traced("fix", "Fixes #1"), p)
	if s.Origin == nil || s.Origin.Subject != "fix" {
		t.Errorf("origin lost: %+v", s.Origin)
	}
	if !hasNote(s, "GitHub unreachable") || len(p.asked) != 0 {
		t.Errorf("notes = %v, asked = %v", s.Notes, p.asked)
	}
}

func TestBuildWithoutProviderUsesGitOnly(t *testing.T) {
	s := Build(context.Background(), traced("fix", ""), nil)
	if s.Origin == nil || s.PullRequest != nil || len(s.Notes) != 0 {
		t.Errorf("story = %+v", s)
	}
}

func TestBuildExplainsUncommittedAndShallowResults(t *testing.T) {
	s := Build(context.Background(), &trace.Result{Path: "a", Line: 1, Uncommitted: true}, &fakeProvider{repo: shop})
	if s.Origin != nil || !hasNote(s, "uncommitted") {
		t.Errorf("uncommitted story = %+v", s)
	}
	tr := traced("x", "")
	tr.Boundary = true
	if s := Build(context.Background(), tr, nil); !hasNote(s, "shallow") {
		t.Errorf("shallow story notes = %v", s.Notes)
	}
}

func TestBuildCapsLinkedIssues(t *testing.T) {
	var refs []string
	issues := map[int]*forge.Issue{}
	for n := 1; n <= 20; n++ {
		refs = append(refs, "#"+strconv.Itoa(n))
		issues[n] = &forge.Issue{Number: n}
	}
	p := &fakeProvider{repo: shop, prs: []forge.PullRequest{{Number: 100, Body: strings.Join(refs, " ")}}, issues: issues}
	s := Build(context.Background(), traced("x", ""), p)
	if len(s.Issues) != maxIssues || len(p.asked) != maxIssues {
		t.Errorf("issues %d, requests %d", len(s.Issues), len(p.asked))
	}
}

func hasNote(s *Story, substr string) bool {
	for _, n := range s.Notes {
		if strings.Contains(n, substr) {
			return true
		}
	}
	return false
}

func TestBuildBoundsLookupsOfReferencesThatDoNotExist(t *testing.T) {
	var refs []string
	for n := 1; n <= 50; n++ {
		refs = append(refs, "#"+strconv.Itoa(n))
	}
	p := &fakeProvider{repo: shop, prs: []forge.PullRequest{{Number: 100, Body: strings.Join(refs, " ")}}}
	Build(context.Background(), traced("x", ""), p)
	if len(p.asked) != maxIssueLookups {
		t.Errorf("requests %d, want %d", len(p.asked), maxIssueLookups)
	}
}

func TestBuildStopsLookingUpIssuesWhenTheHostFails(t *testing.T) {
	p := &fakeProvider{repo: shop, prs: []forge.PullRequest{{Number: 100, Body: "#1 #2 #3 #4"}}, issueErr: errors.New("rate limited")}
	s := Build(context.Background(), traced("x", ""), p)
	if len(p.asked) != 1 || !hasNote(s, "rate limited") {
		t.Errorf("requests %v, notes %v", p.asked, s.Notes)
	}
}

func TestBuildShowsThePullRequestAsItReadsNow(t *testing.T) {
	merged := time.Unix(100, 0)
	p := &fakeProvider{
		repo:  shop,
		prs:   []forge.PullRequest{{Number: 7, Title: "WIP", MergedAt: &merged}},
		pulls: map[int]*forge.PullRequest{7: {Number: 7, Title: "Round per line item", MergedAt: &merged}},
	}
	s := Build(context.Background(), traced("x", ""), p)
	if s.PullRequest == nil || s.PullRequest.Title != "Round per line item" {
		t.Errorf("pull request = %+v", s.PullRequest)
	}
}

func TestBuildMatchesReviewsOnTheLineAsThePullRequestLeftIt(t *testing.T) {
	// The line was moved and adapted after the pull request; the review
	// quoted it in its original form at its original place.
	tr := traced("x", "")
	tr.Path, tr.Content = "src/invoice.ts", "  return roundLine(total);"
	tr.Origin.Content = `  return round(total, "line")`
	p := &fakeProvider{
		repo: shop,
		prs:  []forge.PullRequest{{Number: 7}},
		comments: []forge.ReviewComment{
			{ID: 1, Path: "src/billing.ts", OriginalLine: 90, DiffHunk: "@@ -1 +1 @@\n+  return round(total, \"line\")", Body: "why per line?"},
		},
	}
	s := Build(context.Background(), tr, p)
	if len(s.Discussion) != 1 || s.Discussion[0].Match != "on this line" {
		t.Errorf("discussion = %+v", s.Discussion)
	}
}

func (f *fakeProvider) Refs(text string) []forge.Ref {
	if f.syntax != nil {
		return f.syntax.Refs(text)
	}
	return forge.FindRefs(text, f.repo)
}
func (f *fakeProvider) PullNumberFromCommit(subject, _ string) (int, bool) {
	return forge.PullNumberFromSubject(subject)
}
func (f *fakeProvider) CommitURL(sha string) string {
	return "https://github.com/" + f.repo.String() + "/commit/" + sha
}

func TestBuildTellsMergeRequestsFromIssuesWhereTheHostDoes(t *testing.T) {
	gl, err := forge.NewGitLab(forge.GitLabConfig{Repo: forge.Repo{Host: "gitlab.com", Owner: "acme", Name: "shop"}})
	if err != nil {
		t.Fatal(err)
	}
	mr := forge.PullRequest{Number: 100, Body: "Closes #100. Follows !7, see !100."}
	p := &fakeProvider{repo: shop, syntax: gl, prs: []forge.PullRequest{mr},
		pulls:  map[int]*forge.PullRequest{100: &mr, 7: {Number: 7, Title: "Earlier", State: "merged", URL: "https://gitlab.com/acme/shop/-/merge_requests/7"}},
		issues: map[int]*forge.Issue{100: {Number: 100, Title: "Totals are off"}}}
	s := Build(context.Background(), traced("x", ""), p)
	// Issue #100 is not merge request !100; !100 is this one.
	if len(p.asked) != 1 || p.asked[0] != 100 {
		t.Errorf("issues asked: %v", p.asked)
	}
	if len(s.Issues) != 2 || s.Issues[0].Title != "Totals are off" || !s.Issues[0].Closes ||
		s.Issues[1].Title != "Earlier" || !s.Issues[1].IsPullRequest || s.Issues[1].State != "closed" {
		t.Errorf("issues = %+v", s.Issues)
	}
}

// releaseAndFeature is a commit's pull requests on a team that merges
// features into develop and develop into main: the host lists the release
// pull request first.
func releaseAndFeature() *fakeProvider {
	release := forge.PullRequest{Number: 697, Title: "Staging Release", State: "merged", MergedAt: ptrTime(time.Unix(300, 0))}
	feature := forge.PullRequest{Number: 695, Title: "fix: reset the sub status", State: "merged", MergedAt: ptrTime(time.Unix(100, 0))}
	return &fakeProvider{repo: shop, prs: []forge.PullRequest{release, feature},
		pulls: map[int]*forge.PullRequest{697: &release, 695: &feature}}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestTheStoryIsToldFromThePullRequestThatBroughtTheCommitInNotTheRelease(t *testing.T) {
	s := Build(context.Background(), traced("fix: reset the sub status", ""), releaseAndFeature())
	if s.PullRequest == nil || s.PullRequest.Number != 695 {
		t.Errorf("pull request = %+v, want the feature pull request merged first", s.PullRequest)
	}
}

func TestACommitThatNamesItsPullRequestIsToldFromIt(t *testing.T) {
	p := releaseAndFeature()
	p.prs = p.prs[:1] // a squash commit: only the release contains it
	p.pulls[695].MergeCommit = sha
	s := Build(context.Background(), traced("fix: reset the sub status (#695)", ""), p)
	if s.PullRequest == nil || s.PullRequest.Number != 695 {
		t.Errorf("pull request = %+v, want the one the commit names", s.PullRequest)
	}
	if p.listed != 0 {
		t.Errorf("listed the commit's pull requests %d times although it was merged with the one it names", p.listed)
	}
}

func TestACommitNamingAnEarlierPullRequestIsNotToldFromIt(t *testing.T) {
	p := releaseAndFeature()
	earlier := forge.PullRequest{Number: 12, Title: "feat: rounding", State: "merged", MergeCommit: "1111111111111111111111111111111111111111"}
	p.pulls[12] = &earlier
	s := Build(context.Background(), traced("fix: follow-up to rounding (#12)", ""), p)
	if s.PullRequest == nil || s.PullRequest.Number != 695 {
		t.Errorf("pull request = %+v; a pull request the host does not relate to the commit was taken from its message", s.PullRequest)
	}
}

func TestACommitNamingOneOfItsPullRequestsIsToldFromIt(t *testing.T) {
	p := releaseAndFeature()
	s := Build(context.Background(), traced("chore: release (#697)", ""), p)
	if s.PullRequest == nil || s.PullRequest.Number != 697 || p.listed != 1 {
		t.Errorf("pull request = %+v, listed %d", s.PullRequest, p.listed)
	}
}

func TestACommitNamingNoPullRequestOfThisRepositoryFallsBackToTheList(t *testing.T) {
	p := releaseAndFeature()
	s := Build(context.Background(), traced("fix: crash (#12)", ""), p) // #12 is an issue
	if s.PullRequest == nil || s.PullRequest.Number != 695 || p.listed != 1 {
		t.Errorf("pull request = %+v, listed %d", s.PullRequest, p.listed)
	}
}

func TestACopyOfTheCommitAPullRequestWasMergedWithIsToldFromIt(t *testing.T) {
	const squash = "2222222222222222222222222222222222222222"
	p := releaseAndFeature()
	p.prs = p.prs[:1] // the copy on the release branch is only in the release
	p.pulls[695].MergeCommit = squash
	same := func(_ context.Context, a, b string) bool { return a == squash && b == sha }
	s := BuildWith(context.Background(), traced("fix: reset the sub status (#695)", ""), p, Options{SameChange: same})
	if s.PullRequest == nil || s.PullRequest.Number != 695 || p.listed != 0 {
		t.Errorf("pull request = %+v, listed %d; want the one whose merge commit this copies", s.PullRequest, p.listed)
	}
	if s := BuildWith(context.Background(), traced("fix: reset the sub status (#695)", ""), p,
		Options{SameChange: func(context.Context, string, string) bool { return false }}); s.PullRequest == nil || s.PullRequest.Number != 697 {
		t.Errorf("pull request = %+v; a commit that is no copy was told from the pull request it names", s.PullRequest)
	}
}

func TestTicketsAreFoundInThePullRequestAndTheCommit(t *testing.T) {
	links, errs := tracker.ParseAll([]string{`PAY-\d+ https://acme.atlassian.net/browse/{id}`})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	s := &Story{Origin: &Origin{Subject: "fix: rounding", Body: "Also PAY-2."},
		PullRequest: &forge.PullRequest{Title: "Round per line (PAY-1)", Body: "Closes PAY-3"}}
	s.AddTickets(links)
	var ids []string
	for _, it := range s.Tickets {
		ids = append(ids, it.ID)
	}
	if strings.Join(ids, " ") != "PAY-1 PAY-3 PAY-2" {
		t.Errorf("tickets = %v", ids)
	}
	none := &Story{}
	none.AddTickets(links)
	if none.Tickets != nil {
		t.Error("tickets without a commit")
	}
}
