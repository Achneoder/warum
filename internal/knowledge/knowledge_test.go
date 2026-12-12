package knowledge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
)

func sample() *Record {
	return &Record{
		ID:        "abcdefgh",
		Status:    StatusConfirmed,
		Confirmed: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		Anchors: []Anchor{{
			Path: "src/odd: name #1.ts", Start: 3, End: 5,
			Fingerprint: "0123456789abcdef", Commit: strings.Repeat("a", 40),
		}},
		Sources: []string{"https://github.com/acme/shop/pull/412", "commit with: colon"},
		Body:    "Rounded per line item because the tax authority does.\n\n- see #398",
	}
}

func TestFormatAndParseRoundTrip(t *testing.T) {
	want := sample()
	got, err := Parse(Format(want))
	if err != nil {
		t.Fatalf("%v\n%s", err, Format(want))
	}
	if got.ID != want.ID || !got.Confirmed.Equal(want.Confirmed) || got.Body != want.Body {
		t.Errorf("got %+v", got)
	}
	if len(got.Anchors) != 1 || got.Anchors[0] != want.Anchors[0] {
		t.Errorf("anchors = %+v", got.Anchors)
	}
	if strings.Join(got.Sources, "|") != strings.Join(want.Sources, "|") {
		t.Errorf("sources = %q", got.Sources)
	}
}

func TestParseAcceptsHandEditedYAML(t *testing.T) {
	text := "---\r\n# a comment\r\nid: abcdefgh\r\nstatus: confirmed\r\nanchors:\r\n  - path: 'a.go'\r\n    lines: 7\r\n    fingerprint: 0123456789abcdef # trailing comment\r\nextra: ignored\r\n---\r\nBecause.\r\n"
	r, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if r.Anchors[0].Path != "a.go" || r.Anchors[0].Start != 7 || r.Anchors[0].End != 7 || r.Body != "Because." {
		t.Errorf("parsed %+v", r)
	}
}

