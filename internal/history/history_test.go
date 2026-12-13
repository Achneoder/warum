package history

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

func TestParsePorcelainReadsHeadersAndContent(t *testing.T) {
	out := strings.Join([]string{
		"0123456789012345678901234567890123456789 7 12 1",
		"author Ada Lovelace",
		"author-mail <ada@example.com>",
		"author-time 1700000000",
		"author-tz +0000",
		"summary fix: round per line item",
		"previous 1111111111111111111111111111111111111111 old/name.go",
		`filename "src/we\tird.go"`,
		"\t\ttotal := round(x)",
		"",
	}, "\n")
	lines, err := parsePorcelain([]byte(out))
	if err != nil || len(lines) != 1 {
		t.Fatal(lines, err)
	}
	b := lines[0]
	if b.Commit != "0123456789012345678901234567890123456789" || b.Line != 7 {
		t.Errorf("commit/line = %s/%d", b.Commit, b.Line)
	}
	if b.Author != "Ada Lovelace" || b.AuthorEmail != "ada@example.com" || b.AuthorTime.Unix() != 1700000000 {
		t.Errorf("author = %q <%s> %v", b.Author, b.AuthorEmail, b.AuthorTime)
	}
	if b.Path != "src/we\tird.go" {
		t.Errorf("quoted path not unquoted: %q", b.Path)
	}
	if b.Content != "\ttotal := round(x)" {
		t.Errorf("content = %q (leading tab of the line itself must survive)", b.Content)
	}
	if b.Uncommitted() {
		t.Error("unexpectedly uncommitted")
	}
}

func TestParsePorcelainRejectsTruncatedOutput(t *testing.T) {
	for _, out := range []string{"", "garbage", "0123 1 1 1\nauthor x\n"} {
		if _, err := parsePorcelain([]byte(out)); err == nil {
			t.Errorf("accepted %q", out)
		}
	}
}

