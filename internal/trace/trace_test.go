package trace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
)

func open(t *testing.T, r *gittest.Repo) *history.Git {
	t.Helper()
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestLooksPastReformattingToTheMeaningfulCommit(t *testing.T) {
	r := gittest.New(t)
	r.Write("billing.ts", "export function total(items) {", `  return items.reduce((s, i) => s + round(i, "line"), 0)`, "}")
	origin := r.Commit("fix(billing): round per line item to match the tax authority")
	r.Write("billing.ts", "export function total(items) {", `    return items.reduce((s, i) => s + round(i, 'line'), 0);`, "}")
	style := r.Commit("style: apply prettier")

	res, err := Run(context.Background(), open(t, r), "billing.ts", 2, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != origin {
		t.Fatalf("origin = %s (%s), want the rounding fix", res.Commit.SHA[:7], res.Commit.Subject)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].SHA != style || res.Skipped[0].Reason != "reformatted" {
		t.Errorf("skipped = %+v", res.Skipped)
	}
	if res.Content != `    return items.reduce((s, i) => s + round(i, 'line'), 0);` {
		t.Errorf("content should be the line as it reads now, got %q", res.Content)
	}
}

func TestStopsAtACommitThatChangedTheLinesMeaning(t *testing.T) {
	r := gittest.New(t)
	r.Write("billing.ts", "const total = items.reduce((s, i) => s + round(i), 0)")
	r.Commit("feat: totals")
	r.Write("billing.ts", "const total = items.reduce((s, i) => s + floor(i), 0)")
	change := r.Commit("fix: floor instead of round")

	res, err := Run(context.Background(), open(t, r), "billing.ts", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != change || len(res.Skipped) != 0 {
		t.Errorf("origin = %s, skipped = %+v; a meaning change must never be skipped", res.Commit.Subject, res.Skipped)
	}
}

func TestFollowsALineMovedAndAdaptedIntoAnotherFile(t *testing.T) {
	r := gittest.New(t)
	r.Write("auth.controller.ts",
		"class AuthController {",
		"  forgotPassword(dto) {",
		"    // constant-time response: do not reveal whether the account exists",
		"    void this.sendResetEmail(dto.email);",
		"  }",
		"}")
	origin := r.Commit("fix(auth): prevent email enumeration on forgot-password")
	r.Write("auth.controller.ts", "class AuthController {", "}")
	r.Write("password-reset.service.ts",
		"export class PasswordResetService {",
		"  requestPasswordReset(email) {",
		"    void this.sendResetEmail(email);",
		"  }",
		"}")
	move := r.Commit("refactor: move password flows into a service")

	res, err := Run(context.Background(), open(t, r), "password-reset.service.ts", 3, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != origin {
		t.Fatalf("origin = %q, want the enumeration fix", res.Commit.Subject)
	}
	if res.Origin.Path != "auth.controller.ts" || res.Origin.Line != 4 {
		t.Errorf("origin location = %s:%d", res.Origin.Path, res.Origin.Line)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].SHA != move || res.Skipped[0].Reason != "moved and adapted" {
		t.Errorf("skipped = %+v", res.Skipped)
	}
}

func TestReportsUncommittedLines(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.go", "package a")
	r.Commit("init")
	r.Write("a.go", "package b")

	res, err := Run(context.Background(), open(t, r), "a.go", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Uncommitted || res.Commit != nil {
		t.Errorf("result = %+v", res)
	}
}

func TestAsksAboutAnEarlierRevision(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.go", "var limit = 10 // first version")
	first := r.Commit("first")
	r.Write("a.go", "var limit = 20 // second version")
	r.Commit("second")

	res, err := Run(context.Background(), open(t, r), "a.go", 1, Options{Rev: first})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != first || res.Content != "var limit = 10 // first version" {
		t.Errorf("got %s %q", res.Commit.Subject, res.Content)
	}
}

func TestHonoursTheRepositorysIgnoreRevsFile(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.go", "var limit = 10")
	origin := r.Commit("origin")
	r.Write("a.go", "var limit = 10 // tuned")
	noisy := r.Commit("chore: mass comment update")
	r.Write(".git-blame-ignore-revs", noisy)
	r.Commit("chore: ignore mass update in blame")

	res, err := Run(context.Background(), open(t, r), "a.go", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != origin {
		t.Errorf("origin = %q; commits in .git-blame-ignore-revs must be looked through", res.Commit.Subject)
	}
}

func TestStopsAfterMaxDepth(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.ts", `const message = "a line that keeps being reformatted"`)
	r.Commit("origin")
	for i := 0; i < 3; i++ {
		indent := fmt.Sprintf("%*s", 2*(i+1), "")
		quote := []string{"'", `"`}[i%2]
		r.Write("a.ts", indent+"const message = "+quote+"a line that keeps being reformatted"+quote+";")
		r.Commit(fmt.Sprintf("style %d", i))
	}

	res, err := Run(context.Background(), open(t, r), "a.ts", 1, Options{MaxDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DepthExhausted || len(res.Skipped) != 2 {
		t.Errorf("depth exhausted = %v, skipped %d", res.DepthExhausted, len(res.Skipped))
	}
}

func TestReachesTheRootCommit(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.ts", `const greeting = "hello world"`)
	root := r.Commit("init")
	r.Write("a.ts", `const greeting = 'hello world';`)
	r.Commit("style")

	res, err := Run(context.Background(), open(t, r), "a.ts", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != root || res.Boundary {
		t.Errorf("origin = %q boundary = %v", res.Commit.Subject, res.Boundary)
	}
}

func TestFlagsTheEdgeOfAShallowClone(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.ts", `const greeting = "hello world"`)
	r.Commit("init")
	r.Write("a.ts", `const greeting = "hello, world"`)
	r.Commit("add a comma to the greeting")
	r.Write("b.ts", "unrelated")
	r.Commit("unrelated")

	clone := gittest.New(t)
	src := "file://" + filepath.ToSlash(r.Dir)
	if runtime.GOOS == "windows" {
		src = "file:///" + filepath.ToSlash(r.Dir)
	}
	clone.Git("clone", "-q", "--depth", "2", src, "shallow")
	g, err := history.Open(context.Background(), filepath.Join(clone.Dir, "shallow"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), g, "a.ts", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Boundary {
		t.Errorf("origin %q at the edge of a shallow clone must be flagged", res.Commit.Subject)
	}
}

func TestIgnoresAnIgnoreRevsFileThatIsASymlink(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.go", "var limit = 10")
	r.Commit("origin")
	r.Write("a.go", "var limit = 10 // tuned")
	noisy := r.Commit("chore: mass comment update")
	r.Write("revs.txt", noisy)
	if err := os.Symlink("revs.txt", filepath.Join(r.Dir, ".git-blame-ignore-revs")); err != nil {
		t.Skip("symlinks not supported:", err)
	}
	r.Commit("chore: link ignore file")

	res, err := Run(context.Background(), open(t, r), "a.go", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != noisy {
		t.Errorf("origin = %q; a symlinked ignore file must not be followed", res.Commit.Subject)
	}
}

func TestFollowsTheNewestPartOfAJoinedStatement(t *testing.T) {
	r := gittest.New(t)
	r.Write("guard.ts", "if (", "  account.isBanned ||", "  account.isDeleted", ") {")
	r.Commit("feat: guard banned accounts")
	r.Write("guard.ts", "if (", "  account.isBanned ||", "  account.deletedAt !== null", ") {")
	fix := r.Commit("fix: soft-deleted accounts have deletedAt, not isDeleted")
	r.Write("guard.ts", "if (account.isBanned || account.deletedAt !== null) {")
	style := r.Commit("style: join the condition")

	res, err := Run(context.Background(), open(t, r), "guard.ts", 1, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit.SHA != fix {
		t.Fatalf("origin = %s, want the fix to part of the statement", res.Commit.Subject)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].SHA != style || res.Skipped[0].Reason != "re-wrapped" {
		t.Errorf("skipped = %+v", res.Skipped)
	}
}
