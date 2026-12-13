package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

// mergedRepo is reviewedRepo with #412 squash-merged and newer pull
// requests merged after it: #500 without review comments, #600 the code
// host does not know.
func mergedRepo(t *testing.T) (*gittest.Repo, *fakeHost) {
	t.Helper()
	r, host := reviewedRepo(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i, 'line'), 0);",
		"}",
		"// end")
	r.Commit("feat(billing): round per line (#412)")
	r.Write("docs/a.md", "a")
	r.Commit("docs: a (#500)")
	r.Write("docs/b.md", "b")
	r.Commit("docs: b (#600)")
	host.others = map[int]string{500: "Docs"}
	host.pr.State = "merged"
	return r, host
}

func TestScanListsDiscussionsToRecordOfTheMergedPullRequests(t *testing.T) {
	_, host := mergedRepo(t)
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		`Review discussions of #412 "Round per line item":`, "[1] src/billing.ts:2",
		"dev: The tax authority rounds every line",
		"Read 2 pull request(s): 1 discussion(s) to record in 1 of them.",
		"warum harvest <pull request> <number>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Docs") {
		t.Errorf("a pull request without discussions is listed:\n%s", out)
	}
	if !strings.Contains(errOut, "skipped #600: the code host does not know it") {
		t.Errorf("stderr: %s", errOut)
	}
	if !slices.Equal(host.asked, []int{600, 500, 412}) {
		t.Errorf("asked for %v, want the newest first", host.asked)
	}
}

func TestScanReadsAtMostLimitPullRequestsAndOnlyThoseOfThePaths(t *testing.T) {
	_, host := mergedRepo(t)
	if out, _, code := runCmd(t, "harvest", "--scan", "--limit", "2"); code != 0 || strings.Contains(out, "#412") {
		t.Errorf("--limit 2 reached #412:\n%s", out)
	}
	if !slices.Equal(host.asked, []int{600, 500}) {
		t.Errorf("asked for %v", host.asked)
	}
	host.asked = nil
	out, _, code := runCmd(t, "harvest", "--scan", "src")
	if code != 0 || !strings.Contains(out, "#412") || !slices.Equal(host.asked, []int{412}) {
		t.Errorf("scan of src asked for %v:\n%s", host.asked, out)
	}
	host.asked = nil
	if _, _, code := runCmd(t, "harvest", "--scan", "docs/a.md"); code != 0 || !slices.Equal(host.asked, []int{500}) {
		t.Errorf("scan of docs/a.md asked for %v", host.asked)
	}
	if _, errOut, code := runCmd(t, "harvest", "--scan", t.TempDir()); code != 2 || !strings.Contains(errOut, "not in this repository") {
		t.Errorf("a path outside: exit %d: %s", code, errOut)
	}
}

func TestScanSkipsWhatIsRecordedAndHarvestRefusesToRecordItTwice(t *testing.T) {
	r, _ := mergedRepo(t)
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatal(errOut)
	}
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "#412") || !strings.Contains(out, "no discussion left to record") {
		t.Errorf("scan after recording:\n%s", out)
	}
	id := records(t, r)[0].ID
	out, _, _ = runCmd(t, "harvest", "412")
	if !strings.Contains(out, "(already recorded as "+id+")") || strings.Contains(out, "Record one as") {
		t.Errorf("listing after recording:\n%s", out)
	}
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 1 || !strings.Contains(errOut, "already recorded as "+id) {
		t.Errorf("recording again: exit %d: %s", code, errOut)
	}
	if n := len(records(t, r)); n != 1 {
		t.Errorf("records = %d, want 1", n)
	}
}

func TestScanStopsWhenTheCodeHostKeepsFailing(t *testing.T) {
	r, host := mergedRepo(t)
	for _, n := range []int{701, 702, 703} {
		r.Write("docs/c.md", strings.Repeat("c", n))
		r.Commit(fmt.Sprintf("docs: c (#%d)", n))
		host.others[n] = "Docs"
	}
	limited := errors.New("rate limit")
	// Failures with an answer between them: the scan goes on.
	host.failing = map[int]error{703: limited, 702: limited, 600: limited}
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "#412") || strings.Count(errOut, "rate limit") != 3 {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
	host.failing = map[int]error{703: limited, 702: limited, 701: limited}
	host.asked = nil
	_, errOut, code = runCmd(t, "harvest", "--scan")
	if code != 1 || !strings.Contains(errOut, "stopped after 3 pull requests in a row failed") || len(host.asked) != 3 {
		t.Errorf("exit %d, asked %v: %s", code, host.asked, errOut)
	}
}

