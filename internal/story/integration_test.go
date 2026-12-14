package story

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/trace"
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
	second := forge.PullRequest{Number: 12, Title: "fix: round per line", Body: "Closes #7.", State: "merged",
		URL: "https://github.com/acme/shop/pull/12"}
	return &integrationHost{
		fakeProvider: &fakeProvider{repo: shop,
			pulls:  map[int]*forge.PullRequest{200: &outer, 11: &first, 12: &second},
			issues: map[int]*forge.Issue{5: {Number: 5, Title: "Billing"}, 7: {Number: 7, Title: "Totals are off"}}},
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
	s := Build(context.Background(), integrated(), h)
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
		12:  {{ID: 1, Path: "src/billing.ts", Line: 40, Body: "Why per line?"}},
		200: {{ID: 2, Path: "src/billing.ts", Line: 40, Body: "Ship it with the branch."}},
	}
	s := Build(context.Background(), integrated(), h)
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
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 || s.PullRequest.Title != "fix: round per line" {
		t.Errorf("pull request = %+v, want #12 as it reads now", s.PullRequest)
	}
}

func TestALineCommittedOnTheIntegrationBranchItselfIsToldFromTheIntegratingPullRequest(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, integrated by %+v, notes %v", s.PullRequest, s.IntegratedBy, s.Notes)
	}
}

func TestAPullRequestThatIntegratesNoOtherIsNotLookedInto(t *testing.T) {
	h := integration()
	for i := range h.commits[200] {
		h.commits[200][i].Message = "wip"
	}
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil || len(h.read) != 0 {
		t.Errorf("pull request = %+v, integrated by %+v, read %v", s.PullRequest, s.IntegratedBy, h.read)
	}
}

func TestACommitNamingTheIntegratingPullRequestItselfIsNoSignOfIntegration(t *testing.T) {
	h := integration()
	for i := range h.commits[200] {
		h.commits[200][i].Message = "fix: review of #200 (#200)"
	}
	Build(context.Background(), integrated(), h)
	if len(h.read) != 0 {
		t.Errorf("read %v", h.read)
	}
}

func TestAShortLineIsNotLookedForInAnIntegratingPullRequest(t *testing.T) {
	h := integration()
	tr := integrated()
	tr.Origin.Content = "  }"
	s := Build(context.Background(), tr, h)
	if s.IntegratedBy != nil || len(h.read) != 0 {
		t.Errorf("integrated by %+v, read %v", s.IntegratedBy, h.read)
	}
}

func TestALineAddedToAnotherFileIsNotTakenForThisOne(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Path = "src/other.ts"
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestARemovedOrUnchangedLineIsNotTakenForAnAddedOne(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Patch = "@@ -1 +1 @@\n-  return round(total, 'line');\n   return round(total, 'line');"
	s := Build(context.Background(), integrated(), h)
	if s.IntegratedBy != nil {
		t.Errorf("integrated by %+v", s.IntegratedBy)
	}
}

func TestTheLookIntoAnIntegratingPullRequestIsBounded(t *testing.T) {
	h := integration()
	var many []forge.PullCommit
	for i := range maxIntegrationCommits + 5 {
		many = append(many, forge.PullCommit{SHA: commitSHA(10 + i), Message: fmt.Sprintf("feat: part (#%d)", 300+i)})
	}
	h.commits[200] = many
	s := Build(context.Background(), integrated(), h)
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
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 0 || len(h.read) != 3 {
		t.Errorf("pull request = %+v, notes %q, read %v", s.PullRequest, s.Notes, h.read)
	}
}

func TestAHostFailingToShowACommitsChangesIsSaidAndTheIntegratingPullRequestTold(t *testing.T) {
	h := integration()
	h.filesErr = errors.New("rate limited")
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(h.read) != 1 ||
		len(s.Notes) != 1 || s.Notes[0] != "Could not look into #200, which integrated other pull requests: rate limited" {
		t.Errorf("pull request = %+v, read %v, notes %q", s.PullRequest, h.read, s.Notes)
	}
}

func TestAHostFailingToShowTheInnerPullRequestIsSaid(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line"
	h.prsErr = errors.New("rate limited")
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "rate limited") {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestAHostFailingToListTheCommitsTellsTheIntegratingPullRequestQuietly(t *testing.T) {
	h := integration()
	h.commitsErr = errors.New("rate limited")
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || len(s.Notes) != 0 {
		t.Errorf("pull request = %+v, notes %q", s.PullRequest, s.Notes)
	}
}

func TestAnUnmergedPullRequestNamedOnTheIntegrationBranchIsNotTold(t *testing.T) {
	h := integration()
	h.pulls[12].State = "closed"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestAnAddedLineThatStartsWithPlusesIsFound(t *testing.T) {
	h := integration()
	h.files[commitSHA(1)][0].Patch = "@@ -1 +1 @@\n+++count;"
	tr := integrated()
	tr.Origin.Content = "\t++count;"
	s := Build(context.Background(), tr, h)
	if s.PullRequest == nil || s.PullRequest.Number != 12 {
		t.Errorf("pull request = %+v", s.PullRequest)
	}
}

func TestACommitNamingTheIntegratingPullRequestIsNotToldAsIntegratedByIt(t *testing.T) {
	h := integration()
	h.commits[200][1].Message = "fix: round per line, as asked in review (#200)"
	h.forCommit = map[string][]forge.PullRequest{commitSHA(1): {*h.pulls[200]}}
	s := Build(context.Background(), integrated(), h)
	if s.PullRequest == nil || s.PullRequest.Number != 200 || s.IntegratedBy != nil {
		t.Errorf("pull request = %+v, integrated by %+v", s.PullRequest, s.IntegratedBy)
	}
}

func TestAHostFailingToShowAPullRequestNamedOnTheIntegrationBranchIsSaid(t *testing.T) {
	h := integration()
	h.pullErr = errors.New("rate limited")
	s := Build(context.Background(), integrated(), h)
	if s.IntegratedBy != nil || len(s.Notes) != 1 || !strings.Contains(s.Notes[0], "rate limited") {
		t.Errorf("integrated by %+v, notes %q", s.IntegratedBy, s.Notes)
	}
}