func TestParseRejectsMalformedRecords(t *testing.T) {
	valid := string(Format(sample()))
	cases := map[string]string{
		"no front matter":     "id: abcdefgh\n",
		"unterminated":        "---\nid: abcdefgh\n",
		"bad id":              strings.Replace(valid, "id: abcdefgh", "id: ../../x", 1),
		"unknown status":      strings.Replace(valid, "status: confirmed", "status: derived", 1),
		"empty body":          valid[:strings.LastIndex(valid, "---")+4],
		"bad lines":           strings.Replace(valid, "lines: 3-5", "lines: 5-3", 1),
		"huge range":          strings.Replace(valid, "lines: 3-5", "lines: 1-100000", 1),
		"bad fingerprint":     strings.Replace(valid, "0123456789abcdef", "zz", 1),
		"bad commit":          strings.Replace(valid, strings.Repeat("a", 40), "HEAD", 1),
		"unexpected nesting":  strings.Replace(valid, "sources:", "sources:\n    nested: x", 1),
		"bad quoting":         strings.Replace(valid, "id: abcdefgh", `id: "abcdefgh`, 1),
		"list given a scalar": strings.Replace(valid, "sources:", "sources: x", 1),
	}
	for name, text := range cases {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseRejectsAnchorsOutsideTheRepository(t *testing.T) {
	for _, p := range []string{"../../etc/passwd", "/etc/passwd", "a/../../b", `C:\Windows\win.ini`, "C:/x", "a\\..\\b", ".", "./a.go", ".git/config", "sub/.git/HEAD", ".GIT/config", ".git"} {
		r := sample()
		r.Anchors[0].Path = p
		if _, err := Parse(Format(r)); err == nil {
			t.Errorf("anchor path %q accepted", p)
		}
	}
}

func TestFingerprintIgnoresFormattingButNotMeaning(t *testing.T) {
	a := Fingerprint([]string{`  return round(x, "line");`, "}"})
	if b := Fingerprint([]string{`return round(x, 'line')`, "  }"}); a != b {
		t.Error("reformatting changed the fingerprint")
	}
	if c := Fingerprint([]string{`return floor(x, 'line')`, "}"}); a == c {
		t.Error("a meaning change kept the fingerprint")
	}
	if d := Fingerprint([]string{`return round(x, "line");`}); a == d {
		t.Error("fewer lines kept the fingerprint")
	}
}

func TestMapLine(t *testing.T) {
	hunks := []history.Hunk{
		{OldStart: 2, OldLines: 0, NewStart: 3, NewLines: 2},  // insert 2 after old line 2
		{OldStart: 5, OldLines: 1, NewStart: 7, NewLines: 1},  // replace old line 5
		{OldStart: 8, OldLines: 2, NewStart: 10, NewLines: 0}, // delete old 8-9
	}
	cases := map[int]int{1: 1, 2: 2, 3: 5, 4: 6, 5: 7, 6: 8, 7: 9, 10: 10}
	for old, want := range cases {
		if got, ok := mapLine(hunks, old); !ok || got != want {
			t.Errorf("line %d → %d, %v; want %d", old, got, ok, want)
		}
	}
	for _, old := range []int{8, 9} {
		if _, ok := mapLine(hunks, old); ok {
			t.Errorf("line %d was deleted but mapped", old)
		}
	}
}

// anchorFixture commits a file and anchors a record to its middle lines.
func anchorFixture(t *testing.T) (*gittest.Repo, *Store, Anchor) {
	t.Helper()
	r := gittest.New(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce((s, i) => s + round(i, "line"), 0);`,
		"}")
	commit := r.Commit("billing")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{Root: r.Dir, Git: g}
	lines, ok := s.Lines("src/billing.ts")
	if !ok {
		t.Fatal("cannot read fixture")
	}
	return r, s, Anchor{Path: "src/billing.ts", Start: 2, End: 3, Fingerprint: Fingerprint(lines[1:3]), Commit: commit}
}

func resolve(t *testing.T, s *Store, a Anchor) Location {
	t.Helper()
	return Resolve(context.Background(), a, s)
}

func TestAnchorStaysWithUnchangedCode(t *testing.T) {
	_, s, a := anchorFixture(t)
	if l := resolve(t, s, a); l.State != Current || l.Path != a.Path || l.Start != 2 || l.End != 3 {
		t.Errorf("location = %+v", l)
	}
}

func TestAnchorFollowsLinesShiftedByEditsAbove(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Write("src/billing.ts",
		"import { round } from './round';",
		"",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce((s, i) => s + round(i, "line"), 0);`,
		"}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 4 || l.End != 5 {
		t.Errorf("location = %+v", l)
	}
}

func TestAnchorSurvivesReformatting(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		`    // round per line, like the tax authority`,
		`    return items.reduce((s, i) => s + round(i, 'line'), 0)`,
		"}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 2 {
		t.Errorf("location = %+v", l)
	}
}

func TestAnchorFollowsARenamedFile(t *testing.T) {
	r, s, a := anchorFixture(t)
	if err := os.MkdirAll(filepath.Join(r.Dir, "src", "invoice"), 0o750); err != nil {
		t.Fatal(err)
	}
	r.Git("mv", "src/billing.ts", "src/invoice/totals.ts")
	r.Commit("move billing")
	if l := resolve(t, s, a); l.State != Current || l.Path != "src/invoice/totals.ts" || l.Start != 2 {
		t.Errorf("location = %+v", l)
	}
}

func TestAnchorReportsEditedCodeAsChanged(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce((s, i) => s + floor(i), 0);`,
		"}")
	if l := resolve(t, s, a); l.State != Changed || !l.Contains("src/billing.ts", 2) {
		t.Errorf("location = %+v; edited code must be flagged, not silently matched", l)
	}
}

func TestAnchorReportsARewrittenSingleLineAsChanged(t *testing.T) {
	r, s, a := anchorFixture(t)
	a.Start, a.End = 3, 3
	lines, _ := s.Lines(a.Path)
	a.Fingerprint = Fingerprint(lines[2:3])
	r.Write("src/billing.ts",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return sum(items);`,
		"}")
	if l := resolve(t, s, a); l.State != Changed || l.Start != 3 || l.End != 3 {
		t.Errorf("location = %+v", l)
	}
}

func TestAnchorReportsDeletedCodeAsLost(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Remove("src/billing.ts")
	if l := resolve(t, s, a); l.State != Lost {
		t.Errorf("location = %+v", l)
	}
	// Rewritten rather than deleted: the code there changed, so the
	// reason needs checking rather than being dropped silently.
	r.Write("src/billing.ts", "export const nothing = 1;")
	if l := resolve(t, s, a); l.State != Changed {
		t.Errorf("rewritten file: location = %+v", l)
	}
}

