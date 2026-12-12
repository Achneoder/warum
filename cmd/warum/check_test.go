package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

var recordedID = regexp.MustCompile(`\.warum/([a-z2-7]{8})\.md`)

// recordedRepo is billingRepo with a committed record on line 2.
func recordedRepo(t *testing.T) (*gittest.Repo, string) {
	t.Helper()
	r := billingRepo(t)
	out, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "Per line, like the tax authority.")
	if code != 0 {
		t.Fatalf("add: %s", errOut)
	}
	r.Commit("docs: record rounding")
	return r, recordedID.FindStringSubmatch(out)[1]
}

func editLine2(r *gittest.Repo) {
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return round(items.reduce((s, i) => s + i, 0));",
		"}")
}

func TestCheckPassesWithoutAffectedRecords(t *testing.T) {
	r, _ := recordedRepo(t)
	r.Write("src/billing.ts",
		"// Totals.",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i, 'line'), 0);",
		"}")
	out, _, code := runCmd(t, "check")
	if code != 0 || !strings.Contains(out, "no recorded reasons affected") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestCheckFailsUntilTheReasonIsKept(t *testing.T) {
	r, id := recordedRepo(t)
	editLine2(r)
	out, _, code := runCmd(t, "check")
	if code != 1 || !strings.Contains(out, id+"  edited  src/billing.ts:2") ||
		!strings.Contains(out, "Per line, like the tax authority.") || !strings.Contains(out, "warum keep "+id+" ") {
		t.Fatalf("exit %d:\n%s", code, out)
	}

	out, errOut, code := runCmd(t, "keep", id)
	if code != 0 || !strings.Contains(out, "Kept .warum/"+id+".md for src/billing.ts:2") {
		t.Fatalf("keep: exit %d: %s%s", code, out, errOut)
	}
	out, _, code = runCmd(t, "check")
	if code != 0 || !strings.Contains(out, "(record updated)") {
		t.Errorf("after keep: exit %d:\n%s", code, out)
	}
	// The record now describes the new code: committed, nothing is affected.
	r.Commit("fix: round the total")
	out, _, code = runCmd(t, "--offline", "src/billing.ts:2")
	if code != 0 || !strings.Contains(out, "Per line, like the tax authority.") || strings.Contains(out, "the code changed since") {
		t.Errorf("query after keep:\n%s", out)
	}
}

func TestCheckStagedIgnoresUnstagedEdits(t *testing.T) {
	r, _ := recordedRepo(t)
	editLine2(r)
	if out, _, code := runCmd(t, "check", "--staged"); code != 0 {
		t.Errorf("unstaged edit failed the staged check:\n%s", out)
	}
	r.Git("add", "src/billing.ts")
	if out, _, code := runCmd(t, "check", "--staged"); code != 1 {
		t.Errorf("staged edit passed:\n%s", out)
	}
}

