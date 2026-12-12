package guard

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

var code = []string{
	"func charge(c Card) error {",
	"\tif c.Expired() {",
	"\t\treturn nil",
	"\t}",
	"\treturn gateway.Charge(c)",
	"}",
	"",
	"func refund(c Card) error {",
	"\treturn nil",
	"}",
}

// setup commits code with a record anchored to lines start..end of pay.go
// and returns the repository, its git handle and the record's id.
func setup(t *testing.T, start, end int) (*gittest.Repo, *history.Git, string) {
	t.Helper()
	r := gittest.New(t)
	r.Write("pay.go", code...)
	sha := r.Commit("feat: charge")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := &knowledge.Record{
		ID: "keepzzzz", Status: knowledge.StatusConfirmed, Confirmed: time.Unix(0, 0).UTC(),
		Anchors: []knowledge.Anchor{{Path: "pay.go", Start: start, End: end,
			Fingerprint: knowledge.Fingerprint(code[start-1 : end]), Commit: sha}},
		Body: "Expired cards are skipped on purpose: the bank charges a fee per decline.",
	}
	if _, err := (&knowledge.Store{Root: r.Dir, Git: g}).Save(rec); err != nil {
		t.Fatal(err)
	}
	r.Commit("docs: record why expired cards are skipped")
	return r, g, rec.ID
}

func check(t *testing.T, r *gittest.Repo, g *history.Git, target Target) *Result {
	t.Helper()
	if target.Rev == "" {
		target.Root = r.Dir
	}
	res, err := Check(context.Background(), g, g.Head(context.Background()), target)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func with(lines []string, i int, repl ...string) []string {
	out := append([]string{}, lines[:i]...)
	out = append(out, repl...)
	return append(out, lines[i+1:]...)
}

func wantOne(t *testing.T, res *Result, effect Effect, acknowledged bool) {
	t.Helper()
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v, want one", res.Findings)
	}
	f := res.Findings[0]
	if f.Effect != effect || f.Acknowledged != acknowledged {
		t.Errorf("finding = %s acknowledged=%v, want %s acknowledged=%v", f.Effect, f.Acknowledged, effect, acknowledged)
	}
	if f.Before.Path != "pay.go" || f.Before.Start != 2 || f.Before.End != 4 {
		t.Errorf("before = %+v, want pay.go:2-4", f.Before)
	}
}

func TestChangesAroundAnchoredCodePass(t *testing.T) {
	cases := map[string]func(r *gittest.Repo){
		"nothing changed":      func(*gittest.Repo) {},
		"lines inserted above": func(r *gittest.Repo) { r.Write("pay.go", append([]string{"// Package pay.", ""}, code...)...) },
		"neighbour edited":     func(r *gittest.Repo) { r.Write("pay.go", with(code, 4, "\treturn gateway.Charge(ctx, c)")...) },
		"line inserted right after": func(r *gittest.Repo) {
			r.Write("pay.go", with(code, 3, "\t}", "\tlog.Print(c)")...)
		},
		"reformatted": func(r *gittest.Repo) {
			r.Write("pay.go", with(with(code, 1, "\tif c.Expired()   {"), 2, "\t\treturn nil;")...)
		},
		"file renamed": func(r *gittest.Repo) {
			r.Remove("pay.go")
			r.Write("payment.go", code...)
			r.Git("add", "-A")
		},
		"block moved within the file": func(r *gittest.Repo) {
			moved := append(append(append([]string{}, code[:1]...), "\tlog.Print(c)", "\t// moved below"), code[4:]...)
			moved = append(moved, "// was:", code[1], code[2], code[3])
			r.Write("pay.go", moved...)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r, g, _ := setup(t, 2, 4)
			change(r)
			if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
				t.Errorf("findings = %+v, want none", res.Findings)
			}
		})
	}
}

func TestEditingAnchoredCodeIsReported(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	wantOne(t, check(t, r, g, Target{}), Edited, false)
}

func TestInsertingBetweenAnchoredLinesIsReported(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Write("pay.go", with(code, 2, "\t\tmetrics.Inc()", "\t\treturn nil")...)
	wantOne(t, check(t, r, g, Target{}), Edited, false)
}

