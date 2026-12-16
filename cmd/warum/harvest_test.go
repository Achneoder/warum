package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

// fakeHost is a code host with one pull request, and optionally others.
type fakeHost struct {
	pr       forge.PullRequest
	comments []forge.ReviewComment
	// others are more pull requests without review comments, by number;
	// failing ones answer with their error.
	others map[int]string
	// merged are the merge commits of some of others, and branches the
	// branches some of them were opened from.
	merged   map[int]string
	branches map[int]string
	failing  map[int]error
	asked    []int
}

func (f *fakeHost) Repo() forge.Repo {
	return forge.Repo{Host: forge.GitHubHost, Owner: "acme", Name: "shop"}
}
func (f *fakeHost) PullRequestsForCommit(context.Context, string) ([]forge.PullRequest, error) {
	return nil, nil
}

func (f *fakeHost) PullRequest(_ context.Context, n int) (*forge.PullRequest, error) {
	f.asked = append(f.asked, n)
	if err := f.failing[n]; err != nil {
		return nil, err
	}
	if title, ok := f.others[n]; ok {
		return &forge.PullRequest{Number: n, Title: title, State: "merged", MergeCommit: f.merged[n], Branch: f.branches[n]}, nil
	}
	if n != f.pr.Number {
		return nil, forge.ErrNotFound
	}
	p := f.pr
	return &p, nil
}

func (f *fakeHost) ReviewComments(_ context.Context, n int) ([]forge.ReviewComment, error) {
	if _, ok := f.others[n]; ok {
		return nil, nil
	}
	if n != f.pr.Number {
		return nil, forge.ErrNotFound
	}
	return f.comments, nil
}

func (f *fakeHost) Issue(context.Context, int) (*forge.Issue, error) { return nil, forge.ErrNotFound }

const reviewedHunk = "@@ -1,2 +1,2 @@\n export function total(items) {\n-  return items.reduce((s, i) => s + round(i), 0);\n+  return items.reduce((s, i) => s + round(i, 'line'), 0);"

// reviewedRepo is billingRepo with a pull request #412 whose review asked
// about line 2 and got an answer, served by a fake host.
func reviewedRepo(t *testing.T) (*gittest.Repo, *fakeHost) {
	t.Helper()
	r := billingRepo(t)
	head := r.Git("rev-parse", "HEAD")
	host := &fakeHost{
		pr: forge.PullRequest{Number: 412, Title: "Round per line item", URL: "https://github.com/acme/shop/pull/412"},
		comments: []forge.ReviewComment{
			{ID: 7, Path: "src/billing.ts", Line: 2, CommitID: head, OriginalLine: 2, OriginalCommitID: head, Side: "RIGHT",
				DiffHunk: reviewedHunk, Body: "Why per line and not once for the total?", Author: "reviewer",
				URL: "https://github.com/acme/shop/pull/412#discussion_r7", CreatedAt: time.Unix(1, 0)},
			{ID: 8, InReplyTo: 7, Body: "The tax authority rounds every line; rounding the sum fails audits (#398).",
				Author: "dev", URL: "https://github.com/acme/shop/pull/412#discussion_r8", CreatedAt: time.Unix(2, 0)},
		},
	}
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) { return host, nil }
	t.Cleanup(func() { harvestProvider = newProvider })
	return r, host
}

func records(t *testing.T, r *gittest.Repo) []*knowledge.Record {
	t.Helper()
	recs, invalid, err := (&knowledge.Store{Root: r.Dir}).Load()
	if err != nil || len(invalid) > 0 {
		t.Fatalf("load: %v %v", err, invalid)
	}
	return recs
}

func TestHarvestListsAnsweredQuestionsWithWhereTheirLinesAreNow(t *testing.T) {
	reviewedRepo(t)
	out, errOut, code := runCmd(t, "harvest", "#412")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		`#412 "Round per line item"`, "[1] src/billing.ts:2",
		"reviewer: Why per line and not once for the total?",
		"dev: The tax authority rounds every line",
		"https://github.com/acme/shop/pull/412#discussion_r7",
		"warum harvest 412 <number>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
}

