package history

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

func TestReadFileFromCommitsAndTheIndex(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, err := Open(ctx, r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	r.Write("a.txt", "one")
	sha := r.Commit("a")
	// A path that looks like a stage number must still be read as a path.
	blob := r.Git("hash-object", "-w", "a.txt")
	stageLike := true
	add := exec.Command("git", "update-index", "--add", "--cacheinfo", "100644,"+blob+",1:x") //nolint:gosec // blob is a SHA from git
	add.Dir = r.Dir
	if out, err := add.CombinedOutput(); err != nil {
		// Git for Windows refuses ':' in paths, so such an entry cannot
		// exist there; anywhere else this must work.
		if runtime.GOOS != "windows" || !strings.Contains(string(out), "Invalid path") {
			t.Fatalf("update-index: %v\n%s", err, out)
		}
		stageLike = false
	}

	if got, err := g.ReadFile(ctx, sha, "a.txt", 100); err != nil || string(got) != "one\n" {
		t.Errorf("commit: %q, %v", got, err)
	}
	if got, err := g.ReadFile(ctx, Index, "a.txt", 100); err != nil || string(got) != "one\n" {
		t.Errorf("index: %q, %v", got, err)
	}
	if got, err := g.ReadFile(ctx, Index, "1:x", 100); stageLike && (err != nil || string(got) != "one\n") {
		t.Errorf("index, stage-like path: %q, %v", got, err)
	}
	if _, err := g.ReadFile(ctx, sha, "a.txt", 2); !errors.Is(err, ErrTooLarge) {
		t.Errorf("limit: %v", err)
	}
	for _, rev := range []string{"HEAD", "--output=x", ""} {
		if _, err := g.ReadFile(ctx, rev, "a.txt", 100); err == nil {
			t.Errorf("revision %q accepted", rev)
		}
	}
	if _, err := g.ReadFile(ctx, sha, "/etc/passwd", 100); err == nil {
		t.Error("absolute path accepted")
	}
}

func TestListDirListsOnlyDirectFiles(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, _ := Open(ctx, r.Dir)
	r.Write(".warum/a.md", "a")
	r.Write(".warum/sub/b.md", "b")
	r.Write("other.md", "c")
	sha := r.Commit("files")
	got, err := g.ListDir(ctx, sha, ".warum")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != ".warum/a.md" || got[0].Mode != "100644" {
		t.Errorf("entries = %+v", got)
	}
	if got, err := g.ListDir(ctx, sha, "missing"); err != nil || len(got) != 0 {
		t.Errorf("missing dir: %+v, %v", got, err)
	}
}

func TestDiffToIndexAndMergeBase(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, _ := Open(ctx, r.Dir)
	r.Write("a.txt", "one")
	base := r.Commit("a")
	r.Write("a.txt", "two")
	r.Git("add", "a.txt")
	r.Write("a.txt", "three")
	diffs, err := g.DiffToIndex(ctx, base)
	if err != nil || len(diffs) != 1 || len(diffs[0].Hunks) != 1 || strings.Join(diffs[0].Hunks[0].Added, "") != "two" {
		t.Errorf("diffs = %+v, %v", diffs, err)
	}

	r.Git("checkout", "-q", "-b", "topic")
	r.Write("b.txt", "b")
	topic := r.Commit("b")
	r.Git("checkout", "-q", "main")
	r.Write("c.txt", "c")
	main := r.Commit("c")
	if got, err := g.MergeBase(ctx, main, topic); err != nil || got != base {
		t.Errorf("merge base = %s, %v; want %s", got, err, base)
	}
	if _, err := g.MergeBase(ctx, "HEAD", topic); err == nil {
		t.Error("symbolic revision accepted")
	}
}

func TestDiffToIndexIgnoresInterHunkContext(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, _ := Open(ctx, r.Dir)
	r.Write("x.txt", "a", "b", "c", "d")
	base := r.Commit("a")
	r.Write("x.txt", "A", "b", "c", "D")
	r.Git("add", "x.txt")
	r.Git("config", "diff.interHunkContext", "5")
	diffs, err := g.DiffToIndex(ctx, base)
	if err != nil || len(diffs) != 1 || len(diffs[0].Hunks) != 2 || diffs[0].Hunks[1].OldStart != 4 {
		t.Errorf("diffs = %+v, %v", diffs, err)
	}
}

func TestADiffFromACommitThisCloneLacksSaysSo(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	r.Write("a.txt", "one")
	sha := r.Commit("a")
	g, err := Open(ctx, r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.DiffToWorktree(ctx, sha); err != nil {
		t.Errorf("known commit: %v", err)
	}
	if _, err := g.DiffToWorktree(ctx, strings.Repeat("ab", 20)); !errors.Is(err, ErrUnknownCommit) {
		t.Errorf("unknown commit: %v, want ErrUnknownCommit", err)
	}
}