func TestRemovingAnchoredCodeIsReported(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Write("pay.go", append(append([]string{}, code[:1]...), code[4:]...)...)
	wantOne(t, check(t, r, g, Target{}), Removed, false)
}

func TestDeletingTheFileIsReported(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Remove("pay.go")
	wantOne(t, check(t, r, g, Target{}), Removed, false)
}

func TestChangingOneOfTwoIdenticalLinesIsReported(t *testing.T) {
	// "\treturn nil" (line 9) also appears as line 3. Replacing or removing
	// the anchored one must not pass because the other copy still matches.
	r, g, _ := setup(t, 9, 9)
	r.Write("pay.go", with(code, 8, "\treturn refunds.Start(c)")...)
	res := check(t, r, g, Target{})
	if len(res.Findings) != 1 || res.Findings[0].Effect != Edited {
		t.Fatalf("findings = %+v, want the anchored copy reported as edited", res.Findings)
	}

	r.Write("pay.go", append(append([]string{}, code[:8]...), code[9:]...)...)
	res = check(t, r, g, Target{})
	if len(res.Findings) != 1 || res.Findings[0].Effect != Removed {
		t.Fatalf("findings = %+v, want the anchored copy reported as removed", res.Findings)
	}
}

func TestRemovingAnotherCopyOfAnAnchoredLinePasses(t *testing.T) {
	r, g, _ := setup(t, 9, 9)
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...) // line 3, the other "return nil"
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Errorf("findings = %+v, want none", res.Findings)
	}
}

func TestUpdatingOrDeletingTheRecordAcknowledges(t *testing.T) {
	t.Run("updated", func(t *testing.T) {
		r, g, id := setup(t, 2, 4)
		r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
		f := filepath.Join(r.Dir, ".warum", id+".md")
		data, _ := os.ReadFile(f)
		if err := os.WriteFile(f, append(data, []byte("Still true.\n")...), 0o600); err != nil {
			t.Fatal(err)
		}
		res := check(t, r, g, Target{})
		wantOne(t, res, Edited, true)
		if len(res.Open()) != 0 {
			t.Error("acknowledged finding counted as open")
		}
	})
	t.Run("deleted", func(t *testing.T) {
		r, g, id := setup(t, 2, 4)
		r.Write("pay.go", append(append([]string{}, code[:1]...), code[4:]...)...)
		r.Remove(".warum/" + id + ".md")
		wantOne(t, check(t, r, g, Target{}), Removed, true)
	})
	t.Run("another record changed", func(t *testing.T) {
		r, g, _ := setup(t, 2, 4)
		r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
		r.Write(".warum/otherzzz.md", "unrelated")
		wantOne(t, check(t, r, g, Target{}), Edited, false)
	})
}

func TestStagedTargetIgnoresUnstagedEdits(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	if res := check(t, r, g, Target{Rev: history.Index}); len(res.Findings) != 0 {
		t.Errorf("unstaged edit reported for the index: %+v", res.Findings)
	}
	r.Git("add", "pay.go")
	r.Write("pay.go", code...) // reverted in the work tree, still staged
	wantOne(t, check(t, r, g, Target{Rev: history.Index}), Edited, false)
}

func TestCommitTargetChecksTheCommitsSinceBase(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	ctx := context.Background()
	base := g.Head(ctx)
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	r.Commit("fix: report expired cards")
	r.Write("README.md", "docs")
	head := r.Commit("docs: readme")
	res, err := Check(ctx, g, base, Target{Rev: head})
	if err != nil {
		t.Fatal(err)
	}
	wantOne(t, res, Edited, false)
}