func TestAnchorWithoutCommitIsFoundByContent(t *testing.T) {
	r, s, a := anchorFixture(t)
	a.Commit = ""
	r.Write("src/billing.ts",
		"// moved down",
		"",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce((s, i) => s + round(i, "line"), 0);`,
		"}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 4 {
		t.Errorf("location = %+v", l)
	}
}

func TestStoreSavesAndLoadsRecords(t *testing.T) {
	r, s, a := anchorFixture(t)
	rec := &Record{ID: NewID(), Status: StatusConfirmed, Anchors: []Anchor{a}, Body: "Because."}
	file, err := s.Save(rec)
	if err != nil {
		t.Fatal(err)
	}
	if file != ".warum/"+rec.ID+".md" {
		t.Errorf("file = %s", file)
	}
	if _, err := s.Save(rec); err == nil {
		t.Error("an existing record was overwritten")
	}
	r.Write(".warum/README.md", "# not a record")
	got, invalid, err := s.Load()
	if err != nil || len(invalid) != 0 || len(got) != 1 || got[0].ID != rec.ID {
		t.Errorf("load = %v, %v, %v", got, invalid, err)
	}
	matches := At(ResolveAll(context.Background(), got, s), "src/billing.ts", 3)
	if len(matches) != 1 {
		t.Errorf("matches = %+v", matches)
	}
	if m := At(ResolveAll(context.Background(), got, s), "src/billing.ts", 4); len(m) != 0 {
		t.Errorf("line outside the anchor matched: %+v", m)
	}
}

func TestStoreReportsInvalidRecordsInsteadOfTrustingThem(t *testing.T) {
	r, s, a := anchorFixture(t)
	good := &Record{ID: "goodgood", Status: StatusConfirmed, Anchors: []Anchor{a}, Body: "ok"}
	if _, err := s.Save(good); err != nil {
		t.Fatal(err)
	}
	r.Write(".warum/garbage1.md", "not a record")
	renamed := *good
	renamed.ID = "otherone"
	if err := os.WriteFile(filepath.Join(r.Dir, ".warum", "mismatch.md"), Format(&renamed), 0o600); err != nil {
		t.Fatal(err)
	}
	huge := *good
	huge.ID = "hugezzzz"
	huge.Body = strings.Repeat("A valid but oversized reason. ", maxRecordSize/20)
	if err := os.WriteFile(filepath.Join(r.Dir, ".warum", "hugezzzz.md"), Format(&huge), 0o600); err != nil {
		t.Fatal(err)
	}
	got, invalid, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "goodgood" || len(invalid) != 3 {
		t.Errorf("records %d, invalid %v", len(got), invalid)
	}
}

func TestStoreNeverReadsThroughSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	r, s, _ := anchorFixture(t)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("password=hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(r.Dir, "src", "link.ts")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(r.Dir, "linkdir")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"src/link.ts", "linkdir/secret.txt", "../secret.txt"} {
		if lines, ok := s.Lines(p); ok {
			t.Errorf("read %s through a link: %q", p, lines)
		}
	}
	// A symlinked record file is reported, not followed, even when the
	// file it points to is a valid record.
	outside := filepath.Join(t.TempDir(), "linkedzz.md")
	valid := &Record{ID: "linkedzz", Status: StatusConfirmed, Body: "planted",
		Anchors: []Anchor{{Path: "src/billing.ts", Start: 1, End: 1, Fingerprint: "0123456789abcdef"}}}
	if err := os.WriteFile(outside, Format(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.Dir, Dir), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.Dir, Dir, "linkedzz.md")); err != nil {
		t.Fatal(err)
	}
	if got, invalid, _ := s.Load(); len(got) != 0 || len(invalid) != 1 {
		t.Errorf("records = %v, invalid = %v", got, invalid)
	}
}

func TestNewIDsAreValidAndDistinct(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := NewID()
		if !idPattern.MatchString(id) || seen[id] {
			t.Fatalf("bad or repeated id %q", id)
		}
		seen[id] = true
	}
}

func TestUpdateReplacesOnlyRegularRecordFiles(t *testing.T) {
	r := gittest.New(t)
	s := &Store{Root: r.Dir}
	rec := sample()
	if _, err := s.Update(rec); err == nil {
		t.Error("Update created a record that did not exist")
	}
	if _, err := s.Save(rec); err != nil {
		t.Fatal(err)
	}
	rec.Body = "changed"
	if _, err := s.Update(rec); err != nil {
		t.Fatal(err)
	}
	records, _, _ := s.Load()
	if len(records) != 1 || records[0].Body != "changed" {
		t.Errorf("records = %+v", records)
	}

	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(r.Dir, Dir, rec.ID+".md")
	_ = os.Remove(file)
	if err := os.Symlink(outside, file); err != nil {
		t.Skip("symlinks not supported:", err)
	}
	if _, err := s.Update(rec); err == nil {
		t.Error("Update wrote through a symbolic link")
	}
	if data, _ := os.ReadFile(outside); string(data) != "keep\n" {
		t.Error("file outside the repository changed")
	}
}

func TestLoadAtReadsRecordsOfACommit(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, _ := history.Open(ctx, r.Dir)
	r.Write("a.txt", "x")
	if _, err := (&Store{Root: r.Dir}).Save(sample()); err != nil {
		t.Fatal(err)
	}
	r.Write(".warum/README.md", "not a record")
	r.Write(".warum/sub/nestedzz.md", "not read")
	r.Write(".warum/badbadzz.md", "garbage")
	sha := r.Commit("records")
	r.Remove(".warum/" + sample().ID + ".md") // gone from the work tree only

	records, invalid, err := LoadAt(ctx, g, sha)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != sample().ID {
		t.Errorf("records = %+v", records)
	}
	if len(invalid) != 1 || invalid[0].File != ".warum/badbadzz.md" {
		t.Errorf("invalid = %+v", invalid)
	}
}

func TestRevSourceReadsCommitsAndTheIndex(t *testing.T) {
	r := gittest.New(t)
	ctx := context.Background()
	g, _ := history.Open(ctx, r.Dir)
	r.Write("pay.txt", "committed")
	sha := r.Commit("pay")
	r.Write("pay.txt", "staged")
	r.Git("add", "pay.txt")
	r.Write("pay.txt", "work tree")

	for rev, want := range map[string]string{sha: "committed", history.Index: "staged"} {
		lines, ok := (&RevSource{Git: g, Rev: rev}).Lines("pay.txt")
		if !ok || len(lines) != 1 || lines[0] != want {
			t.Errorf("%s: lines = %q, %v; want %q", rev, lines, ok, want)
		}
	}
	src := &RevSource{Git: g, Rev: sha}
	for _, p := range []string{"../etc/passwd", "/etc/passwd", "missing"} {
		if _, ok := src.Lines(p); ok {
			t.Errorf("%s readable", p)
		}
	}
	if _, ok := (&RevSource{Git: g, Rev: "HEAD"}).Lines("pay.txt"); ok {
		t.Error("symbolic revision accepted; callers must resolve it")
	}
}

func TestAnchorPrefersItsOwnCopyOfARepeatedLine(t *testing.T) {
	// "return nil" appears twice. After lines are inserted above both, the
	// anchored copy must be followed through history, not the copy nearest
	// the old line number.
	r := gittest.New(t)
	code := []string{"func a() error {", "\tlog()", "\treturn nil", "}", "", "func b() error {", "\tflush()", "", "\treturn nil", "}"}
	r.Write("x.go", code...)
	commit := r.Commit("x")
	g, _ := history.Open(context.Background(), r.Dir)
	s := &Store{Root: r.Dir, Git: g}
	a := Anchor{Path: "x.go", Start: 9, End: 9, Fingerprint: Fingerprint(code[8:9]), Commit: commit}
	inserted := make([]string, 20)
	for i := range inserted {
		inserted[i] = fmt.Sprintf("// line %d", i)
	}
	r.Write("x.go", append(inserted, code...)...)
	if l := resolve(t, s, a); l.State != Current || l.Start != 29 {
		t.Errorf("location = %+v, want the anchored copy at line 29", l)
	}
}

func TestAnchorWithAnUnknownCommitIsFoundByContent(t *testing.T) {
	// After a squash merge the anchor's commit may not exist in this clone.
	r, s, a := anchorFixture(t)
	a.Commit = strings.Repeat("ab", 20)
	r.Write("src/billing.ts",
		"// Billing.",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce((s, i) => s + round(i, "line"), 0);`,
		"}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 3 {
		t.Errorf("location = %+v", l)
	}
}

