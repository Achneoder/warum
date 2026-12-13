package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

func frame(body string) string { return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body) }

func TestLSPCommandServesOverStdio(t *testing.T) {
	lspStdin = strings.NewReader(
		frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`) +
			frame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`) +
			frame(`{"jsonrpc":"2.0","method":"exit"}`))
	t.Cleanup(func() { lspStdin = os.Stdin })
	out, errOut, code := runCmd(t, "lsp")
	if code != 0 || !strings.Contains(out, `"hoverProvider":true`) || !strings.Contains(out, `"id":2,"result":null`) {
		t.Errorf("exit %d: %s %s", code, out, errOut)
	}
}

func TestLSPCommandFailsWhenTheClientExitsWithoutShutdown(t *testing.T) {
	lspStdin = strings.NewReader(frame(`{"jsonrpc":"2.0","method":"exit"}`))
	t.Cleanup(func() { lspStdin = os.Stdin })
	if _, errOut, code := runCmd(t, "lsp"); code != 1 || !strings.Contains(errOut, "exit without shutdown") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestLSPCommandTakesNoArguments(t *testing.T) {
	if _, _, code := runCmd(t, "lsp", "extra"); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestLSPStoryTellsTheLineAsTheCommandLineDoes(t *testing.T) {
	r := gittest.New(t)
	r.Write("tax.go", "package tax", "const rate = 19")
	r.Commit("feat: tax at the standard rate")
	r.Git("remote", "add", "origin", "https://github.com/acme/shop.git")

	got, err := lineStory(true)(context.Background(), r.Dir, "tax.go", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tax.go:2", "const rate = 19", "feat: tax at the standard rate"} {
		if !strings.Contains(got, want) {
			t.Errorf("story lacks %q:\n%s", want, got)
		}
	}
	if _, err := lineStory(true)(context.Background(), r.Dir, "tax.go", 3); err == nil {
		t.Error("a line past the end got a story")
	}
}

func TestLSPStoryIsNotToldFromARepositoryNestedInTheServedOne(t *testing.T) {
	parent := gittest.New(t)
	parent.Write("a.go", "package a")
	parent.Commit("init")
	parent.Write("vendor/lib/lib.go", "package lib")
	parent.Git("-C", "vendor/lib", "init", "-q")
	parent.Git("-C", "vendor/lib", "add", ".")
	parent.Git("-C", "vendor/lib", "commit", "-q", "-m", "nested")
	parent.Git("-C", "vendor/lib", "remote", "add", "origin", "https://github.com/someone/else.git")

	_, err := lineStory(true)(context.Background(), parent.Dir, "vendor/lib/lib.go", 1)
	if err == nil || !strings.Contains(err.Error(), "another git repository") {
		t.Errorf("story from a nested repository: %v, want a refusal", err)
	}
	if _, err := lineStory(true)(context.Background(), parent.Dir, "a.go", 1); err != nil {
		t.Errorf("story from the served repository: %v", err)
	}
}

func recordLines(t *testing.T, r *gittest.Repo, path string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Dir, path))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestLSPRecordQuotesTheHistoryAsConfirmDoes(t *testing.T) {
	r := billingRepo(t)
	lines := recordLines(t, r, "src/billing.ts")
	got, err := lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 1, 2, lines, " ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.File, ".warum/") || got.ID == "" || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "oldest origin") {
		t.Errorf("recorded %+v", got)
	}
	out, _, _ := runCmd(t, "--offline", "src/billing.ts:2")
	if !strings.Contains(out, "Recorded reason") || !strings.Contains(out, "totals") {
		t.Errorf("the record does not quote the oldest origin:\n%s", out)
	}
}