func TestScanFlags(t *testing.T) {
	billingRepo(t)
	for _, args := range [][]string{
		{"harvest", "--scan", "--all"},
		{"harvest", "--scan", "-m", "x"},
		{"harvest", "--scan", "--limit", "0"},
		{"harvest", "--scan", "--limit", "201"},
	} {
		if _, _, code := runCmd(t, args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

func TestScanWithoutMergedPullRequestsSaysWhatItLooksFor(t *testing.T) {
	reviewedRepo(t)
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || !strings.Contains(out, "No merged pull request found") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestScanLeavesOutDiscussionsOnLinesEditedSinceAndPullRequestsNamedTwice(t *testing.T) {
	r, host := mergedRepo(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + roundLine(i), 0);",
		"}",
		"// end")
	r.Commit("Revert part of #412 (#412)")
	out, _, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") || !strings.Contains(out, "no discussion left to record") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if !slices.Equal(host.asked, []int{412, 600, 500}) {
		t.Errorf("asked for %v, want each pull request once", host.asked)
	}
}

func TestScanLeavesOutPullRequestsThatWereNotMerged(t *testing.T) {
	_, host := mergedRepo(t)
	host.pr.State = "closed"
	out, errOut, code := runCmd(t, "harvest", "--scan")
	if code != 0 || strings.Contains(out, "[1]") || !strings.Contains(errOut, "skipped #412: not merged") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestHarvestRecordsADiscussionNamedTwiceOnce(t *testing.T) {
	r, _ := reviewedRepo(t)
	if _, errOut, code := runCmd(t, "harvest", "412", "1", "1"); code != 0 {
		t.Fatal(errOut)
	}
	if n := len(records(t, r)); n != 1 {
		t.Errorf("records = %d, want 1", n)
	}
}

func TestHarvestShowsARecordedDiscussionWhoseLinesChangedAsBoth(t *testing.T) {
	r, _ := reviewedRepo(t)
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatal(errOut)
	}
	id := records(t, r)[0].ID
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + roundLine(i), 0);",
		"}")
	out, _, _ := runCmd(t, "harvest", "412")
	if !strings.Contains(out, "(edited since the review)  (already recorded as "+id+")") {
		t.Errorf("edited lines: %s", out)
	}
	r.Remove("src/billing.ts")
	out, _, _ = runCmd(t, "harvest", "412", "--all")
	if !strings.Contains(out, "(not found in the working tree)  (already recorded as "+id+")") {
		t.Errorf("removed lines: %s", out)
	}
}

func TestScanRefusesPathsOfANestedRepository(t *testing.T) {
	r, _ := mergedRepo(t)
	r.Write("vendor/lib/lib.go", "package lib")
	r.Git("-C", "vendor/lib", "init", "-q")
	if _, errOut, code := runCmd(t, "harvest", "--scan", "vendor/lib/lib.go"); code != 2 || !strings.Contains(errOut, "not in this repository") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestScanCountsAPullRequestTheCodeHostDoesNotKnowAsAnAnswer(t *testing.T) {
	r, host := mergedRepo(t)
	for _, n := range []int{701, 702, 703} {
		r.Write("docs/c.md", strings.Repeat("c", n))
		r.Commit(fmt.Sprintf("docs: c (#%d)", n))
		host.others[n] = "Docs"
	}
	limited := errors.New("rate limit")
	// Two failures, two unknown pull requests, one failure: no three in a row.
	delete(host.others, 701)
	host.failing = map[int]error{703: limited, 702: limited, 500: limited}
	if out, errOut, code := runCmd(t, "harvest", "--scan"); code != 0 || !strings.Contains(out, "#412") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestScanTakesSeveralDashedPathsAfterTheFlagTerminator(t *testing.T) {
	r, host := mergedRepo(t)
	r.Write("-a.md", "a")
	r.Commit("docs: dashed a (#801)")
	r.Write("-b.md", "b")
	r.Commit("docs: dashed b (#802)")
	host.others[801], host.others[802] = "A", "B"
	if _, errOut, code := runCmd(t, "harvest", "--scan", "--", "-a.md", "-b.md"); code != 0 || !slices.Equal(host.asked, []int{802, 801}) {
		t.Errorf("exit %d, asked %v: %s", code, host.asked, errOut)
	}
}
