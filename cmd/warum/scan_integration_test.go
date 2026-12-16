package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
)

// integrationHost is fakeHost that also lists a pull request's commits.
type integrationHost struct {
	*fakeHost
	commits    map[int][]forge.PullCommit
	commitsErr map[int]error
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
	r, host := reviewedRepo(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i, 'line'), 0);",
		"}",
		"// end")
	r.Commit("Integrate the billing branch (#200)")
	squash := r.Git("rev-parse", "HEAD")
	r.Write("docs/a.md", "a")
	r.Commit("docs: a (#500)")
	r.Write("docs/b.md", "b")
	r.Commit("docs: b (#600)")
	host.others = map[int]string{200: "Integrate the billing branch", 500: "Docs", 600: "More docs"}
	host.pr.State, host.pr.MergeCommit = "merged", squash
	h := &integrationHost{fakeHost: host, commits: map[int][]forge.PullCommit{
		200: {
			{SHA: squash, Message: "feat(billing): round per line (#412)"},
			{SHA: otherSHA, Message: "chore: bump version"},
		},
	}}
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) { return h, nil }
	return h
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
	out, _, code := runCmd(t, "harvest", "--scan", "--limit", "3")
	if code != 0 || strings.Contains(out, "#412") || !slices.Equal(h.asked, []int{600, 500, 200}) {
		t.Errorf("exit %d, asked %v:\n%s", code, h.asked, out)
	}
}

func TestScanLeavesOutAPullRequestAnIntegratingOneOnlyMentions(t *testing.T) {
	h := integratedRepo(t)
	h.pr.MergeCommit = otherSHA // merged with another commit: the one naming it follows up on it
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") || !strings.Contains(out, "Read 3 pull request(s)") {
		t.Errorf("exit %d:\n%s", code, out)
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