func TestParseDiffTracksHunksAndRenames(t *testing.T) {
	out := strings.Join([]string{
		"diff --git a/old.go b/new.go",
		"similarity index 90%",
		"rename from old.go",
		"rename to new.go",
		"--- a/old.go",
		"+++ b/new.go",
		"@@ -3,2 +3 @@ func x() {",
		"--- removed line that starts with two dashes",
		"-+++ removed line that looks like a header",
		"+added",
		`\ No newline at end of file`,
		"diff --git a/added.go b/added.go",
		"new file mode 100644",
		"--- /dev/null",
		"+++ b/added.go",
		"@@ -0,0 +1 @@",
		"+package added",
	}, "\n")
	files, err := parseDiff([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files", len(files))
	}
	f := files[0]
	if f.OldPath != "old.go" || f.NewPath != "new.go" || len(f.Hunks) != 1 {
		t.Fatalf("rename parsed as %+v", f)
	}
	h := f.Hunks[0]
	if h.OldStart != 3 || h.OldLines != 2 || h.NewStart != 3 || h.NewLines != 1 {
		t.Errorf("hunk header parsed as %+v", h)
	}
	if len(h.Removed) != 2 || h.Removed[0] != "-- removed line that starts with two dashes" || h.Removed[1] != "+++ removed line that looks like a header" {
		t.Errorf("removed lines that look like file headers were misread: %q", h.Removed)
	}
	if len(h.Added) != 1 || h.Added[0] != "added" {
		t.Errorf("added = %q", h.Added)
	}
	if files[1].OldPath != "" || files[1].NewPath != "added.go" {
		t.Errorf("new file parsed as %+v", files[1])
	}
}

func diffOf(path string, hunks ...Hunk) FileDiff {
	return FileDiff{OldPath: path, NewPath: path, Hunks: hunks}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		diffs  []FileDiff
		path   string
		line   int
		want   bool
		reason string
		old    string
		oldLn  int
	}{
		{
			name: "quote and semicolon changes are cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 10, OldLines: 1, NewStart: 10, NewLines: 1,
				Removed: []string{`const x = "rounded"`}, Added: []string{`const x = 'rounded';`}})},
			path: "a.ts", line: 10, want: true, reason: "reformatted", old: "a.ts", oldLn: 10,
		},
		{
			name: "a line joined from two lines is cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 4, OldLines: 2, NewStart: 4, NewLines: 1,
				Removed: []string{"total = items.reduce(", "  (s, i) => s + round(i), 0)"},
				Added:   []string{"total = items.reduce((s, i) => s + round(i), 0)"}})},
			path: "a.ts", line: 4, want: true, reason: "re-wrapped", old: "a.ts", oldLn: 4,
		},
		{
			name: "a line split from a longer one is cosmetic and maps to its source line",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 7, OldLines: 2, NewStart: 7, NewLines: 2,
				Removed: []string{"// unrelated", "total = items.reduce((s, i) => s + round(i), 0)"},
				Added:   []string{"total = items.reduce(", "  (s, i) => s + round(i), 0)"}})},
			path: "a.ts", line: 8, want: true, reason: "re-wrapped", old: "a.ts", oldLn: 8,
		},
		{
			name: "dropping a word that leaves a substring of the old line is not cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 9, OldLines: 1, NewStart: 9, NewLines: 1,
				Removed: []string{"    await this.sendResetEmail(email);"},
				Added:   []string{"    this.sendResetEmail(email);"}})},
			path: "a.ts", line: 9, want: false,
		},
		{
			name: "arguments wrapped one per line with trailing commas are cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 3, OldLines: 4, NewStart: 3, NewLines: 1,
				Removed: []string{"sendInvite(", "  account,", "  gameNight,", ");"},
				Added:   []string{"sendInvite(account, gameNight);"}})},
			path: "a.ts", line: 3, want: true, reason: "re-wrapped", old: "a.ts", oldLn: 3,
		},
		{
			name: "a rewrap is found next to a real change in the same hunk",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 20, OldLines: 3, NewStart: 20, NewLines: 2,
				Removed: []string{"const limit = 10;", "total = items.reduce(", "  (s, i) => s + round(i), 0)"},
				Added:   []string{"const limit = 20;", "total = items.reduce((s, i) => s + round(i), 0)"}})},
			path: "a.ts", line: 21, want: true, reason: "re-wrapped", old: "a.ts", oldLn: 21,
		},
		{
			name: "an edited line is not cosmetic because it resembles a line elsewhere",
			diffs: []FileDiff{
				diffOf("a.ts", Hunk{OldStart: 5, OldLines: 1, NewStart: 5, NewLines: 1,
					Removed: []string{"    return this.repo.findOne({ id })"},
					Added:   []string{"    void this.sendResetEmail(email);"}}),
				diffOf("b.ts", Hunk{OldStart: 30, OldLines: 1, NewStart: 29, NewLines: 0,
					Removed: []string{"    void this.sendResetEmail(dto.email);"}}),
			},
			path: "a.ts", line: 5, want: false,
		},
		{
			name: "a meaning change that looks similar is not cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 3, OldLines: 1, NewStart: 3, NewLines: 1,
				Removed: []string{"total = items.reduce((s, i) => s + round(i), 0)"},
				Added:   []string{"total = items.reduce((s, i) => s + floor(i), 0)"}})},
			path: "a.ts", line: 3, want: false,
		},
		{
			name: "a line moved to another file is cosmetic",
			diffs: []FileDiff{
				{OldPath: "old.ts", NewPath: "old.ts", Hunks: []Hunk{{OldStart: 20, OldLines: 1, NewStart: 19, NewLines: 0,
					Removed: []string{"    void this.sendResetEmail(email);"}}}},
				{OldPath: "", NewPath: "new.ts", Hunks: []Hunk{{OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 1,
					Added: []string{"void this.sendResetEmail(email);"}}}},
			},
			path: "new.ts", line: 1, want: true, reason: "moved", old: "old.ts", oldLn: 20,
		},
		{
			name: "a moved line adapted to its new place is cosmetic",
			diffs: []FileDiff{
				{OldPath: "auth.controller.ts", NewPath: "auth.controller.ts", Hunks: []Hunk{{OldStart: 88, OldLines: 1, NewStart: 87, NewLines: 0,
					Removed: []string{"    void this.sendResetEmail(dto.email);"}}}},
				{OldPath: "", NewPath: "password-reset.service.ts", Hunks: []Hunk{{NewStart: 31, NewLines: 1,
					Added: []string{"    void this.sendResetEmail(email);"}}}},
			},
			path: "password-reset.service.ts", line: 31, want: true, reason: "moved and adapted", old: "auth.controller.ts", oldLn: 88,
		},
		{
			name: "a line removed in several places is not followed to an arbitrary one",
			diffs: []FileDiff{
				diffOf("a.ts", Hunk{OldStart: 4, OldLines: 1, NewStart: 3, NewLines: 0, Removed: []string{"    accountId: string,"}}),
				diffOf("b.ts", Hunk{OldStart: 9, OldLines: 1, NewStart: 8, NewLines: 0, Removed: []string{"  accountId: string,"}}),
				diffOf("c.ts", Hunk{NewStart: 2, NewLines: 1, Added: []string{"  accountId: string,"}}),
			},
			path: "c.ts", line: 2, want: false,
		},
		{
			name: "an adapted line resembling several removed lines equally is not followed",
			diffs: []FileDiff{
				diffOf("a.ts", Hunk{OldStart: 4, OldLines: 1, NewStart: 3, NewLines: 0, Removed: []string{"    void this.sendResetEmail(dto.email);"}}),
				diffOf("b.ts", Hunk{OldStart: 9, OldLines: 1, NewStart: 8, NewLines: 0, Removed: []string{"    void this.sendResetEmail(req.email);"}}),
				diffOf("c.ts", Hunk{NewStart: 2, NewLines: 1, Added: []string{"    void this.sendResetEmail(email);"}}),
			},
			path: "c.ts", line: 2, want: false,
		},
		{
			name: "short lines are never matched elsewhere",
			diffs: []FileDiff{
				diffOf("a.ts", Hunk{OldStart: 5, OldLines: 1, NewStart: 5, NewLines: 0, Removed: []string{"  return x"}}),
				diffOf("b.ts", Hunk{NewStart: 2, NewLines: 1, Added: []string{"return x"}}),
			},
			path: "b.ts", line: 2, want: false,
		},
		{
			name: "brace-only lines are not comparable",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1,
				Removed: []string{"}"}, Added: []string{"  }"}})},
			path: "a.ts", line: 1, want: false,
		},
		{
			name: "a genuinely new line is not cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 2, OldLines: 0, NewStart: 3, NewLines: 1,
				Added: []string{"if (!account) return;"}})},
			path: "a.ts", line: 3, want: false,
		},
		{
			name:  "a line outside the commit's changes is not cosmetic",
			diffs: []FileDiff{diffOf("a.ts", Hunk{OldStart: 2, OldLines: 1, NewStart: 2, NewLines: 1, Removed: []string{"x"}, Added: []string{"y"}})},
			path:  "a.ts", line: 50, want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Classify(tt.diffs, tt.path, tt.line)
			if v.Cosmetic != tt.want {
				t.Fatalf("Cosmetic = %v, want %v (%+v)", v.Cosmetic, tt.want, v)
			}
			if !tt.want {
				return
			}
			if v.Reason != tt.reason || v.OldPath != tt.old || v.OldLine != tt.oldLn {
				t.Errorf("got %s from %s:%d, want %s from %s:%d", v.Reason, v.OldPath, v.OldLine, tt.reason, tt.old, tt.oldLn)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	same := [][2]string{
		{`  foo("a", b);`, `foo('a', b)`},
		{"call(a, b,)", "call(a, b)"},
		{"[1, 2, 3,]", "[1,2,3]"},
		{"key: value,", "key: value"},
		{`  foo("a b", c);`, `foo('a b',c)`},
		{"//  don't   stop", "// don't stop"},
		{"call(\"x, y\",\n)", `call("x, y")`},
	}
	for _, p := range same {
		if Normalize(p[0]) != Normalize(p[1]) {
			t.Errorf("%q and %q should normalise equally: %q vs %q", p[0], p[1], Normalize(p[0]), Normalize(p[1]))
		}
	}
	different := [][2]string{
		{`msg = "hello, world"`, `msg = "hello world"`},
		{"for (;;) {", "for () {"},
		{"f(a, b)", "f(ab)"},
		// A template literal interpolates; a Go raw string keeps \n as two
		// characters where a quoted string has a line break.
		{"x = `${a}`", `x = "${a}"`},
		{"s := `a\\nb`", `s := "a\nb"`},
		// Formatters never touch the inside of a string.
		{`return "a b"`, `return "ab"`},
		{`return 'a  b'`, `return 'a b'`},
		{"x = `a  b`", "x = `a b`"},
		{`f("a,)")`, `f("a)")`},
		{`s = "say \"hi there\""`, `s = "say \"hithere\""`},
	}
	for _, p := range different {
		if Normalize(p[0]) == Normalize(p[1]) {
			t.Errorf("%q and %q differ in meaning but normalise to %q", p[0], p[1], Normalize(p[0]))
		}
	}
}

func TestSimilarity(t *testing.T) {
	if s := similarity("abc", "abc"); s != 1 {
		t.Errorf("identical = %v", s)
	}
	if s := similarity("kitten", "sitting"); s > 0.6 {
		t.Errorf("kitten/sitting = %v", s)
	}
	if s := similarity("short", strings.Repeat("long", 20)); s != 0 {
		t.Errorf("very different lengths should short-circuit, got %v", s)
	}
}

func TestResolveCommitRejectsOptionInjection(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a")
	r.Commit("init")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"--output=/tmp/pwned", "-p", "", "nonexistent"} {
		if _, err := g.ResolveCommit(context.Background(), rev); err == nil {
			t.Errorf("revision %q accepted", rev)
		}
	}
	if sha, err := g.ResolveCommit(context.Background(), "HEAD"); err != nil || !IsSHA(sha) {
		t.Errorf("HEAD resolved to %q, %v", sha, err)
	}
}