func TestHarvestRecordsADiscussionAsTheLinesReason(t *testing.T) {
	r, _ := reviewedRepo(t)
	out, errOut, code := runCmd(t, "harvest", "412", "1")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	recs := records(t, r)
	if len(recs) != 1 {
		t.Fatalf("records = %d", len(recs))
	}
	rec := recs[0]
	a := rec.Anchors[0]
	if a.Path != "src/billing.ts" || a.Start != 2 || a.End != 2 || a.Commit == "" {
		t.Errorf("anchor = %+v", a)
	}
	for _, want := range []string{
		"> reviewer: Why per line and not once for the total?",
		"> dev: The tax authority rounds every line",
		"Quoted from the review of #412.",
	} {
		if !strings.Contains(rec.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, rec.Body)
		}
	}
	if strings.Join(rec.Sources, " ") != "https://github.com/acme/shop/pull/412#discussion_r7 https://github.com/acme/shop/pull/412" {
		t.Errorf("sources = %v", rec.Sources)
	}
	// The query shows it from now on.
	if out, _, _ := runCmd(t, "src/billing.ts:2", "--offline"); !strings.Contains(out, "rounding the sum fails audits") {
		t.Errorf("warum does not show the harvested reason:\n%s", out)
	}
}

func TestHarvestTakesTheReasonInYourOwnWords(t *testing.T) {
	r, _ := reviewedRepo(t)
	if _, errOut, code := runCmd(t, "harvest", "412", "1", "-m", "Per line, as the tax authority does."); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if recs := records(t, r); len(recs) != 1 || recs[0].Body != "Per line, as the tax authority does." {
		t.Errorf("records = %+v", recs)
	}
	if _, _, code := runCmd(t, "harvest", "412", "1", "2", "-m", "x"); code != 2 {
		t.Errorf("-m for two discussions: exit %d, want 2", code)
	}
}

func TestHarvestRefusesDiscussionsItCannotAnchorAndWritesNothing(t *testing.T) {
	r, host := reviewedRepo(t)
	for name, setup := range map[string]func(){
		"no such discussion": func() {},
		"edited since the review": func() {
			r.Write("src/billing.ts", "export function total(items) {", "  return round(sum(items));", "}")
		},
		"a path outside the repository": func() { host.comments[0].Path = "../../outside.ts" },
		"comments on removed lines":     func() { host.comments[0].Side = "LEFT" },
	} {
		t.Run(name, func(t *testing.T) {
			r.Git("checkout", "--", ".")
			host.comments[0].Path, host.comments[0].Side = "src/billing.ts", "RIGHT"
			setup()
			n := "1"
			if name == "no such discussion" {
				n = "9"
			}
			if _, _, code := runCmd(t, "harvest", "412", n); code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if _, err := os.Stat(filepath.Join(r.Dir, knowledge.Dir)); !os.IsNotExist(err) {
				t.Errorf("a record was written")
			}
		})
	}
}

func TestHarvestCleansWhatTheCodeHostSays(t *testing.T) {
	r, host := reviewedRepo(t)
	host.pr.Title = "Round\x1b]0;pwned\x07 per line"
	host.comments[0].Author = "rev\x1b[2Jiewer"
	host.comments[1].Body = "Because\x1b]52;c;cHduZWQ=\x07 \u202eof audits.\n" + strings.Repeat("more\n", 50)

	out, _, _ := runCmd(t, "harvest", "412")
	if strings.ContainsAny(out, "\x1b\x07\u202e") {
		t.Errorf("listing contains control characters: %q", out)
	}
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	body := records(t, r)[0].Body
	if strings.ContainsAny(body, "\x1b\x07\u202e") {
		t.Errorf("record contains control characters: %q", body)
	}
	if n := strings.Count(body, "> more"); n > maxHarvestLines {
		t.Errorf("record quotes %d lines of one comment, want at most %d", n, maxHarvestLines)
	}
}

func TestHarvestNeedsTheCodeHost(t *testing.T) {
	billingRepo(t)
	harvestProvider = func(context.Context, *history.Git, bool) (forge.Provider, []string) {
		return nil, []string{"No 'origin' remote; showing git history only."}
	}
	t.Cleanup(func() { harvestProvider = newProvider })
	if _, errOut, code := runCmd(t, "harvest", "412"); code != 1 || !strings.Contains(errOut, "needs the code host") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	for _, bad := range []string{"x", "0", "-3"} {
		if _, _, code := runCmd(t, "harvest", bad); code != 2 {
			t.Errorf("harvest %q: exit %d, want 2", bad, code)
		}
	}
}

func TestHarvestPointsToDiscussionsItLeftOut(t *testing.T) {
	_, host := reviewedRepo(t)
	host.comments[0].Author, host.comments[0].AuthorIsBot = "Copilot", true
	out, _, code := runCmd(t, "harvest", "412")
	if code != 0 || !strings.Contains(out, "has no answered discussions on code that landed") || !strings.Contains(out, "1 more answered discussion(s)") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	out, _, _ = runCmd(t, "harvest", "412", "--all")
	if !strings.Contains(out, "[1] src/billing.ts:2") || !strings.Contains(out, "(started by a bot)") {
		t.Errorf("--all:\n%s", out)
	}
}

