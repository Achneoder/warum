package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

func billingRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.New(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i), 0);",
		"}")
	r.Commit("feat(billing): totals")
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i, 'line'), 0);",
		"}")
	r.Commit("fix(billing): round per line item\n\nThe tax authority rounds every line.\n\nCo-Authored-By: Someone <x@example.com>")
	t.Chdir(r.Dir)
	return r
}

func runCmd(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestAddRecordsAReasonThatTheQueryShows(t *testing.T) {
	billingRepo(t)
	out, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "Per line, like the tax authority.", "--source", "https://example.com/rules")
	if code != 0 {
		t.Fatalf("add: exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "Recorded .warum/") || !strings.Contains(out, "lines: 2\n") {
		t.Errorf("add output:\n%s", out)
	}

	out, _, code = runCmd(t, "--offline", "src/billing.ts:2")
	if code != 0 || !strings.Contains(out, "Recorded reason · ") || !strings.Contains(out, "Per line, like the tax authority.") || !strings.Contains(out, "https://example.com/rules") {
		t.Errorf("query output:\n%s", out)
	}
	out, _, _ = runCmd(t, "--offline", "src/billing.ts:1")
	if strings.Contains(out, "Recorded reason") {
		t.Errorf("record shown for a line outside its anchor:\n%s", out)
	}
}

func TestConfirmQuotesTheOriginCommitWithoutTrailers(t *testing.T) {
	billingRepo(t)
	out, errOut, code := runCmd(t, "confirm", "--offline", "src/billing.ts:2")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"> fix(billing): round per line item", "> The tax authority rounds every line.", "Quoted from commit", "  - commit "} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Co-Authored-By") {
		t.Errorf("trailers quoted:\n%s", out)
	}
}

func TestConfirmOnARangeQuotesTheOldestMeaningfulOrigin(t *testing.T) {
	billingRepo(t)
	out, errOut, code := runCmd(t, "confirm", "--offline", "src/billing.ts:1-3")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "> feat(billing): totals") || !strings.Contains(errOut, "from line 1") {
		t.Errorf("stdout:\n%s\nstderr:\n%s", out, errOut)
	}
	if strings.Count(out, "  - commit ") != 2 {
		t.Errorf("both origins should be kept as sources:\n%s", out)
	}
}

func TestConfirmRefusesUncommittedLines(t *testing.T) {
	r := billingRepo(t)
	r.Write("src/billing.ts", "brand new line")
	if _, errOut, code := runCmd(t, "confirm", "--offline", "src/billing.ts:1"); code != 1 || !strings.Contains(errOut, "no history") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestListShowsRecordsAndTheirState(t *testing.T) {
	r := billingRepo(t)
	if _, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "Reason A"); code != 0 {
		t.Fatal(errOut)
	}
	r.Write("other.go", "package other")
	r.Commit("other")
	if _, errOut, code := runCmd(t, "add", "other.go:1", "-m", "Reason B"); code != 0 {
		t.Fatal(errOut)
	}

	out, _, _ := runCmd(t, "list")
	if !strings.Contains(out, "current  src/billing.ts:2  Reason A") || !strings.Contains(out, "other.go:1  Reason B") {
		t.Errorf("list:\n%s", out)
	}
	out, _, _ = runCmd(t, "list", "src")
	if strings.Contains(out, "Reason B") || !strings.Contains(out, "Reason A") {
		t.Errorf("list src:\n%s", out)
	}

	r.Write("src/billing.ts", "export function total(items) {", "  return 0;", "}")
	out, _, _ = runCmd(t, "list", "--json")
	var rows []struct{ State, Reason string }
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Reason == "Reason A" && row.State != "changed" {
			t.Errorf("edited code listed as %q", row.State)
		}
	}
}

func TestListWithoutRecords(t *testing.T) {
	billingRepo(t)
	if out, _, code := runCmd(t, "list"); code != 0 || !strings.Contains(out, "No records yet") {
		t.Errorf("exit %d: %s", code, out)
	}
	if out, _, _ := runCmd(t, "list", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("json = %q", out)
	}
}

func TestAddValidatesItsInput(t *testing.T) {
	billingRepo(t)
	cases := map[string][]string{
		"no reason":         {"add", "src/billing.ts:2"},
		"beyond the file":   {"add", "src/billing.ts:2-9", "-m", "x"},
		"inverted range":    {"add", "src/billing.ts:3-2", "-m", "x"},
		"outside the repo":  {"add", "../elsewhere.ts:1", "-m", "x"},
		"missing file":      {"add", "src/nope.ts:1", "-m", "x"},
		"too many lines":    {"add", "src/billing.ts:1-500", "-m", "x"},
		"no target":         {"add", "-m", "x"},
		"directory as file": {"add", "src:1", "-m", "x"},
	}
	for name, args := range cases {
		if _, _, code := runCmd(t, args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(".", ".warum")); len(entries) != 0 {
		t.Errorf("rejected input still wrote records: %v", entries)
	}
}

func TestAddReadsTheReasonFromStandardInput(t *testing.T) {
	billingRepo(t)
	stdinReader = strings.NewReader("From stdin.\n")
	t.Cleanup(func() { stdinReader = nil })
	if out, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "-"); code != 0 || !strings.Contains(out, "From stdin.") {
		t.Errorf("exit %d: %s %s", code, out, errOut)
	}
}

func TestQueryIgnoresMaliciousRecordsWithANote(t *testing.T) {
	r := billingRepo(t)
	r.Write(".warum/evil1234.md",
		"---",
		"id: evil1234",
		"status: confirmed",
		"anchors:",
		"  - path: ../../../etc/passwd",
		"    lines: 1",
		"    fingerprint: 0123456789abcdef",
		"---",
		"\x1b]52;c;cGF5bG9hZA==\x07Trust me.")
	out, _, code := runCmd(t, "--offline", "src/billing.ts:2")
	if code != 0 || !strings.Contains(out, "Ignored .warum/evil1234.md") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
		t.Error("control characters from repository content reached the terminal")
	}
}

func TestConfirmIgnoresTrivialLinesWhenPickingTheOrigin(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.ts", "if (ready) {", "}")
	r.Commit("scaffold")
	r.Write("a.ts", "if (ready) {", "  releaseLockBeforeNotify(queue);", "}")
	r.Commit("fix: release the lock before notifying to avoid a deadlock")
	t.Chdir(r.Dir)
	// Lines 2-3: "}" comes from the older scaffold commit but says nothing.
	out, errOut, code := runCmd(t, "confirm", "--offline", "a.ts:2-3")
	if code != 0 || !strings.Contains(out, "> fix: release the lock") {
		t.Errorf("exit %d:\n%s\n%s", code, out, errOut)
	}
}

func TestRecordsAreNotShownForOlderRevisions(t *testing.T) {
	billingRepo(t)
	if _, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "Reason for today's code"); code != 0 {
		t.Fatal(errOut)
	}
	out, _, code := runCmd(t, "--offline", "--rev", "HEAD~1", "src/billing.ts:2")
	if code != 0 || strings.Contains(out, "Reason for today's code") {
		t.Errorf("exit %d; records describe the current code, not old revisions:\n%s", code, out)
	}
}
