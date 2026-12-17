package story

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/trace"
	"github.com/Achneoder/warum/internal/tracker"
)

// integrationHost is a code host that can also list a pull request's
// commits and read a commit's changes.
type integrationHost struct {
	*fakeProvider
	commits    map[int][]forge.PullCommit
	commitsErr error
	files      map[string][]forge.ChangedFile
	filesErr   error
	forCommit  map[string][]forge.PullRequest
	reviews    map[int][]forge.ReviewComment
	read       []string
	// pullErr fails fetching the pull requests merged into #200.
	pullErr error
	// file is src/billing.ts as the squash of #200 left it.
	file    string
	fileErr error
}

// tell builds the story of tr with h as the code host and the repository.
func tell(tr *trace.Result, h *integrationHost) *Story {
	return BuildWith(context.Background(), tr, h, Options{ReadFile: func(_ context.Context, commit, path string) ([]byte, error) {
		if commit != sha || path != "src/billing.ts" {
			return nil, fmt.Errorf("asked for %s:%s", commit, path)
		}
		return []byte(h.file), h.fileErr
	}})
}

func (h *integrationHost) PullRequest(ctx context.Context, n int) (*forge.PullRequest, error) {
	if h.pullErr != nil && n != 200 {
		return nil, h.pullErr
	}
	return h.fakeProvider.PullRequest(ctx, n)
}

func (h *integrationHost) PullRequestCommits(_ context.Context, n int) ([]forge.PullCommit, error) {
	return h.commits[n], h.commitsErr
}

func (h *integrationHost) CommitFiles(_ context.Context, sha string) ([]forge.ChangedFile, error) {
	h.read = append(h.read, sha)
	if h.filesErr != nil {
		return nil, h.filesErr
	}
	return h.files[sha], nil
}

func (h *integrationHost) PullRequestsForCommit(ctx context.Context, sha string) ([]forge.PullRequest, error) {
	if prs, ok := h.forCommit[sha]; ok {
		return prs, nil
	}
	return h.fakeProvider.PullRequestsForCommit(ctx, sha)
}

func (h *integrationHost) ReviewComments(_ context.Context, n int) ([]forge.ReviewComment, error) {
	return h.reviews[n], nil
}

// integrated is the line traced to the squash of pull request #200.
func integrated() *trace.Result {
	tr := traced("Integrate the billing branch (#200)", "")
	tr.Origin.Content = tr.Content
	return tr
}

func commitSHA(i int) string { return fmt.Sprintf("%040x", i+1) }

const theLine = "+  return round(total, 'line');"

// integration is a feature branch, pull request #200, squash-merged into
// the main line as the traced commit. Pull requests #11 and #12 were
// merged into it; #12 brought the line.
func integration() *integrationHost {
	outer := forge.PullRequest{Number: 200, Title: "Integrate the billing branch", Body: "Fixes #5.", State: "merged", MergeCommit: sha,
		URL: "https://github.com/acme/shop/pull/200"}
	first := forge.PullRequest{Number: 11, Title: "feat: invoices", State: "merged"}
	second := forge.PullRequest{Number: 12, Title: "fix: round per line", Body: "Closes #7.", State: "merged", MergeCommit: commitSHA(1),
		URL: "https://github.com/acme/shop/pull/12"}
	return &integrationHost{
		fakeProvider: &fakeProvider{repo: shop,
			pulls:  map[int]*forge.PullRequest{200: &outer, 11: &first, 12: &second},
			issues: map[int]*forge.Issue{5: {Number: 5, Title: "Billing"}, 7: {Number: 7, Title: "Totals are off"}}},
		file: "export function total(lines) {\n  const total = sum(lines);\n  return round(total, 'line');\n}\n",
		commits: map[int][]forge.PullCommit{200: {
			{SHA: commitSHA(0), Message: "feat: invoices (#11)"},
			{SHA: commitSHA(1), Message: "fix: round per line (#12)\n\nRounds each line."},
			{SHA: commitSHA(2), Message: "chore: bump version"},
		}},
		files: map[string][]forge.ChangedFile{
			commitSHA(0): {{Path: "src/billing.ts", Patch: "@@ -1 +1 @@\n+  return total;"}},
			commitSHA(1): {{Path: "src/billing.ts", Patch: "@@ -1 +1 @@\n-  return total;\n" + theLine}},
			commitSHA(2): {{Path: "package.json", Patch: "+  \"version\": \"2\""}},
		},
	}
}