func TestBlameRejectsNonSHARevisions(t *testing.T) {
	g := &Git{Root: t.TempDir()}
	if _, err := g.Blame(context.Background(), "a.txt", 1, BlameOptions{Rev: "--since=1"}); err == nil {
		t.Error("blame accepted an option as revision")
	}
	if _, err := g.Diff(context.Background(), "HEAD", "--output=x"); err == nil {
		t.Error("diff accepted an option as revision")
	}
	if _, err := g.Commit(context.Background(), "--format=%H"); err == nil {
		t.Error("show accepted an option as commit")
	}
}

func TestBlameTreatsDashedFileNamesAsPaths(t *testing.T) {
	r := gittest.New(t)
	r.Write("--version", "not an option")
	sha := r.Commit("add oddly named file")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.Blame(context.Background(), "--version", 1, BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if b.Commit != sha || b.Content != "not an option" {
		t.Errorf("blame = %+v", b)
	}
}

func TestOpenOutsideRepository(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	_, err := Open(context.Background(), dir)
	if !errors.Is(err, ErrNotARepository) {
		t.Errorf("err = %v", err)
	}
}

func TestStripTrailers(t *testing.T) {
	cases := map[string]string{
		"Body.\n\nCo-Authored-By: A <a@x>\nSigned-off-by: B <b@x>":      "Body.",
		"Body.\n\nNot: a trailer paragraph\nbecause this line is prose": "Body.\n\nNot: a trailer paragraph\nbecause this line is prose",
		"Fixes: #12": "Fixes: #12", // could be prose; keep it
		// A final "Word: text" sentence is often the reason itself.
		"Round per line.\n\nNote: do not change without asking finance.": "Round per line.\n\nNote: do not change without asking finance.",
		"Why.\n\nChange-Id: I12ab\nReviewed-on: https://x/1":             "Why.",
		"":                                  "",
		"First.\n\nSecond paragraph stays.": "First.\n\nSecond paragraph stays.",
	}
	for in, want := range cases {
		if got := StripTrailers(in); got != want {
			t.Errorf("StripTrailers(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiffIsExactWhateverTheUsersDiffConfig(t *testing.T) {
	// diff.interHunkContext makes git merge nearby hunks and show context
	// lines between them even with -U0; positions and the following files
	// must still be read correctly.
	r := gittest.New(t)
	r.Write("x.txt", "a", "b", "c", "d", "e")
	r.Write("y.txt", "one")
	from := r.Commit("first")
	r.Write("x.txt", "A", "b", "c", "D", "e")
	r.Write("y.txt", "two")
	to := r.Commit("second")
	r.Git("config", "diff.interHunkContext", "5")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := g.Diff(context.Background(), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[1].NewPath != "y.txt" || len(files[1].Hunks) != 1 || files[1].Hunks[0].Added[0] != "two" {
		t.Fatalf("files = %+v", files)
	}
	x := files[0].Hunks
	if len(x) != 2 || x[1].OldStart != 4 || x[1].Removed[0] != "d" || x[1].Added[0] != "D" {
		t.Errorf("x.txt hunks = %+v", x)
	}
}

func TestParseDiffSkipsContextLinesInsideHunks(t *testing.T) {
	out := strings.Join([]string{
		"diff --git a/x b/x",
		"--- a/x",
		"+++ b/x",
		"@@ -1,3 +1,3 @@",
		"-a",
		"+A",
		" b",
		"-c",
		"+C",
		"diff --git a/y b/y",
		"--- a/y",
		"+++ b/y",
		"@@ -1 +1 @@",
		"-one",
		"+two",
	}, "\n")
	files, err := parseDiff([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[1].OldPath != "y" || len(files[1].Hunks) != 1 {
		t.Fatalf("files = %+v", files)
	}
	if h := files[0].Hunks[0]; len(h.Removed) != 2 || len(h.Added) != 2 {
		t.Errorf("hunk = %+v", h)
	}
}

func TestRemoteURLAppliesInsteadOf(t *testing.T) {
	r := gittest.New(t)
	r.Git("remote", "add", "origin", "gh:acme/shop")
	r.Git("config", "url.https://github.com/.insteadOf", "gh:")
	g, _ := Open(context.Background(), r.Dir)
	if got, err := g.RemoteURL(context.Background(), "origin"); err != nil || got != "https://github.com/acme/shop" {
		t.Errorf("RemoteURL = %q, %v", got, err)
	}
	if _, err := g.RemoteURL(context.Background(), "upstream"); err == nil {
		t.Error("missing remote accepted")
	}
}

func TestParseDiffKeepsThePathsOfBinaryChanges(t *testing.T) {
	// Files marked -diff in .gitattributes, or containing NUL bytes, get no
	// hunks; their paths must still be known so callers can be cautious.
	out := strings.Join([]string{
		"diff --git a/del.txt b/del.txt",
		"deleted file mode 100644",
		"index 587be6b..0000000",
		"Binary files a/del.txt and /dev/null differ",
		"diff --git a/gen.txt b/gen.txt",
		"index 422c2b7..55dce13 100644",
		"Binary files a/gen.txt and b/gen.txt differ",
		"diff --git \"a/sp ace.bin\" \"b/sp ace.bin\"",
		"Binary files \"a/sp ace.bin\" and \"b/sp ace.bin\" differ",
	}, "\n")
	files, err := parseDiff([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []FileDiff{
		{OldPath: "del.txt", NewPath: "", Binary: true},
		{OldPath: "gen.txt", NewPath: "gen.txt", Binary: true},
		{OldPath: "sp ace.bin", NewPath: "sp ace.bin", Binary: true},
	}
	if len(files) != len(want) {
		t.Fatalf("files = %+v", files)
	}
	for i, w := range want {
		if f := files[i]; f.OldPath != w.OldPath || f.NewPath != w.NewPath || f.Binary != w.Binary {
			t.Errorf("file %d = %+v, want %+v", i, f, w)
		}
	}
}

func TestDiffKeepsPathsWithSpaces(t *testing.T) {
	// git ends an unquoted ---/+++ path that contains a space with a tab;
	// it is not part of the name.
	r := gittest.New(t)
	r.Write("file with spaces.ts", "a")
	from := r.Commit("first")
	r.Write("file with spaces.ts", "b")
	to := r.Commit("second")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := g.Diff(context.Background(), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].OldPath != "file with spaces.ts" || files[0].NewPath != "file with spaces.ts" {
		t.Errorf("files = %#v", files)
	}
}

func TestClassifyListsEveryLineAJoinedLineDrawsOn(t *testing.T) {
	diffs := []FileDiff{diffOf("a.ts", Hunk{OldStart: 4, OldLines: 4, NewStart: 4, NewLines: 1,
		Removed: []string{"if (", "  account.isBanned ||", "  account.isDeleted", ") {"},
		Added:   []string{"if (account.isBanned || account.isDeleted) {"}})}
	v := Classify(diffs, "a.ts", 4)
	if !v.Cosmetic || v.OldLine != 4 || !slices.Equal(v.Joined, []int{4, 5, 6}) {
		t.Errorf("verdict = %+v", v)
	}
}

func TestBlameRangeAttributesEveryLine(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "one", "two", "three")
	first := r.Commit("first")
	r.Write("a.txt", "one", "TWO", "three")
	second := r.Commit("second")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := g.BlameRange(context.Background(), "a.txt", 1, 3, BlameOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 || lines[0].Commit != first || lines[1].Commit != second || lines[2].Commit != first ||
		lines[2].Content != "three" || lines[2].Line != 3 || lines[2].Summary != "first" {
		t.Errorf("lines = %+v", lines)
	}
}

func TestSameChangeRecognisesACommitCopiedOntoAnotherBranch(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "one", "two")
	r.Commit("base")
	r.Git("checkout", "-q", "-b", "release")
	r.Write("b.txt", "release only")
	r.Commit("release prep")
	r.Git("checkout", "-q", "main")
	r.Write("a.txt", "one", "TWO")
	fix := r.Commit("fix: shout (#7)")
	r.Write("a.txt", "ONE", "TWO")
	other := r.Commit("fix: shout more")
	r.Git("checkout", "-q", "release")
	r.Git("cherry-pick", fix)
	copied := r.Git("rev-parse", "HEAD")
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if copied == fix || !g.SameChange(ctx, fix, copied) {
		t.Error("a cherry-picked commit is not the same change")
	}
	if g.SameChange(ctx, fix, other) || g.SameChange(ctx, fix, "0123456789abcdef0123456789abcdef01234567") || g.SameChange(ctx, fix, "HEAD") ||
		g.SameChange(ctx, "0123456789abcdef0123456789abcdef01234567", "1123456789abcdef0123456789abcdef01234567") {
		t.Error("different, unknown or unnamed commits are the same change")
	}
}

func TestLogListsTheFirstParentLineNewestFirst(t *testing.T) {
	r := gittest.New(t)
	g, err := Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := g.Log(context.Background(), 10, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty repository: %v, %v", got, err)
	}
	r.Write("a.go", "package a")
	r.Commit("feat: a")
	r.Git("checkout", "-q", "-b", "topic")
	r.Write("b.go", "package b")
	r.Commit("feat: b on a branch")
	r.Git("checkout", "-q", "-")
	r.Git("merge", "-q", "--no-ff", "-m", "Merge pull request #7 from acme/topic\n\nAdd b", "topic")
	r.Write("-c.go", "package c")
	r.Commit("fix: c (#8)\n\nWith a body.\nOf two lines.")

	got, err := g.Log(context.Background(), 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, c := range got {
		subjects = append(subjects, c.Subject)
	}
	if strings.Join(subjects, " | ") != "fix: c (#8) | Merge pull request #7 from acme/topic | feat: a" {
		t.Errorf("subjects = %q", subjects)
	}
	if got[0].Body != "With a body.\nOf two lines." || got[1].Body != "Add b" || !IsSHA(got[0].SHA) {
		t.Errorf("commits = %+v", got[:2])
	}
	if got, _ := g.Log(context.Background(), 1, nil); len(got) != 1 {
		t.Errorf("max 1: %d commits", len(got))
	}
	got, err = g.Log(context.Background(), 10, []string{"-c.go"})
	if err != nil || len(got) != 1 || got[0].Subject != "fix: c (#8)" {
		t.Errorf("for -c.go: %+v, %v", got, err)
	}
}