// writeOnRead is standard input that, while the reason is being typed,
// edits a file.
type writeOnRead struct {
	edit func()
	r    io.Reader
}

func (w *writeOnRead) Read(p []byte) (int, error) {
	if w.edit != nil {
		w.edit()
		w.edit = nil
	}
	return w.r.Read(p)
}

func TestHarvestDoesNotAnchorToLinesEditedWhileTheReasonIsTyped(t *testing.T) {
	r, _ := reviewedRepo(t)
	stdinReader = &writeOnRead{
		edit: func() {
			r.Write("src/billing.ts", "export function total(items) {", "  return round(sum(items));", "}")
		},
		r: strings.NewReader("Per line, as the tax authority does.\n"),
	}
	t.Cleanup(func() { stdinReader = nil })
	if _, errOut, code := runCmd(t, "harvest", "412", "1", "-m", "-"); code != 1 || !strings.Contains(errOut, "warum add") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, knowledge.Dir)); !os.IsNotExist(err) {
		t.Errorf("a record was written for lines the review never saw")
	}
}

func TestHarvestNeverWritesIntoARepositoryBehindALink(t *testing.T) {
	r, host := reviewedRepo(t)
	other := gittest.New(t)
	other.Write("a.go", "package a")
	other.Commit("a")
	if err := os.Symlink(other.Dir, filepath.Join(r.Dir, "linked")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	head := r.Commit("link")
	host.comments[0].Path, host.comments[0].Line, host.comments[0].CommitID = "linked/a.go", 1, head
	host.comments[0].DiffHunk = "@@ -0,0 +1 @@\n+package a"

	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 1 {
		t.Errorf("exit %d: %s", code, errOut)
	}
	for _, dir := range []string{r.Dir, other.Dir} {
		if _, err := os.Stat(filepath.Join(dir, knowledge.Dir)); !os.IsNotExist(err) {
			t.Errorf("a record was written in %s", dir)
		}
	}
}

func TestHarvestQuotesTheAnswerEvenAfterManyComments(t *testing.T) {
	r, host := reviewedRepo(t)
	answer := host.comments[1]
	host.comments = host.comments[:1]
	for i := 0; i < maxHarvestComments+2; i++ {
		host.comments = append(host.comments, forge.ReviewComment{ID: int64(20 + i), InReplyTo: 7,
			Body: "still wondering", Author: "reviewer", CreatedAt: time.Unix(int64(2+i), 0)})
	}
	answer.CreatedAt = time.Unix(100, 0)
	host.comments = append(host.comments, answer, forge.ReviewComment{ID: 99, InReplyTo: 7, Body: "thanks", Author: "reviewer", CreatedAt: time.Unix(101, 0)})

	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	body := records(t, r)[0].Body
	for _, want := range []string{"> reviewer: Why per line", "> dev: The tax authority rounds every line", "> …"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, ": "); n > maxHarvestComments {
		t.Errorf("quotes %d comments, want at most %d:\n%s", n, maxHarvestComments, body)
	}
}

func TestHarvestRecordsLinesAFormatterRewrapped(t *testing.T) {
	r, _ := reviewedRepo(t)
	r.Write("src/billing.ts",
		"export function total(items) {",
		"  return items.reduce(",
		"    (s, i) => s + round(i, 'line'),",
		"    0);",
		"}")
	r.Commit("style: format")
	out, errOut, code := runCmd(t, "harvest", "412", "1")
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if a := records(t, r)[0].Anchors[0]; a.Start != 2 || a.End != 4 {
		t.Errorf("anchor = %+v, want the rewrapped lines 2-4", a)
	}
}

func TestHarvestQuotesLongCommentsWithinARecordsSize(t *testing.T) {
	r, host := reviewedRepo(t)
	for i := 0; i < maxHarvestComments; i++ {
		host.comments = append(host.comments, forge.ReviewComment{ID: int64(30 + i), InReplyTo: 7,
			Body: strings.Repeat("ä", 32<<10), Author: "dev", CreatedAt: time.Unix(int64(10+i), 0)})
	}
	if _, errOut, code := runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	body := records(t, r)[0].Body
	if len(body) > maxHarvestComments*(maxHarvestBytes+64)+200 {
		t.Errorf("quote is %d bytes", len(body))
	}
	if !utf8.ValidString(body) || !strings.Contains(body, "ä…") {
		t.Errorf("long comment not cut cleanly")
	}
}

func (f *fakeHost) Refs(text string) []forge.Ref { return forge.FindRefs(text, f.Repo()) }
func (f *fakeHost) PullNumberFromCommit(subject, _ string) (int, bool) {
	return forge.PullNumberFromSubject(subject)
}
func (f *fakeHost) CommitURL(sha string) string { return "https://github.com/acme/shop/commit/" + sha }

func TestHarvestTakesGitLabMergeRequests(t *testing.T) {
	r, host := reviewedRepo(t)
	host.pr.Ref = "!412"
	// The GitLab provider makes its hunk from the file in the commit.
	host.comments[0].DiffHunk = "@@ -0,0 +1,2 @@\n+export function total(items) {\n+  return items.reduce((s, i) => s + round(i, 'line'), 0);"
	out, errOut, code := runCmd(t, "harvest", "!412")
	if code != 0 || !strings.Contains(out, `Review discussions of !412 "Round per line item"`) || !strings.Contains(out, "[1] src/billing.ts:2") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
	if _, errOut, code := runCmd(t, "harvest", "!412", "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if body := records(t, r)[0].Body; !strings.Contains(body, "Quoted from the review of !412.") {
		t.Errorf("body:\n%s", body)
	}
}

// fileHost is a code host that can also serve files as they were.
type fileHost struct {
	fakeHost
	files map[string]string
	reads int
}

func (f *fileHost) FileAt(_ context.Context, commit, path string) ([]byte, error) {
	f.reads++
	if s, ok := f.files[commit+":"+path]; ok {
		return []byte(s), nil
	}
	return nil, forge.ErrNotFound
}

func TestRevisionsReadTheCloneFirstThenTheHostOnceEach(t *testing.T) {
	r := billingRepo(t)
	head := r.Git("rev-parse", "HEAD")
	const squashed = "5555555555555555555555555555555555555555"
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	host := &fileHost{files: map[string]string{squashed + ":src/billing.ts": "a\nb\n"}}
	read := revisions(g, host)
	ctx := context.Background()

	if lines, ok := read(ctx, head, "src/billing.ts"); !ok || len(lines) != 3 || host.reads != 0 {
		t.Errorf("a commit of the clone: %q %v, %d host reads", lines, ok, host.reads)
	}
	for range 2 {
		if lines, ok := read(ctx, squashed, "src/billing.ts"); !ok || strings.Join(lines, "|") != "a|b" {
			t.Errorf("a commit only the host has: %q %v", lines, ok)
		}
	}
	if _, ok := read(ctx, squashed, "src/gone.ts"); ok {
		t.Error("a file nobody has was read")
	}
	read(ctx, squashed, "src/gone.ts")
	if host.reads != 2 {
		t.Errorf("%d host reads, want each file asked once", host.reads)
	}
	for _, bad := range []string{"../outside", "/etc/passwd", ""} {
		if _, ok := read(ctx, squashed, bad); ok {
			t.Errorf("read %q", bad)
		}
	}
	if host.reads != 2 {
		t.Errorf("invalid paths reached the host: %d reads", host.reads)
	}
	if _, ok := revisions(g, &fakeHost{})(ctx, squashed, "src/billing.ts"); ok {
		t.Error("a host that cannot serve files served one")
	}
}

func TestHarvestRecordsADiscussionOnTheLinesThePullRequestMadeOfIt(t *testing.T) {
	r, host := reviewedRepo(t)
	first, head := r.Git("rev-parse", "HEAD~1"), r.Git("rev-parse", "HEAD")
	host.pr.Head = head
	c := &host.comments[0]
	c.Line, c.CommitID, c.OriginalCommitID = 0, first, first // outdated: written on the first version
	c.DiffHunk = "@@ -1,2 +1,2 @@\n export function total(items) {\n+  return items.reduce((s, i) => s + round(i), 0);"
	out, errOut, code := runCmd(t, "harvest", "412")
	if code != 0 || !strings.Contains(out, "src/billing.ts:2") || !strings.Contains(out, "changed these lines after the review") {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if out, errOut, code = runCmd(t, "harvest", "412", "1"); code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	recs := records(t, r)
	if len(recs) != 1 || recs[0].Anchors[0].Start != 2 || recs[0].Anchors[0].End != 2 {
		t.Fatalf("records = %+v", recs)
	}
}