func TestALineFromAPullRequestMergedIntoAnIntegrationBranchIsToldFromIt(t *testing.T) {
	h := integration()
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 {
		t.Fatalf("pull request = %+v, want #12, which brought the line", s.PullRequest)
	}
	if s.IntegratedBy == nil || s.IntegratedBy.Number != 200 {
		t.Errorf("integrated by = %+v, want #200", s.IntegratedBy)
	}
	if strings.Join(h.read, " ") != commitSHA(2)+" "+commitSHA(1) {
		t.Errorf("read the changes of %v; want the newest commits first, up to the one that added the line", h.read)
	}
	if len(s.Notes) != 0 {
		t.Errorf("notes = %v", s.Notes)
	}
}

func TestTheStoryOfAnIntegratedPullRequestKeepsTheIntegratingOnesIssuesAndReview(t *testing.T) {
	h := integration()
	h.reviews = map[int][]forge.ReviewComment{
		// The inner pull request had the line elsewhere: it is found by
		// its text.
		12: {{ID: 1, Path: "src/billing.ts", Line: 3, Body: "Why per line?", DiffHunk: "@@ -1,2 +1,3 @@\n" + theLine},
			{ID: 3, Path: "src/billing.ts", Line: 40, Body: "Unrelated, where the line is now.", DiffHunk: "@@ -38,2 +38,3 @@\n+  log(total);"}},
		200: {{ID: 2, Path: "src/billing.ts", Line: 40, Body: "Ship it with the branch."}},
	}
	s := tell(integrated(), h)
	var said []string
	for _, d := range s.Discussion {
		for _, c := range d.Comments {
			said = append(said, c.Body)
		}
	}
	if strings.Join(said, " | ") != "Why per line? | Ship it with the branch." {
		t.Errorf("discussion = %v; want the inner pull request's review, then the integrating one's", said)
	}
	var issues []int
	for _, is := range s.Issues {
		issues = append(issues, is.Number)
	}
	if fmt.Sprint(issues) != "[7 5]" {
		t.Errorf("issues = %v; want those of both pull requests", issues)
	}
	for _, n := range h.asked {
		if n == 200 || n == 12 {
			t.Errorf("looked up pull request #%d as an issue", n)
		}
	}
}

func TestACommitOnAnIntegrationBranchIsFoundThroughTheHostWhenItsMessageNamesNoPullRequest(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line" // merged with a merge commit; this is a commit of #12
	h.commits[200] = append(h.commits[200][:2], forge.PullCommit{SHA: commitSHA(3), Message: "Merge pull request #12 from acme/round"})
	h.files[commitSHA(3)] = nil
	outer := h.pulls[200]
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*outer, {Number: 12, State: "merged"}}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || s.PullRequest.Title != "fix: round per line" {
		t.Errorf("pull request = %+v, want #12 as it reads now", s.PullRequest)
	}
}

func TestALineCommittedOnTheIntegrationBranchItselfIsToldFromTheIntegratingPullRequest(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, integrated by %+v, notes %v", s.PullRequest, s.IntegratedBy, s.Notes)
	}
}

func TestAPullRequestThatIntegratesNoOtherIsNotLookedInto(t *testing.T) {
	h := integration()
	for i := range h.commits[200] {
		h.commits[200][i].Message = "wip"
	}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(h.read) != 0 {
		t.Errorf("pull request = %+v, integrated by %+v, read %v", s.PullRequest, s.IntegratedBy, h.read)
	}
}

func TestACommitNamingTheIntegratingPullRequestItselfIsNoSignOfIntegration(t *testing.T) {
	h := integration()
	for i := range h.commits[200] {
		h.commits[200][i].Message = "fix: review of #200 (#200)"
	}
	tell(integrated(), h)
	if len(h.read) != 0 {
		t.Errorf("read %v", h.read)
	}
}