func TestParseRejectsFrontMatterItCannotReadToTheEnd(t *testing.T) {
	valid := string(Format(sample()))
	front, body, _ := strings.Cut(valid[4:], "\n---\n")
	text := "---\n" + front + "\nnote: " + strings.Repeat("x", maxRecordSize) + "\n---\n" + body
	if r, err := Parse([]byte(text)); err == nil {
		t.Errorf("parsed a record whose front matter was not read to the end: %+v", r.ID)
	}
}

func TestStoreRefusesToSaveARecordItWouldNotLoad(t *testing.T) {
	r, s, a := anchorFixture(t)
	rec := &Record{ID: NewID(), Status: StatusConfirmed, Anchors: []Anchor{a}, Body: strings.Repeat("Because. ", maxRecordSize/9+1)}
	if _, err := s.Save(rec); err == nil {
		t.Fatal("saved an oversized record")
	}
	if _, err := os.Stat(filepath.Join(r.Dir, Dir, rec.ID+".md")); !os.IsNotExist(err) {
		t.Errorf("file was written: %v", err)
	}
}

func TestAnEditedAnchorIsNotHiddenByAnUntouchedCopy(t *testing.T) {
	r := gittest.New(t)
	code := []string{"func a() error {", "\treturn nil", "}", "", "func b() error {", "\treturn nil", "}"}
	r.Write("x.go", code...)
	commit := r.Commit("x")
	g, _ := history.Open(context.Background(), r.Dir)
	s := &Store{Root: r.Dir, Git: g}
	a := Anchor{Path: "x.go", Start: 6, End: 6, Fingerprint: Fingerprint(code[5:6]), Commit: commit}
	edited := append([]string(nil), code...)
	edited[5] = "\treturn errors.New(\"b failed\")"
	r.Write("x.go", edited...)
	if l := resolve(t, s, a); l.State != Changed || l.Start != 6 {
		t.Errorf("location = %+v, want line 6 reported as changed", l)
	}
}