func TestCheckAgainstABaseChecksCommits(t *testing.T) {
	r, id := recordedRepo(t)
	editLine2(r)
	r.Commit("fix: round the total")
	out, _, code := runCmd(t, "check", "HEAD~1")
	if code != 1 || !strings.Contains(out, id) {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if _, errOut, code := runCmd(t, "check", "--staged", "HEAD~1"); code != 2 {
		t.Errorf("--staged with a base: exit %d: %s", code, errOut)
	}
	if _, _, code := runCmd(t, "check", "--upload-pack=x"); code != 2 {
		t.Errorf("option-like base: exit %d", code)
	}
}

func TestCheckJSON(t *testing.T) {
	r, id := recordedRepo(t)
	editLine2(r)
	out, _, code := runCmd(t, "check", "--json")
	var got checkJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 1 {
		t.Fatalf("exit %d, %v:\n%s", code, err, out)
	}
	if len(got.Findings) != 1 || got.Findings[0].ID != id || got.Findings[0].Effect != "edited" ||
		got.Findings[0].File != ".warum/"+id+".md" || got.Findings[0].Start != 2 || got.Findings[0].Acknowledged {
		t.Errorf("findings = %+v", got.Findings)
	}
}

func TestKeepNeedsLinesWhenTheCodeIsGone(t *testing.T) {
	r, id := recordedRepo(t)
	r.Write("src/billing.ts", "export const total = sum;")
	r.Commit("refactor: simpler")
	r.Remove("src/billing.ts")
	r.Write("src/sum.ts", "export const sum = (xs) => xs.reduce((s, x) => s + round(x, 'line'), 0);")
	_, errOut, code := runCmd(t, "keep", id)
	if code != 1 || !strings.Contains(errOut, "warum keep "+id+" <path>:<line>") {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	out, errOut, code := runCmd(t, "keep", id, "src/sum.ts:1", "-m", "Still per line.")
	if code != 0 || !strings.Contains(out, "src/sum.ts:1") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	data, _ := os.ReadFile(filepath.Join(r.Dir, ".warum", id+".md"))
	if !strings.Contains(string(data), "Still per line.") || strings.Contains(string(data), "tax authority") || !strings.Contains(string(data), "path: src/sum.ts") {
		t.Errorf("record:\n%s", data)
	}
}

func TestKeepRefusesUnknownRecordsAndBadLines(t *testing.T) {
	_, id := recordedRepo(t)
	if _, _, code := runCmd(t, "keep", "nonezzzz"); code != 1 {
		t.Errorf("unknown id: exit %d", code)
	}
	if _, _, code := runCmd(t, "keep", "../../etc/passwd"); code != 1 {
		t.Errorf("path as id: exit %d", code)
	}
	if _, _, code := runCmd(t, "keep", id, "src/billing.ts:9"); code != 2 {
		t.Errorf("line past the end: exit %d", code)
	}
	if _, _, code := runCmd(t, "keep", id, "../outside.ts:1"); code != 2 {
		t.Errorf("path outside: exit %d", code)
	}
}

func TestKeepDoesNotWriteThroughASymlinkedRecord(t *testing.T) {
	r, id := recordedRepo(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(r.Dir, ".warum", id+".md")
	data, _ := os.ReadFile(rec)
	if err := os.WriteFile(victim, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r.Remove(".warum/" + id + ".md")
	if err := os.Symlink(victim, rec); err != nil {
		t.Skip("symlinks not supported:", err)
	}
	if _, _, code := runCmd(t, "keep", id); code == 0 {
		t.Error("keep followed a symbolic link")
	}
	if got, _ := os.ReadFile(victim); string(got) != string(data) {
		t.Error("file outside the repository was changed")
	}
}

func TestKeepRefusesLinesInAnotherRepository(t *testing.T) {
	_, id := recordedRepo(t)
	other := gittest.New(t)
	other.Write("x.ts", "export const x = 1;")
	other.Commit("x")
	_, errOut, code := runCmd(t, "keep", id, filepath.Join(other.Dir, "x.ts")+":1")
	if code == 0 || !strings.Contains(errOut, "not in this repository") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestKeepSanitizesErrorsFromRecords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot hold control characters")
	}
	r, id := recordedRepo(t)
	// A record whose anchor path carries terminal escapes, and whose code
	// is gone, so keep cannot re-anchor and reports the path.
	f := filepath.Join(r.Dir, ".warum", id+".md")
	data, _ := os.ReadFile(f)
	bad := strings.Replace(string(data), "path: src/billing.ts", `path: "src/\u001b]0;pwned\u0007.ts"`, 1)
	if err := os.WriteFile(f, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Write("src/\x1b]0;pwned\x07.ts", "a") // shorter than the anchored range
	_, errOut, code := runCmd(t, "keep", id)
	if code == 0 || !strings.Contains(errOut, "pwned") {
		t.Fatalf("exit %d: %q; want an error naming the file", code, errOut)
	}
	if strings.ContainsAny(errOut, "\x1b\x07") {
		t.Errorf("stderr carries control characters: %q", errOut)
	}
}