func TestRecordsAddedByTheChangeAreNotChecked(t *testing.T) {
	r := gittest.New(t)
	r.Write("pay.go", code...)
	r.Commit("feat: charge")
	g, _ := history.Open(context.Background(), r.Dir)
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	rec := &knowledge.Record{ID: "newwzzzz", Status: knowledge.StatusConfirmed, Confirmed: time.Now().UTC(),
		Anchors: []knowledge.Anchor{{Path: "pay.go", Start: 3, End: 3, Fingerprint: knowledge.Fingerprint([]string{"\t\treturn ErrExpired"})}},
		Body:    "new"}
	if _, err := (&knowledge.Store{Root: r.Dir, Git: g}).Save(rec); err != nil {
		t.Fatal(err)
	}
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Errorf("findings = %+v, want none", res.Findings)
	}
}

func TestRecordsThatAreSymlinksAtTheBaseAreInvalid(t *testing.T) {
	// A symbolic link whose target is valid record text: git stores the
	// target as the blob, so only the file mode tells it apart.
	r, g, id := setup(t, 2, 4)
	file := ".warum/" + id + ".md"
	blob := r.Git("rev-parse", "HEAD:"+file)
	r.Git("update-index", "--cacheinfo", "120000,"+blob+","+file)
	r.Git("commit", "-q", "-m", "chore: link")
	r.Git("reset", "-q", "--hard")
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	res := check(t, r, g, Target{})
	if len(res.Findings) != 0 || len(res.Invalid) != 1 || res.Invalid[0].File != file {
		t.Errorf("findings = %+v, invalid = %+v; want only the link reported invalid", res.Findings, res.Invalid)
	}
}

func TestAnchorsLostBeforeTheChangeAreCounted(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	r.Remove("pay.go")
	r.Commit("refactor: drop payments")
	r.Write("other.go", "package other")
	res := check(t, r, g, Target{})
	if len(res.Findings) != 0 || res.Unresolved != 1 {
		t.Errorf("findings = %+v, unresolved = %d; want none and 1", res.Findings, res.Unresolved)
	}
}

func TestCheckRejectsAnInvalidBase(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	if _, err := Check(context.Background(), g, "--output=x", Target{Root: r.Dir}); err == nil {
		t.Error("option-like base accepted")
	}
}

func TestSummary(t *testing.T) {
	if got := Summary(&knowledge.Record{Body: "\n## Why\n\n> Keep it.\nmore"}); got != "Why" {
		t.Errorf("Summary = %q", got)
	}
}

func TestEditingTheAnchoredCopyOfARepeatedLineIsReported(t *testing.T) {
	// Line 9 ("\treturn nil") is anchored; line 3 is identical. Lines
	// inserted above both before the base must not make the check follow
	// the other copy.
	r, g, _ := setup(t, 9, 9)
	inserted := make([]string, 20)
	for i := range inserted {
		inserted[i] = "// header"
	}
	r.Write("pay.go", append(inserted, code...)...)
	r.Commit("docs: header")
	moved := append(append([]string{}, inserted...), code...)
	r.Write("pay.go", with(moved, 28, "\treturn refunds.Start(c)")...)
	res := check(t, r, g, Target{})
	if len(res.Findings) != 1 || res.Findings[0].Before.Start != 29 {
		t.Fatalf("findings = %+v, want the edit at line 29 reported", res.Findings)
	}
}

func TestChangesToAFileGitShowsAsBinaryAreReported(t *testing.T) {
	// With "-diff" in .gitattributes git prints no lines for the file.
	r, g, _ := setup(t, 2, 4)
	r.Write(".gitattributes", "pay.go -diff")
	r.Commit("chore: hide pay.go diffs")
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...)
	res := check(t, r, g, Target{})
	if len(res.Findings) != 1 || res.Findings[0].Effect != Edited {
		t.Fatalf("findings = %+v, want one edit", res.Findings)
	}
	r.Write("pay.go", code...)
	r.Write("other.txt", "x")
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Errorf("unchanged -diff file reported: %+v", res.Findings)
	}
}

func TestRewrappingAnchoredCodePasses(t *testing.T) {
	r, g, _ := setup(t, 5, 5)
	r.Write("pay.go", with(code, 4, "\treturn gateway.Charge(", "\t\tc,", "\t)")...)
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Errorf("findings = %+v, want none for a re-wrapped line", res.Findings)
	}
	r.Write("pay.go", with(code, 4, "\treturn gateway.Charge(", "\t\tc, true,", "\t)")...)
	if res := check(t, r, g, Target{}); len(res.Findings) != 1 {
		t.Errorf("findings = %+v, want the changed call reported", res.Findings)
	}
}