func TestLSPRecordKeepsTheGivenWordsEvenForUncommittedLines(t *testing.T) {
	r := billingRepo(t)
	got, err := lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 2, 2, recordLines(t, r, "src/billing.ts"), "Per line, like the tax authority.")
	if err != nil || len(got.Notes) != 0 {
		t.Fatalf("recorded %+v, %v", got, err)
	}
	out, _, _ := runCmd(t, "--offline", "src/billing.ts:2")
	if !strings.Contains(out, "Per line, like the tax authority.") || !strings.Contains(out, "round per line item") {
		t.Errorf("record lacks the words or the commit as source:\n%s", out)
	}

	r.Write("fresh.go", "package fresh", "const x = 1")
	fresh := recordLines(t, r, "fresh.go")
	if _, err := lineRecord(true)(context.Background(), r.Dir, "fresh.go", 2, 2, fresh, ""); err == nil || !strings.Contains(err.Error(), "type the reason") {
		t.Errorf("quoting uncommitted lines: %v, want a refusal", err)
	}
	got, err = lineRecord(true)(context.Background(), r.Dir, "fresh.go", 2, 2, fresh, "Starts at one.")
	if err != nil || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "only your reason") {
		t.Errorf("own words on uncommitted lines: %+v, %v", got, err)
	}
}

func TestLSPRecordRefusesWhenTheFileChangedMeanwhile(t *testing.T) {
	r := billingRepo(t)
	lines := recordLines(t, r, "src/billing.ts")
	lines[1] += " // seen before a save"
	_, err := lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 2, 2, lines, "Why.")
	if err == nil || !strings.Contains(err.Error(), "changed meanwhile") {
		t.Errorf("record of lines that changed: %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(r.Dir, ".warum")); len(entries) != 0 {
		t.Errorf("saved %v anyway", entries)
	}
}

func TestLSPRecordIsNotMadeInARepositoryNestedInTheServedOne(t *testing.T) {
	parent := gittest.New(t)
	parent.Write("a.go", "package a")
	parent.Commit("init")
	parent.Write("vendor/lib/lib.go", "package lib")
	parent.Git("-C", "vendor/lib", "init", "-q")
	parent.Git("-C", "vendor/lib", "add", ".")
	parent.Git("-C", "vendor/lib", "commit", "-q", "-m", "nested")

	_, err := lineRecord(true)(context.Background(), parent.Dir, "vendor/lib/lib.go", 1, 1, []string{"package lib"}, "Why.")
	if err == nil || !strings.Contains(err.Error(), "another git repository") {
		t.Errorf("record in a nested repository: %v, want a refusal", err)
	}
}

func TestLSPRecordOfMixedLinesKeepsTheHistoryOfTheCommittedOnes(t *testing.T) {
	r := billingRepo(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce((s, i) => s + round(i, 'line'), 0);",
		"  // not committed yet",
		"}")
	lines := recordLines(t, r, "src/billing.ts")
	if _, err := lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 2, 3, lines, ""); err == nil || !strings.Contains(err.Error(), "line 3 has uncommitted changes") {
		t.Errorf("quoting mixed lines: %v, want a refusal", err)
	}
	got, err := lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 2, 3, lines, "Per line.")
	if err != nil {
		t.Fatal(err)
	}
	if notes := strings.Join(got.Notes, "\n"); !strings.Contains(notes, "Line 3 has uncommitted changes") || strings.Contains(notes, "Quoting") || !strings.Contains(notes, "sources from the oldest origin") {
		t.Errorf("notes %q, want the uncommitted line named and nothing said to be quoted", got.Notes)
	}
	body, err := os.ReadFile(filepath.Join(r.Dir, filepath.FromSlash(got.File)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "- commit ") || strings.Contains(string(body), "no history") {
		t.Errorf("record lacks the commit of line 2 as source:\n%s", body)
	}
	// Only "}" is committed: too short to pick an origin from, it still
	// gives the commit.
	got, err = lineRecord(true)(context.Background(), r.Dir, "src/billing.ts", 3, 4, lines, "Closing.")
	if err != nil || strings.Contains(strings.Join(got.Notes, " "), "no history") {
		t.Errorf("record of a new line and a committed brace: %+v, %v", got, err)
	}
}

func TestJoinInts(t *testing.T) {
	for want, ns := range map[string][]int{"3": {3}, "3 and 5": {3, 5}, "3, 5 and 8": {3, 5, 8}} {
		if got := joinInts(ns); got != want {
			t.Errorf("joinInts(%v) = %q, want %q", ns, got, want)
		}
	}
}
