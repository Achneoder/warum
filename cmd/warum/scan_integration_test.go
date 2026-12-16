package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
)

// integrationHost is fakeHost that also lists a pull request's commits.
type integrationHost struct {
	*fakeHost
	commits    map[int][]forge.PullCommit
	commitsErr map[int]error
	// files are files at commits only the code host has, by commit and
	// path: the deleted feature branch's.
	files map[[2]string]string
	// forCommit are the pull requests the host lists for a commit.
	forCommit map[string][]forge.PullRequest
	lookups   int
}

func (h *integrationHost) PullRequestsForCommit(_ context.Context, sha string) ([]forge.PullRequest, error) {
	h.lookups++
	return h.forCommit[sha], nil
}

func (h *integrationHost) FileAt(_ context.Context, commit, path string) ([]byte, error) {
	if f, ok := h.files[[2]string{commit, path}]; ok {
		return []byte(f), nil
	}
	return nil, forge.ErrNotFound
}

func (h *integrationHost) PullRequestCommits(_ context.Context, n int) ([]forge.PullCommit, error) {
	return h.commits[n], h.commitsErr[n]
}

func (h *integrationHost) CommitFiles(context.Context, string) ([]forge.ChangedFile, error) {
	return nil, errors.New("the scan reads no commit's changes")
}

// otherSHA is a commit of the feature branch that is not in the history
// here.
const otherSHA = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

// integratedRepo is reviewedRepo where #412 was merged into a feature
// branch with the commit squash, which #200 then merged into the main line
// as that one commit; #500 and #600 follow as in mergedRepo.
func integratedRepo(t *testing.T) *integrationHost {
	t.Helper()
	_, h := integratedRepoAnd(t)
	return h
}

const billingLine = "  return items.reduce((s, i) => s + round(i, 'line'), 0);"

// integratedRepoAnd is integratedRepo with its repository; more are lines
// the squash adds to src/billing.ts after the reviewed ones.
func integratedRepoAnd(t *testing.T, more ...string) (*gittest.Repo, *integrationHost) {
	t.Helper()
	r, host := reviewedRepo(t)
	r.Write("src/billing.ts", append([]string{"export function total(items) {", billingLine, "}", "// end"}, more...)...)
	r.Commit("Integrate the billing branch (#200)")
	squash := r.Git("rev-parse", "HEAD")
	r.Write("docs/a.md", "a")
	r.Commit("docs: a (#500)")
	r.Write("docs/b.md", "b")
	r.Commit("docs: b (#600)")
	host.others = map[int]string{200: "Integrate the billing branch", 500: "Docs", 600: "More docs"}
	host.pr.State, host.pr.MergeCommit = "merged", squash
	host.merged = map[int]string{200: squash}
	h := &integrationHost{fakeHost: host, commits: map[int][]forge.PullCommit{
		200: {
			{SHA: squash, Message: "feat(billing): round per line (#412)"},
			{SHA: otherSHA, Message: "chore: bump version"},
		},
	}}
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) { return h, nil }
	return r, h
}

func TestScanListsTheDiscussionsOfPullRequestsAnIntegratingOneMerged(t *testing.T) {
	h := integratedRepo(t)
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		`Review discussions of #412 "Round per line item" (integrated by #200):`, "[1] src/billing.ts:2",
		"dev: The tax authority rounds every line",
		"Read 4 pull request(s): 1 discussion(s) to record in 1 of them.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	if !slices.Equal(h.asked, []int{600, 500, 200, 412}) {
		t.Errorf("asked for %v, want each integrated pull request right after the one that integrated it", h.asked)
	}
}