func TestReplacingAnchoredCodeWithASymlinkIsReported(t *testing.T) {
	// A link's blob is its target text, which could repeat the old code.
	r, g, _ := setup(t, 5, 5)
	linkText := strings.Join(code, "\n") + "\n"
	r.Write("linktarget.tmp", linkText[:len(linkText)-1])
	link := r.Git("hash-object", "-w", "linktarget.tmp")
	r.Remove("linktarget.tmp")
	r.Git("update-index", "--cacheinfo", "120000,"+link+",pay.go")
	res := check(t, r, g, Target{Rev: history.Index})
	if len(res.Findings) != 1 || res.Findings[0].Effect != Removed {
		t.Fatalf("findings = %+v, want the code reported removed", res.Findings)
	}
}

// dropCommit removes the anchor commit from a record, as if it had been
// squash-merged away.
func dropCommit(t *testing.T, r *gittest.Repo, id string) {
	t.Helper()
	f := filepath.Join(r.Dir, ".warum", id+".md")
	data, _ := os.ReadFile(f)
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "commit:") {
			out = append(out, l)
		}
	}
	if err := os.WriteFile(f, []byte(strings.Join(out, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWithoutHistoryTheRecordedPlaceIsStillCertain(t *testing.T) {
	r, g, id := setup(t, 9, 9)
	dropCommit(t, r, id)
	r.Commit("chore: record without commit")
	r.Write("pay.go", with(code, 2, "\t\treturn ErrExpired")...) // the other copy
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Errorf("findings = %+v, want none", res.Findings)
	}
}

func TestWithoutHistoryAnEditToAnyCopyIsChecked(t *testing.T) {
	// The anchor's commit is unknown (squash-merged away), and lines were
	// inserted above, so the base location is found by content only and
	// may be the wrong copy of "\treturn nil".
	r, g, id := setup(t, 9, 9)
	dropCommit(t, r, id)
	inserted := []string{"// a", "// b", "// c", "// d", "// e"}
	r.Write("pay.go", append(inserted, code...)...)
	r.Commit("docs: header, record without commit")
	moved := append(append([]string{}, inserted...), code...)
	r.Write("pay.go", with(moved, 13, "\treturn refunds.Start(c)")...) // the anchored copy, now line 14
	if res := check(t, r, g, Target{}); len(res.Findings) != 1 {
		t.Errorf("findings = %+v, want the edit reported", res.Findings)
	}
}

func TestChangingTheInsideOfAnAnchoredStringIsReported(t *testing.T) {
	r, g, _ := setup(t, 2, 4)
	// Give the anchored code a string, recorded as it reads then.
	withMsg := with(code, 2, "\t\treturn errors.New(\"card expired\")")
	r.Write("pay.go", withMsg...)
	r.Write(".warum/keepzzzz.md", strings.Replace(readFile(t, r, ".warum/keepzzzz.md"),
		"fingerprint: "+knowledge.Fingerprint(code[1:4]), "fingerprint: "+knowledge.Fingerprint(withMsg[1:4]), 1))
	r.Commit("feat: say why")

	r.Write("pay.go", with(withMsg, 2, "\t\treturn  errors.New( \"card expired\" );")...)
	if res := check(t, r, g, Target{}); len(res.Findings) != 0 {
		t.Fatalf("reformatting around the string was reported: %+v", res.Findings)
	}
	r.Write("pay.go", with(withMsg, 2, "\t\treturn errors.New(\"card  expired\")")...)
	wantOne(t, check(t, r, g, Target{}), Edited, false)
	r.Write("pay.go", with(withMsg, 2, "\t\treturn errors.New(\"cardexpired\")")...)
	wantOne(t, check(t, r, g, Target{}), Edited, false)
}

func readFile(t *testing.T, r *gittest.Repo, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