func TestUpdateRefusesARecordItWouldNotLoadAndKeepsTheOld(t *testing.T) {
	r := gittest.New(t)
	s := &Store{Root: r.Dir}
	rec := sample()
	if _, err := s.Save(rec); err != nil {
		t.Fatal(err)
	}
	big := *rec
	big.Body = strings.Repeat("Because. ", maxRecordSize/9+1)
	if _, err := s.Update(&big); err == nil {
		t.Fatal("updated to an oversized record")
	}
	records, _, _ := s.Load()
	if len(records) != 1 || records[0].Body != rec.Body {
		t.Errorf("the existing record was damaged: %+v", records)
	}
}

func TestAnchorFollowsABlockMovedWithinTheFile(t *testing.T) {
	r := gittest.New(t)
	code := []string{"func a() {", "\tif c.Expired() {", "\t\treturn nil", "\t}", "\tcharge(c)", "\tlog(c)", "}"}
	r.Write("x.go", code...)
	commit := r.Commit("x")
	g, _ := history.Open(context.Background(), r.Dir)
	s := &Store{Root: r.Dir, Git: g}
	a := Anchor{Path: "x.go", Start: 2, End: 4, Fingerprint: Fingerprint(code[1:4]), Commit: commit}
	r.Write("x.go", "func a() {", "\tcharge(c)", "\tlog(c)", "\tif c.Expired() {", "\t\treturn nil", "\t}", "}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 4 || l.End != 6 {
		t.Errorf("location = %+v, want the moved block at 4-6", l)
	}
	// Moved, with other lines put in its old place.
	r.Write("x.go", "func a() {", "\tmetrics.Inc()", "\t// see below", "\tcharge(c)", "\tlog(c)", "}", "", "func expired(c) {", "\tif c.Expired() {", "\t\treturn nil", "\t}", "}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 9 || l.End != 11 {
		t.Errorf("location = %+v, want the moved block at 9-11", l)
	}
}

func TestADeletedAnchorIsNotHiddenByAnUntouchedCopy(t *testing.T) {
	r := gittest.New(t)
	code := []string{"func a() error {", "\treturn nil", "}", "", "func b() error {", "\tflush()", "\treturn nil", "}"}
	r.Write("x.go", code...)
	commit := r.Commit("x")
	g, _ := history.Open(context.Background(), r.Dir)
	s := &Store{Root: r.Dir, Git: g}
	a := Anchor{Path: "x.go", Start: 7, End: 7, Fingerprint: Fingerprint(code[6:7]), Commit: commit}
	r.Write("x.go", append(append([]string(nil), code[:6]...), code[7:]...)...)
	if l := resolve(t, s, a); l.State != Lost {
		t.Errorf("location = %+v, want lost", l)
	}
}

func TestAnchorSurvivesBeingRewrappedOverMoreLines(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		`  // round per line, like the tax authority`,
		`  return items.reduce(`,
		`    (s, i) => s + round(i, "line"),`,
		`    0,`,
		`  );`,
		"}")
	if l := resolve(t, s, a); l.State != Current || l.Start != 2 || l.End != 6 {
		t.Errorf("location = %+v, want current at 2-6", l)
	}
}

func TestDeletedLinesRememberWhereTheyWere(t *testing.T) {
	r, s, a := anchorFixture(t)
	r.Write("src/billing.ts", "export function total(items) {", "}")
	l := resolve(t, s, a)
	if l.State != Lost || l.AtPath != "src/billing.ts" || l.At != 2 {
		t.Errorf("location = %+v, want lost before line 2 of src/billing.ts", l)
	}
}