func TestScanCountsIntegratedPullRequestsAgainstTheLimit(t *testing.T) {
	h := integratedRepo(t)
	out, errOut, code := runCmd(t, "harvest", "--scan", "--limit", "3")
	if code != 0 || strings.Contains(out, "#412") || !slices.Equal(h.asked, []int{600, 500, 200}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
	if strings.Contains(errOut, "limit") {
		t.Errorf("the commits of #200 were listed with the limit used up: %s", errOut)
	}
	h.asked = nil
	if out, _, _ := runCmd(t, "harvest", "--scan", "--limit", "4"); !strings.Contains(out, "(integrated by #200)") {
		t.Errorf("--limit 4 did not reach #412:\n%s", out)
	}
}

func TestScanLeavesOutAPullRequestAnIntegratingOneOnlyMentions(t *testing.T) {
	h := integratedRepo(t)
	h.pr.MergeCommit = otherSHA // merged with another commit: the one naming it follows up on it
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") || !strings.Contains(out, "Read 3 pull request(s)") ||
		!slices.Equal(h.asked, []int{600, 500, 200, 412}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
	h.pr.MergeCommit, h.pr.State = h.commits[200][0].SHA, "closed"
	if out, _, _ := runCmd(t, "harvest", "--scan"); strings.Contains(out, "[1]") {
		t.Errorf("a pull request that was not merged is listed:\n%s", out)
	}
}

func TestScanReadsAnIntegratedPullRequestOnce(t *testing.T) {
	h := integratedRepo(t)
	// #600 merged it as well (a cherry-pick of the same commit, say).
	h.commits[600] = []forge.PullCommit{{SHA: h.commits[200][0].SHA, Message: "Merge pull request #412 from acme/round"}}
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !slices.Equal(h.asked, []int{600, 412, 500, 200}) || strings.Count(out, "#412") != 1 {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

func TestScanReadsAPullRequestMentionedFirstUnderTheOneThatMergedIt(t *testing.T) {
	h := integratedRepo(t)
	// #600 follows up on #412; #200, merged before it, merged it.
	h.commits[600] = []forge.PullCommit{{SHA: otherSHA, Message: "fix: follow-up to rounding (#412)"}}
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") || !slices.Equal(h.asked, []int{600, 412, 500, 200}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

func TestScanSaysWhenAnIntegratingPullRequestHasMoreCommitsThanListed(t *testing.T) {
	h := integratedRepo(t)
	for len(h.commits[200]) < forge.MaxPullCommits {
		h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: otherSHA, Message: "wip"})
	}
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") ||
		!strings.Contains(errOut, "#200 has more commits than the code host lists") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestScanGoesOnWhenTheCommitsOfAPullRequestCannotBeListed(t *testing.T) {
	h := integratedRepo(t)
	limited := errors.New("rate limit")
	h.commitsErr = map[int]error{200: limited}
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "#412") || !strings.Contains(errOut, "could not list the commits of #200: rate limit") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
	// The code host answers in between: the scan goes on.
	h.commitsErr = map[int]error{200: limited, 500: limited, 600: limited}
	if _, errOut, code := runCmd(t, "harvest", "--scan"); code != 0 || strings.Count(errOut, "could not list the commits") != 3 {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestScanStopsWhenIntegratedPullRequestsKeepFailing(t *testing.T) {
	h := integratedRepo(t)
	limited := errors.New("rate limit")
	h.commits[600] = []forge.PullCommit{
		{SHA: otherSHA, Message: "feat: a (#801)"}, {SHA: otherSHA, Message: "feat: b (#802)"}, {SHA: otherSHA, Message: "feat: c (#803)"},
	}
	h.failing = map[int]error{801: limited, 802: limited, 803: limited}
	_, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 1 || !strings.Contains(errOut, "stopped after 3") || !slices.Equal(h.asked, []int{600, 803, 802, 801}) {
		t.Errorf("exit %d, asked %v: %s", code, h.asked, errOut)
	}
}

func TestScanReadsAPullRequestOnceWhenTheMainLineNamesItAfterAnIntegratingOne(t *testing.T) {
	r, host := mergedRepo(t)
	host.others[600] = "Release"
	// #600, merged last, merged #412 again; the main line names #412 too.
	h := &integrationHost{fakeHost: host, commits: map[int][]forge.PullCommit{
		600: {{SHA: r.Git("rev-parse", "HEAD~2"), Message: "Merge pull request #412 from acme/round"}},
	}}
	host.pr.MergeCommit = r.Git("rev-parse", "HEAD~2")
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) { return h, nil }
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Count(out, "[1]") != 1 || !strings.Contains(out, "(integrated by #600)") ||
		!slices.Equal(h.asked, []int{600, 412, 500}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

func TestScanCountsAFailedListOfCommitsAmongTheFailuresInARow(t *testing.T) {
	h := integratedRepo(t)
	limited := errors.New("rate limit")
	h.commitsErr = map[int]error{600: limited}
	h.failing = map[int]error{500: limited, 200: limited}
	if _, errOut, code := runCmd(t, "harvest", "--scan"); code != 1 || !strings.Contains(errOut, "stopped after 3 pull requests in a row failed") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestScanStopsAtTheLimitWhenIntegratedPullRequestsUsedIt(t *testing.T) {
	h := integratedRepo(t)
	h.commits[600] = []forge.PullCommit{{SHA: h.commits[200][0].SHA, Message: "Merge pull request #412 from acme/round"}}
	out, _, code := runCmd(t, "harvest", "--scan", "--limit", "2")
	if code != 0 || !strings.Contains(out, "(integrated by #600)") || !slices.Equal(h.asked, []int{600, 412}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

// onTheDeletedBranch moves #412 and its review onto commits only the code
// host has, as when the feature branch was deleted after #200 merged it:
// the file there reads as the squash left it.
func onTheDeletedBranch(h *integrationHost, more ...string) {
	const merge, head = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	file := strings.Join(append([]string{"export function total(items) {", billingLine, "}", "// end"}, more...), "\n") + "\n"
	h.files = map[[2]string]string{{merge, "src/billing.ts"}: file, {head, "src/billing.ts"}: file}
	h.pr.MergeCommit, h.pr.Head = merge, head
	h.commits[200][0].SHA = merge
	for i := range h.comments {
		if h.comments[i].CommitID != "" {
			h.comments[i].CommitID, h.comments[i].OriginalCommitID = head, head
		}
	}
}

func TestScanFollowsTheLinesOfAnIntegratedPullRequestThroughTheMergeOfItsBranch(t *testing.T) {
	h := integratedRepo(t)
	onTheDeletedBranch(h)
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") || !strings.Contains(out, "[1] src/billing.ts:2") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

// onARebasedBranch is onTheDeletedBranch where the branch was also rebased
// before #200 merged it: the commit naming #412 is a copy, not the one
// #412 was merged with.
func onARebasedBranch(h *integrationHost) {
	onTheDeletedBranch(h)
	h.commits[200][0].SHA = "3333333333333333333333333333333333333333"
	h.pr.Base, h.branches = "feature/billing", map[int]string{200: "feature/billing"}
}

func TestScanListsThePullRequestsMergedIntoAnIntegrationBranchThatWasRebased(t *testing.T) {
	h := integratedRepo(t)
	onARebasedBranch(h)
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") || !strings.Contains(out, "[1] src/billing.ts:2") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestScanLeavesOutAPullRequestARebasedBranchNamesThatWentToAnotherBranch(t *testing.T) {
	h := integratedRepo(t)
	onARebasedBranch(h)
	h.pr.Base = "main"
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "#412") || !strings.Contains(out, "Read 3 pull request(s)") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestScanDoesNotTakeACopyOfIntegratedLinesEditedSinceForThem(t *testing.T) {
	// A copy of the reviewed line stands further down; the reviewed one
	// was changed on the main line since. Found by its text, the copy
	// would pass for it.
	r, h := integratedRepoAnd(t, "function legacy(items) {", billingLine, "}")
	onTheDeletedBranch(h, "function legacy(items) {", billingLine, "}")
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + roundLine(i), 0);",
		"}",
		"// end",
		"function legacy(items) {", billingLine, "}")
	r.Commit("refactor: round lines elsewhere (#700)")
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") {
		t.Errorf("exit %d: the copy was taken for the reviewed line:\n%s", code, out)
	}
}

func TestScanWithPathsListsOnlyTheDiscussionsOfIntegratedPullRequestsOnThem(t *testing.T) {
	h := integratedRepo(t)
	if out, _, _ := runCmd(t, "harvest", "--scan", "src"); !strings.Contains(out, "(integrated by #200)") {
		t.Errorf("scan of src:\n%s", out)
	}
	// #200 also changed docs/: scanned for them, it is read, and #412,
	// whose discussion is on src/, is left out.
	h.asked = nil
	out, _, code := runCmd(t, "harvest", "--scan", "docs/a.md", "src/billing.ts")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") {
		t.Errorf("scan of src/billing.ts:\n%s", out)
	}
	h.commits[500] = []forge.PullCommit{{SHA: h.commits[200][0].SHA, Message: "Merge pull request #412 from acme/round"}}
	h.asked = nil
	out, _, code = runCmd(t, "harvest", "--scan", "docs/a.md")
	if code != 0 || strings.Contains(out, "[1]") || !slices.Equal(h.asked, []int{500, 412}) {
		t.Errorf("exit %d, asked %v: a discussion outside docs/a.md was listed:\n%s", code, h.asked, out)
	}
}

func TestScanListsAPullRequestFetchedAlreadyWhenTheLimitIsReached(t *testing.T) {
	h := integratedRepo(t)
	// #600 mentions #412; #200 merged #412 and, last, #801, which uses up
	// the limit before #412 comes.
	h.commits[600] = []forge.PullCommit{{SHA: otherSHA, Message: "fix: follow-up (#412)"}}
	h.commits[200] = append(h.commits[200], forge.PullCommit{SHA: otherSHA, Message: "feat: x (#801)"}, forge.PullCommit{SHA: otherSHA, Message: "feat: y (#802)"})
	h.others[801], h.others[802] = "X", "Y"
	out, errOut, code := runCmd(t, "harvest", "--scan", "--limit", "5")
	if code != 0 || !strings.Contains(out, "(integrated by #200)") || !slices.Equal(h.asked, []int{600, 412, 500, 200, 802}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
	if !strings.Contains(errOut, "the limit was reached; 1 more pull request(s) named by #200 were not read") {
		t.Errorf("stderr: %s", errOut)
	}
}

func TestScanListsAMainLinePullRequestFetchedAlreadyWhenTheLimitIsReached(t *testing.T) {
	h := integratedRepo(t)
	// #600 mentions #200 and #900, which use up the limit before #500.
	h.commits[600] = []forge.PullCommit{{SHA: otherSHA, Message: "fix: follow-up (#200)"}, {SHA: otherSHA, Message: "fix: follow-up (#900)"}}
	h.others[900] = "Other"
	out, _, code := runCmd(t, "harvest", "--scan", "--limit", "3")
	if code != 0 || !slices.Equal(h.asked, []int{600, 900, 200}) || !strings.Contains(out, "Read 2 pull request(s)") {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

func TestInAnyTakesWholePathSegments(t *testing.T) {
	for _, c := range []struct {
		path string
		dirs []string
		want bool
	}{
		{"src/a.ts", nil, true},
		{"src/a.ts", []string{"."}, true},
		{"src/a.ts", []string{"src"}, true},
		{"src/a.ts", []string{"src/a.ts"}, true},
		{"srcx/a.ts", []string{"src"}, false},
		{"src/a.tsx", []string{"src/a.ts"}, false},
		{"docs/a.md", []string{"src", "docs"}, true},
	} {
		if got := inAny(c.path, c.dirs); got != c.want {
			t.Errorf("inAny(%q, %q) = %v", c.path, c.dirs, got)
		}
	}
}

func TestScanCountsASuccessfulListOfCommitsAsAnAnswer(t *testing.T) {
	h := integratedRepo(t)
	limited := errors.New("rate limit")
	// #600 mentions #500, then two pull requests that fail; #500's commits
	// are listed fine; then #200 fails too.
	h.commits[600] = []forge.PullCommit{
		{SHA: otherSHA, Message: "feat: b (#802)"}, {SHA: otherSHA, Message: "feat: a (#801)"}, {SHA: otherSHA, Message: "fix: follow-up (#500)"},
	}
	h.failing = map[int]error{801: limited, 802: limited, 200: limited}
	_, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(errOut, "stopped") || !slices.Equal(h.asked, []int{600, 500, 801, 802, 200}) {
		t.Errorf("exit %d, asked %v: %s", code, h.asked, errOut)
	}
}

func TestHarvestRecordsAnIntegratedPullRequestsDiscussionWhereTheScanOffersIt(t *testing.T) {
	r, h := integratedRepoAnd(t, "function legacy(items) {", billingLine, "}")
	onTheDeletedBranch(h, "function legacy(items) {", billingLine, "}")
	squash := r.Git("rev-parse", "HEAD~2")
	h.forCommit = map[string][]forge.PullRequest{h.pr.MergeCommit: {
		{Number: 412, State: "merged", MergeCommit: h.pr.MergeCommit},
		{Number: 300, State: "merged", MergeCommit: otherSHA}, // merged elsewhere, not into HEAD
		{Number: 200, State: "merged", MergeCommit: squash},
	}}
	// Since, the reviewed line was changed; its copy further down was not.
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + roundLine(i), 0);",
		"}",
		"// end",
		"function legacy(items) {", billingLine, "}")
	r.Commit("refactor: round lines elsewhere (#700)")
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 1 || len(records(t, r)) != 0 {
		t.Errorf("exit %d: recorded the copy for the reviewed line: %s", code, errOut)
	}
}

func TestHarvestAsksForNoIntegratingPullRequestWhenTheMergeCommitIsHere(t *testing.T) {
	h := integratedRepo(t) // #412's merge commit is the squash on the main line
	if out, errOut, code := runCmd(t, "harvest", "412"); code != 0 || !strings.Contains(out, "[1] src/billing.ts:2") || h.lookups != 0 {
		t.Errorf("exit %d, %d lookups:\n%s\n%s", code, h.lookups, out, errOut)
	}
}

func TestScanAndHarvestAgreeOnABranchMergedWithAMergeCommit(t *testing.T) {
	r, host := reviewedRepo(t)
	main := r.Git("rev-parse", "--abbrev-ref", "HEAD")
	r.Git("checkout", "-q", "-b", "billing")
	r.Write("src/billing.ts", "export function total(items) {", billingLine, "}", "// end")
	r.Commit("feat(billing): round per line (#412)")
	inner := r.Git("rev-parse", "HEAD")
	// The branch changed the reviewed line again before it was merged.
	r.Write("src/billing.ts", "export function total(items) {", "  return items.reduce((s, i) => s + roundLine(i), 0);", "}", "// end")
	r.Commit("chore: tweak")
	tweak := r.Git("rev-parse", "HEAD")
	r.Git("checkout", "-q", main)
	r.Git("merge", "-q", "--no-ff", "-m", "Merge pull request #200 from acme/billing", "billing")
	host.pr.State, host.pr.MergeCommit, host.pr.Head = "merged", inner, inner
	for i := range host.comments {
		if host.comments[i].CommitID != "" {
			host.comments[i].CommitID, host.comments[i].OriginalCommitID = inner, inner
		}
	}
	host.others = map[int]string{200: "Integrate the billing branch"}
	host.merged = map[int]string{200: r.Git("rev-parse", "HEAD")}
	h := &integrationHost{fakeHost: host, commits: map[int][]forge.PullCommit{
		200: {{SHA: inner, Message: "feat(billing): round per line (#412)"}, {SHA: tweak, Message: "chore: tweak"}},
	}}
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) { return h, nil }

	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") || !slices.Equal(h.asked, []int{200, 412}) {
		t.Errorf("exit %d, asked %v: the scan offers a discussion whose lines were changed since:\n%s", code, h.asked, out)
	}
	if _, _, code := runCmd(t, "harvest", "412", "1"); code != 1 || len(records(t, r)) != 0 {
		t.Errorf("exit %d: harvest recorded it", code)
	}
}