func TestAShortLineIsNotLookedForInAnIntegratingPullRequest(t *testing.T) {
	h := integration()
	tr := integrated()
	tr.Origin.Content = "  }"
	s := tell(tr, h)
	if s.IntegratedBy != nil || len(h.read) != 0 {
		t.Errorf("integrated by %+v, read %v", s.IntegratedBy, h.read)
	}
}

func TestALineAddedToAnotherFileIsNotTakenForThisOne(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Path = "src/other.ts"
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestALineTheDiffOnlyShowsAroundAChangeIsNotTakenForAnAddedOne(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Patch = "@@ -1 +1 @@\n   return round(total, 'line');\n+  return total;"
	s := tell(integrated(), h)
	if s.IntegratedBy != nil || len(h.read) != 3 {
		t.Errorf("integrated by %+v, read %v", s.IntegratedBy, h.read)
	}
}

func TestTheLookIntoAnIntegratingPullRequestIsBounded(t *testing.T) {
	h := integration()
	var many []forge.PullCommit
	for i := range maxIntegrationCommits + 5 {
		many = append(many, forge.PullCommit{SHA: commitSHA(10 + i), Message: fmt.Sprintf("feat: part (#%d)", 300+i)})
	}
	h.commits[200] = many
	s := tell(integrated(), h)
	if len(h.read) != maxIntegrationCommits || h.read[0] != commitSHA(10+maxIntegrationCommits+4) {
		t.Errorf("read %d commits, first %s; want the newest %d", len(h.read), h.read[0], maxIntegrationCommits)
	}
	want := fmt.Sprintf("#200 integrated other pull requests; the line was not found in its last %d commits.", maxIntegrationCommits)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 1 || s.Notes[0] != want {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestALineNotFoundInAllCommitsOfAnIntegratingPullRequestNeedsNoNote(t *testing.T) {
	h := integration()
	delete(h.files, commitSHA(1))
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 0 || len(h.read) != 3 {
		t.Errorf("pull request = %+v, notes %q, read %v", s.PullRequest, s.Notes, h.read)
	}
}

func TestAHostFailingToShowACommitsChangesIsSaidAndTheIntegratingPullRequestTold(t *testing.T) {
	h := integration()
	h.filesErr = errors.New("rate limited")
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 1 ||
		len(s.Notes) != 1 || s.Notes[0] != "Could not look into #200, which integrated other pull requests: rate limited" {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestAHostFailingToShowTheInnerPullRequestIsSaid(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line"
	h.prsErr = errors.New("rate limited")
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "rate limited") {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestAHostFailingToListTheCommitsTellsTheIntegratingPullRequestQuietly(t *testing.T) {
	h := integration()
	h.commitsErr = errors.New("rate limited")
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestAnUnmergedPullRequestNamedOnTheIntegrationBranchIsNotTold(t *testing.T) {
	h := integration()
	h.pulls[12].State = "closed"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestAnAddedLineThatStartsWithPlusesIsFound(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Patch = "@@ -1 +1 @@\n+++count;"
	tr := integrated()
	tr.Origin.Content = "\t++count;"
	h.file = "\t++count;\n"
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 {
		t.Errorf("pull request = %+v", s.PullRequest)
	}
}

func TestACommitNamingTheIntegratingPullRequestIsNotToldAsIntegratedByIt(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line, as asked in review (#200)"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestAHostFailingToShowAPullRequestNamedOnTheIntegrationBranchIsSaid(t *testing.T) {
	h := integration()
	h.pullErr = errors.New("rate limited")
	s := tell(integrated(), h)
	if s.IntegratedBy != nil || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "rate limited") {
		t.Errorf("integrated by %+v, notes %q", s.IntegratedBy, s.Notes)
	}
}

func TestAPullRequestWithMoreCommitsThanTheHostListsIsNotLookedInto(t *testing.T) {
	h := integration()
	for len(h.commits[200]) < forge.MaxPullCommits {
		h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(len(h.commits[200])), Message: "wip"})
	}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 0 ||
		len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "more commits than the code host lists") {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestALineThatReadsTheSameAsAnotherInTheFileIsNotAttributed(t *testing.T) {
	h := integration()
	h.file += "function other() {\n    return round(total, 'line');\n}\n"
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(h.read) != 0 ||
		len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "reads the same as 1 others") {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestWithoutTheFileTheIntegratingPullRequestIsKept(t *testing.T) {
	h := integration()
	if s := Build(context.Background(), integrated(), h); s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 0 || len(s.Notes) != 0 {
		t.Errorf("without the repository: pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
	h.fileErr = errors.New("too large")
	if s := tell(integrated(), h); s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 0 || len(s.Notes) != 0 {
		t.Errorf("unreadable file: pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
	h.fileErr, h.file = nil, "something else\n"
	if s := tell(integrated(), h); s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 0 || len(s.Notes) != 0 {
		t.Errorf("line not in the file: pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestAChangeTheHostLeftOutStopsTheLookRatherThanBlamingAnOlderCommit(t *testing.T) {
	h := integration()
	h.files[commitSHA(2)] = []forge.ChangedFile{{Path: "src/billing.ts"}} // too large to show
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 1 ||
		len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "does not show all changes of "+commitSHA(2)[:10]) {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestACommitNamingAnEarlierPullRequestIsToldFromTheOneTheHostRelatesItTo(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: follow-up to invoices (#11)" // #11 was merged with another commit
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200], {Number: 12, State: "merged"}}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 {
		t.Errorf("pull request = %+v, want #12, which the host relates the commit to", s.PullRequest)
	}
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	if s := tell(integrated(), h); s.PullRequest == nil || s.PullRequest.Number != 200 {
		t.Errorf("pull request = %+v; a pull request the host does not relate to the commit was taken from its message", s.PullRequest)
	}
}

func TestAnOpenPullRequestContainingTheCommitIsNotTold(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200], {Number: 13, State: "open"}}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestTicketsOfTheIntegratingPullRequestAreKept(t *testing.T) {
	links, errs := tracker.ParseAll([]string{`PAY-\d+ https://acme.atlassian.net/browse/{id}`})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	h := integration()
	h.pulls[200].Body = "Part of PAY-123."
	h.pulls[12].Body = "See PAY-7."
	s := tell(integrated(), h)
	s.AddTickets(links)
	var ids []string
	for _, tk := range s.Tickets {
		ids = append(ids, tk.ID)
	}
	if strings.Join(ids, " ") != "PAY-7 PAY-123" {
		t.Errorf("tickets = %v", ids)
	}
}

func TestAReformattedOrMovedLineIsToldFromThePullRequestThatAddedIt(t *testing.T) {
	h := integration()
	h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(3), Message: "style: format (#13)"})
	h.pulls[13] = &forge.PullRequest{Number: 13, Title: "style: format", State: "merged", MergeCommit: commitSHA(3)}
	h.files[commitSHA(3)] = []forge.ChangedFile{{Path: "src/billing.ts", Patch: "@@ -1,3 +1,3 @@\n-    return round(total, 'line');\n+  return round(total, 'line');"}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q; want #12, which added the line #13 reformatted", s.PullRequest, s.Notes)
	}
}

func TestARemovedCopyOfTheLineMakesItsPullRequestUnknown(t *testing.T) {
	h := integration()
	h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(3), Message: "refactor: drop the copy (#13)"})
	h.files[commitSHA(3)] = []forge.ChangedFile{{Path: "src/billing.ts", Patch: "@@ -9,3 +9,2 @@\n-  return round(total, 'line');\n }"}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(h.read) != 1 ||
		len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "removed a line that read the same") {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestThePullRequestsAnIntegratingOneNamesAreListedNewestFirstWithTheirCommits(t *testing.T) {
	h := integration()
	h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(3), Message: "fix: follow-up to invoices (#11)"},
		forge.PullCommit{SHA: commitSHA(4), Message: "chore: tidy up (#200)"})
	got, truncated, err := IntegratedPullRequests(context.Background(), h, h.pulls[200])
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	if fmt.Sprint(got) != fmt.Sprintf("[{11 [%s %s]} {12 [%s]}]", commitSHA(3), commitSHA(0), commitSHA(1)) {
		t.Errorf("integrated = %v", got)
	}
	h.pulls[11].MergeCommit = commitSHA(0)
	if !got[0].MergedWith(h.pulls[11], h.pulls[200]) || got[1].MergedWith(h.pulls[11], h.pulls[200]) {
		t.Error("merged with one of the commits naming it, #11 was integrated; #12 is another pull request")
	}
	for _, p := range []*forge.PullRequest{
		nil,
		{Number: 11, State: "closed", MergeCommit: commitSHA(0)},
		{Number: 11, State: "merged", MergeCommit: commitSHA(7)},
		{Number: 11, State: "merged"},
		{Number: 12, State: "merged", MergeCommit: commitSHA(0)},
	} {
		if got[0].MergedWith(p, h.pulls[200]) {
			t.Errorf("MergedWith(%+v) = true", p)
		}
	}
}

// rebased is the integration of #200 after its branch was rebased: the
// commits naming #11 and #12 are copies, not the commits they were merged
// with.
func rebased() *integrationHost {
	h := integration()
	at := func(day int) *time.Time { t := time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC); return &t }
	h.pulls[200].Branch, h.pulls[200].MergedAt = "feature/billing", at(20)
	h.pulls[11].Base, h.pulls[11].MergeCommit, h.pulls[11].MergedAt = "feature/billing", commitSHA(10), at(2)
	h.pulls[12].Base, h.pulls[12].MergeCommit, h.pulls[12].MergedAt = "feature/billing", commitSHA(11), at(3)
	return h
}

// named is the entry for pull request n among those #200 names.
func named(t *testing.T, h *integrationHost, n int) Integrated {
	t.Helper()
	got, _, err := IntegratedPullRequests(context.Background(), h, h.pulls[200])
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range got {
		if in.Number == n {
			return in
		}
	}
	t.Fatalf("#%d is not among %v", n, got)
	return Integrated{}
}

func TestAPullRequestMergedIntoTheIntegrationBranchIsIntegratedAfterARebaseRewroteItsCommit(t *testing.T) {
	h := rebased()
	if !named(t, h, 11).MergedWith(h.pulls[11], h.pulls[200]) || !named(t, h, 12).MergedWith(h.pulls[12], h.pulls[200]) {
		t.Error("pull requests merged into #200's branch were not taken for integrated once a rebase renamed their commits")
	}
}

func TestAPullRequestNamedOnARebasedBranchButMergedElsewhereIsNotIntegrated(t *testing.T) {
	for name, change := range map[string]func(h *integrationHost){
		"merged into another branch": func(h *integrationHost) { h.pulls[11].Base = "main" },
		"merged after the integrating pull request": func(h *integrationHost) {
			later := h.pulls[200].MergedAt.AddDate(0, 0, 1)
			h.pulls[11].MergedAt = &later
		},
		"not merged": func(h *integrationHost) { h.pulls[11].State = "closed" },
		"integrating from a fork, whose branch names say nothing here": func(h *integrationHost) { h.pulls[200].Branch = "" },
		"an empty base on both sides":                                  func(h *integrationHost) { h.pulls[200].Branch, h.pulls[11].Base = "", "" },
	} {
		h := rebased()
		change(h)
		if named(t, h, 11).MergedWith(h.pulls[11], h.pulls[200]) {
			t.Errorf("%s: #11 was taken for integrated by #200", name)
		}
	}
	h := rebased()
	if named(t, h, 11).MergedWith(h.pulls[11], nil) {
		t.Error("without the integrating pull request, a rewritten commit was taken for #11's")
	}
}

func TestALineFromAPullRequestMergedIntoARebasedIntegrationBranchIsToldFromIt(t *testing.T) {
	h := rebased()
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || s.IntegratedBy == nil || s.IntegratedBy.Number != 200 {
		t.Errorf("pull request = %+v, integrated by %+v; want #12 integrated by #200", s.PullRequest, s.IntegratedBy)
	}
}

func TestALineFromAPullRequestMergedElsewhereIsNotToldFromItAfterARebase(t *testing.T) {
	h := rebased()
	h.pulls[12].Base = "main"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v; #12 went to another branch", s.PullRequest, s.IntegratedBy)
	}
}

func TestThePullRequestsAnIntegratingOneNamesNeedItsCommitsListed(t *testing.T) {
	h := integration()
	if got, _, err := IntegratedPullRequests(context.Background(), h.fakeProvider, h.pulls[200]); got != nil || err != nil {
		t.Errorf("a host that cannot list commits: %v, %v", got, err)
	}
	h.commitsErr = errors.New("rate limited")
	if _, _, err := IntegratedPullRequests(context.Background(), h, h.pulls[200]); err == nil {
		t.Error("the host's error was dropped")
	}
	h.commitsErr = nil
	for len(h.commits[200]) < forge.MaxPullCommits {
		h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(9), Message: "wip"})
	}
	if _, truncated, _ := IntegratedPullRequests(context.Background(), h, h.pulls[200]); !truncated {
		t.Error("a list as long as the host lists may be cut off")
	}
}

func TestTheCommitThatAddedTheLineToTheIntegrationBranchIsTold(t *testing.T) {
	h := integration()
	when := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	h.commits[200][1].Author, h.commits[200][1].Date = "Grace", when
	s := tell(integrated(), h)
	want := BranchCommit{Commit: commitSHA(1), Subject: "fix: round per line (#12)", Body: "Rounds each line.", Author: "Grace", Date: when}
	if s.BranchCommit == nil || *s.BranchCommit != want {
		t.Errorf("branch commit = %+v, want %+v", s.BranchCommit, want)
	}
	if s.Origin.Commit != sha || s.Origin.Subject != "Integrate the billing branch (#200)" {
		t.Errorf("origin = %+v; it stays the commit in this history", s.Origin)
	}
}

func TestAMergeCommitThatAddedTheLineToTheIntegrationBranchIsNotTold(t *testing.T) {
	h := integration()
	h.commits[200][1] = forge.PullCommit{SHA: commitSHA(1), Message: "Merge pull request #12 from acme/round", Merge: true}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || s.BranchCommit != nil {
		t.Errorf("pull request = %+v, branch commit = %+v; want #12 and no merge commit's message", s.PullRequest, s.BranchCommit)
	}
}

func TestNoBranchCommitIsToldForALineNotFromAnIntegratedPullRequest(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line" // committed on the branch itself
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.BranchCommit != nil {
		t.Errorf("pull request = %+v, branch commit = %+v", s.PullRequest, s.BranchCommit)
	}
}

// twoCopies is integration() with the line twice in the file, at line 3 as
// traced and at line 8, where a newer commit on the branch added it.
func twoCopies() (*integrationHost, *trace.Result) {
	h := integration()
	h.file += "\nexport function net(lines) {\n  const total = sum(lines) - tax;\n  return round(total, 'line');\n}\n"
	h.files[commitSHA(1)] = []forge.ChangedFile{{Path: "src/billing.ts",
		Patch: "@@ -1,3 +1,4 @@\n export function total(lines) {\n-  return total;\n+  const total = sum(lines);\n" + theLine + "\n }"}}
	h.files[commitSHA(2)] = []forge.ChangedFile{{Path: "src/billing.ts",
		Patch: "@@ -4,0 +5,5 @@\n }\n+\n+export function net(lines) {\n+  const total = sum(lines) - tax;\n" + theLine + "\n+}"}}
	tr := integrated()
	tr.Origin.Line = 3
	return h, tr
}

func TestALineThatReadsLikeAnotherIsToldApartByItsNeighbours(t *testing.T) {
	h, tr := twoCopies()
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || s.IntegratedBy == nil || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, integrated by %+v, notes %q; want #12, which added this copy, not the newer commit that added the other",
			s.PullRequest, s.IntegratedBy, s.Notes)
	}
}

func TestTheOtherCopyIsToldFromTheCommitThatAddedItThere(t *testing.T) {
	h, tr := twoCopies()
	tr.Origin.Line = 8
	h.commits[200][2].Message = "feat: net totals (#11)"
	h.pulls[11].MergeCommit = commitSHA(2)
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 11 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q; want #11, which added the copy at line 8", s.PullRequest, s.Notes)
	}
}

func TestCopiesWithTheSameNeighboursAreNotToldApart(t *testing.T) {
	h, tr := twoCopies()
	h.file = "  const total = sum(lines);\n  return round(total, 'line');\n}\n  const total = sum(lines);\n  return round(total, 'line');\n}\n"
	tr.Origin.Line = 2
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(h.read) != 0 ||
		len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "reads the same as 1 others") {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestAnOriginLineThatIsNotTheLineIsNotToldApart(t *testing.T) {
	h, tr := twoCopies()
	tr.Origin.Line = 2 // the file has another line there
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "reads the same as 1 others") {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestLinesOfAnotherHunkAreNoNeighbours(t *testing.T) {
	h, tr := twoCopies()
	// The newer commit adds a copy at the end of a hunk; the next hunk
	// starts with the line after this one's copy.
	h.files[commitSHA(2)] = []forge.ChangedFile{{Path: "src/billing.ts",
		Patch: "@@ -1,2 +1,3 @@\n   const total = sum(lines);\n" + theLine + "\n@@ -9,1 +10,1 @@\n }"}}
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 {
		t.Errorf("pull request = %+v, want #12: the copy's neighbour after it is not known", s.PullRequest)
	}
}

func TestARemovedCopyStillMakesAToldApartLinesPullRequestUnknown(t *testing.T) {
	h, tr := twoCopies()
	h.files[commitSHA(2)] = []forge.ChangedFile{{Path: "src/billing.ts", Patch: "@@ -20,3 +20,2 @@\n   x();\n-  return round(total, 'line');\n }"}}
	s := tell(tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "removed a line that read the same") {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

// blankApart is the line twice, told apart only by a neighbour beyond a
// blank line: before it if before, else after it.
func blankApart(before bool) (*integrationHost, *trace.Result) {
	h := integration()
	copyAt := func(x string) string {
		if before {
			return x + "();\n\n  return round(total, 'line');\n\n}\n"
		}
		return "{\n\n  return round(total, 'line');\n\n" + x + "();\n"
	}
	h.file = copyAt("a") + copyAt("b")
	patch := strings.ReplaceAll(copyAt("a"), "\n", "\n+")
	h.files[commitSHA(1)] = []forge.ChangedFile{{Path: "src/billing.ts", Patch: "@@ -0,0 +1,5 @@\n+" + strings.TrimSuffix(patch, "+")}}
	tr := integrated()
	tr.Origin.Line = 3
	return h, tr
}

func TestNeighboursAreTheClosestLinesThatAreNotBlank(t *testing.T) {
	for _, before := range []bool{true, false} {
		h, tr := blankApart(before)
		if s := tell(tr, h); s.PullRequest == nil || s.PullRequest.Number != 12 || len(s.Notes) != 0 {
			t.Errorf("told apart %s: pull request = %+v, notes %q", map[bool]string{true: "before", false: "after"}[before], s.PullRequest, s.Notes)
		}
	}
}

func TestAMergeOfTheIntegrationBranchIntoAFeatureBranchIsNotTakenForAddingTheLine(t *testing.T) {
	h := integration()
	// #13's branch took in the integration branch, line and all; the host
	// lists the merge as #13's.
	h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: commitSHA(3), Message: "Merge branch 'billing' into feature", Merge: true})
	h.files[commitSHA(3)] = h.files[commitSHA(1)]
	h.pulls[13] = &forge.PullRequest{Number: 13, Title: "feat: feature", State: "merged"}
	h.forCommit = map[string][]forge.PullRequest{commitSHA(3): {{Number: 13, State: "merged"}}}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q; want #12, which the merge only passed on", s.PullRequest, s.Notes)
	}
}

func TestAMergeOfAPullRequestIntoTheIntegrationBranchIsTakenForAddingTheLine(t *testing.T) {
	h := integration()
	h.commits[200][1] = forge.PullCommit{SHA: commitSHA(1), Message: "Merge pull request #12 from acme/round", Merge: true}
	s := tell(integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}
