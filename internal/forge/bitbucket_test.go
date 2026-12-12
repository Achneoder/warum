package forge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var bbRepo = Repo{Host: "bitbucket.org", Owner: "acme", Name: "shop"}

const (
	bbPage   = "https://bitbucket.org/acme/shop"
	bbAPI    = "/repositories/acme/shop"
	shortSHA = "0123456789ab"
)

func newTestBitbucket(t *testing.T, cfg BitbucketConfig, h http.HandlerFunc) (*Bitbucket, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Repo, cfg.BaseURL = bbRepo, srv.URL
	b, err := NewBitbucket(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b, &hits
}

func TestNewBitbucketServesOnlyBitbucketOrgRepositories(t *testing.T) {
	for _, r := range []Repo{
		{"bitbucket.example.com", "acme", "shop"}, // Data Center speaks another API
		{"bitbucket.org.evil.example", "acme", "shop"},
		{"bitbucket.org", "acme/sub", "shop"},
		{"bitbucket.org", "..", "shop"},
		{"bitbucket.org", "acme", ""},
	} {
		if _, err := NewBitbucket(BitbucketConfig{Repo: r, Token: "s3cret"}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	b, err := NewBitbucket(BitbucketConfig{Repo: bbRepo})
	if err != nil || b.base != "https://api.bitbucket.org/2.0" {
		t.Errorf("base = %q, %v", b.base, err)
	}
	if _, err := ParseRemote("git@bitbucket.org:acme/sub/shop.git"); err == nil {
		t.Error("a nested Bitbucket path was accepted: workspaces do not nest")
	}
	if r, err := ParseRemote("https://ada@bitbucket.org/acme/shop.git"); err != nil || r != bbRepo {
		t.Errorf("ParseRemote = %+v, %v", r, err)
	}
}

func bbPullJSON(state string) string {
	const id = 7
	return fmt.Sprintf(`{"id":%d,"title":"Round per line","description":"Because tax","state":%q,
		"closed_on":"2026-01-02T00:00:00+00:00","author":{"display_name":"Ada L","nickname":"ada"},
		"links":{"html":{"href":"%s/pull-requests/%d"}}}`, id, state, bbPage, id)
}

func TestBitbucketFindsThePullRequestsOfACommit(t *testing.T) {
	var auth []string
	b, _ := newTestBitbucket(t, BitbucketConfig{Token: "s3cret"}, func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case bbAPI + "/commit/" + sha + "/pullrequests":
			_, _ = fmt.Fprintf(w, `{"repo_indexed":true,"values":[
				{"id":7,"links":{"html":{"href":"%s/pull-requests/7"}}},
				{"id":8,"links":{"html":{"href":"https://bitbucket.org/evil/fork/pull-requests/8"}}}]}`, bbPage)
		case bbAPI + "/pullrequests/7":
			if r.URL.Query().Get("fields") != "+closed_on" {
				t.Errorf("fields = %q: the merge time is not asked for", r.URL.Query().Get("fields"))
			}
			_, _ = w.Write([]byte(bbPullJSON("MERGED")))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	prs, err := b.PullRequestsForCommit(context.Background(), sha)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 {
		t.Fatalf("got %d pull requests, want only this repository's: %+v", len(prs), prs)
	}
	pr := prs[0]
	if pr.Number != 7 || pr.Ref != "#7" || pr.State != "merged" || pr.MergedAt == nil || pr.Author != "ada" || pr.Body != "Because tax" {
		t.Errorf("pull request = %+v", pr)
	}
	for _, a := range auth {
		if a != "Bearer s3cret" {
			t.Errorf("Authorization = %q", a)
		}
	}
}

func TestBitbucketSendsAnAPITokenWithTheAccountEmail(t *testing.T) {
	var auth string
	b, _ := newTestBitbucket(t, BitbucketConfig{Token: "s3cret", Email: "ada@example.com"}, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(bbPullJSON("OPEN")))
	})
	pr, err := b.PullRequest(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ada@example.com:s3cret")); auth != want {
		t.Errorf("Authorization = %q, want %q", auth, want)
	}
	if pr.State != "open" || pr.MergedAt != nil {
		t.Errorf("open pull request = %+v", pr)
	}
}

func TestBitbucketPullRequestStates(t *testing.T) {
	for state, want := range map[string]string{"OPEN": "open", "MERGED": "merged", "DECLINED": "closed", "SUPERSEDED": "closed"} {
		b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(bbPullJSON(state)))
		})
		pr, err := b.PullRequest(context.Background(), 7)
		if err != nil {
			t.Fatal(err)
		}
		if pr.State != want || (pr.MergedAt != nil) != (want == "merged") {
			t.Errorf("%s: state %q, merged at %v", state, pr.State, pr.MergedAt)
		}
	}
}

func TestBitbucketRefusesAPullRequestOfAnotherRepository(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.ReplaceAll(bbPullJSON("MERGED"), bbPage, "https://bitbucket.org/evil/fork")))
	})
	if _, err := b.PullRequest(context.Background(), 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want not found", err)
	}
}

func TestBitbucketTellsAnUnknownCommitFromALostRepository(t *testing.T) {
	repoVisible := true
	b, _ := newTestBitbucket(t, BitbucketConfig{Cache: &memCache{m: map[string][]byte{}}}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == bbAPI && repoVisible {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type":"error","error":{"message":"Resource not found"}}`))
	})
	prs, err := b.PullRequestsForCommit(context.Background(), sha)
	if err != nil || prs != nil {
		t.Errorf("unknown commit: %v, %v", prs, err)
	}
	repoVisible = false
	if _, err := b.PullRequestsForCommit(context.Background(), sha); !errors.Is(err, ErrNotFound) {
		t.Errorf("after access ended: %v, want not found", err)
	}
}

func TestBitbucketWaitsForItsIndexWithoutAnError(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	if prs, err := b.PullRequestsForCommit(context.Background(), sha); err != nil || prs != nil {
		t.Errorf("while indexing: %v, %v", prs, err)
	}
}

func TestBitbucketCachesNoPullRequestsOnlyBriefly(t *testing.T) {
	cache := &memCache{m: map[string][]byte{}}
	b, _ := newTestBitbucket(t, BitbucketConfig{Cache: cache}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"repo_indexed":false,"values":[],"page":1}`))
	})
	if _, err := b.PullRequestsForCommit(context.Background(), sha); err != nil {
		t.Fatal(err)
	}
	for key := range cache.m {
		if !strings.HasSuffix(key, "#empty") {
			t.Errorf("an empty answer is cached as lasting: %s", key)
		}
	}
	if len(cache.m) != 1 {
		t.Errorf("cached %d answers", len(cache.m))
	}
}

func TestBitbucketReportsItsErrorMessages(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"message":"Invalid field name"}}`))
	})
	if _, err := b.PullRequest(context.Background(), 7); err == nil || !strings.Contains(err.Error(), "Invalid field name") {
		t.Errorf("err = %v", err)
	}
}

func TestBitbucketHasNoIssuesToAskFor(t *testing.T) {
	b, hits := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	})
	if _, err := b.Issue(context.Background(), 3); !errors.Is(err, ErrNotFound) || *hits != 0 {
		t.Errorf("err = %v after %d requests", err, *hits)
	}
}

// bbContext is the diff Bitbucket shows around a comment's line.
const bbContext = "--- a/src/total.ts\n+++ b/src/total.ts\n@@ -8,6 +8,7 @@\n a\n b\n-old\n+new 10\n+new 11\n c 12\n d 13\n e 14\n"

// bbComments is a pull request's comments as Bitbucket lists them, over
// two pages. 10 starts a discussion on new line 12 that 11 answers, and 12
// answers 11; 20 was deleted, so 21, answering it, starts its discussion;
// 30 is on a removed line; 40 is outdated; 50 is a general comment and 51
// answers it; 60 is a draft.
func bbComments(page string) string {
	user := func(name, id, typ string) string {
		return fmt.Sprintf(`{"nickname":%q,"account_id":%q,"type":%q}`, name, id, typ)
	}
	inline := func(to, startTo string) string {
		return fmt.Sprintf(`{"path":"src/total.ts","from":null,"to":%s,"start_to":%s}`, to, startTo)
	}
	comment := func(id, parent int, at, body, who, in string, extra string) string {
		p := "null"
		if parent != 0 {
			p = fmt.Sprintf(`{"id":%d}`, parent)
		}
		return fmt.Sprintf(`{"id":%d,"parent":%s,"created_on":"2026-01-01T00:%s:00+00:00","content":{"raw":%q},
			"user":%s,"inline":%s,"links":{"html":{"href":"%s/pull-requests/7/_/diff#comment-%d"}}%s}`,
			id, p, at, body, who, in, bbPage, id, extra)
	}
	ada, bob := user("ada", "acc-ada", "user"), user("bob", "acc-bob", "user")
	bot := user("Autoreview", "acc-bot", "app_user")
	if page == "1" {
		return `{"next":"` + bbPage + `?page=2","values":[` + strings.Join([]string{
			comment(10, 0, "01", "Why per line?", ada, inline("12", "11"), ""),
			comment(11, 10, "02", "@{acc-ada} rounding per invoice lost cents", bob, inline("12", "11"), ""),
			comment(20, 0, "03", "", ada, inline("13", "null"), `,"deleted":true`),
			comment(21, 20, "04", "@{acc-gone} still?", bot, inline("13", "null"), ""),
		}, ",") + `]}`
	}
	return `{"values":[` + strings.Join([]string{
		comment(12, 11, "05", "Thanks", ada, inline("12", "11"), ""),
		comment(30, 0, "06", "Why remove?", ada, `{"path":"src/total.ts","from":9,"to":null}`, ""),
		comment(40, 0, "07", "Old question?", ada, inline("14", "null"), ""),
		comment(50, 0, "08", "LGTM", ada, "null", ""),
		comment(51, 50, "09", "Thanks", bob, "null", ""),
		comment(60, 0, "10", "draft", ada, inline("12", "null"), `,"pending":true`),
	}, ",") + `]}`
}

func TestBitbucketReadsReviewCommentsAsDiscussions(t *testing.T) {
	var placed []string
	commitLookups := 0
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == bbAPI+"/pullrequests/7/comments":
			_, _ = w.Write([]byte(bbComments(r.URL.Query().Get("page"))))
		case strings.HasPrefix(r.URL.Path, bbAPI+"/pullrequests/7/comments/"):
			id := strings.TrimPrefix(r.URL.Path, bbAPI+"/pullrequests/7/comments/")
			placed = append(placed, id)
			if f := r.URL.Query().Get("fields"); f != "inline.*,inline.src_rev" {
				t.Errorf("fields = %q: the place, diff and commit do not all come in one answer", f)
			}
			to, start := map[string]string{"10": "12", "21": "13", "40": "14"}[id], map[string]string{"10": "11"}[id]
			if start == "" {
				start = "null"
			}
			_, _ = fmt.Fprintf(w, `{"inline":{"path":"src/total.ts","to":%s,"start_to":%s,"context_lines":%q,"outdated":%v,"src_rev":%q}}`,
				to, start, bbContext, id == "40", shortSHA)
		case r.URL.Path == bbAPI+"/commit/"+shortSHA:
			commitLookups++
			_, _ = fmt.Fprintf(w, `{"hash":%q}`, sha)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	cs, err := b.ReviewComments(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range cs {
		ids = append(ids, fmt.Sprint(c.ID, "<", c.InReplyTo))
	}
	if got, want := strings.Join(ids, " "), "10<0 11<10 21<0 12<10 30<0 40<0"; got != want {
		t.Fatalf("discussions %s, want %s (deleted, general and draft comments left out)", got, want)
	}
	if got := strings.Join(placed, " "); got != "10 21 40" {
		t.Errorf("asked where comments %s are, want only the first of each discussion on new lines", got)
	}
	if commitLookups != 1 {
		t.Errorf("made one commit name full %d times, without a cache", commitLookups)
	}
	root, reply, nested, orphan, left, old := cs[0], cs[1], cs[3], cs[2], cs[4], cs[5]
	if root.Line != 12 || root.StartLine != 11 || root.CommitID != sha || root.OriginalLine != 12 || root.OriginalCommitID != sha || root.Side != "RIGHT" {
		t.Errorf("root = %+v", root)
	}
	if want := "@@ -8,6 +8,7 @@\n a\n b\n-old\n+new 10\n+new 11\n c 12\n"; root.DiffHunk != want {
		t.Errorf("hunk = %q, want it to end with the commented line", root.DiffHunk)
	}
	if reply.Body != "@ada rounding per invoice lost cents" || reply.Path != "src/total.ts" || reply.Line != 12 || reply.CommitID != sha {
		t.Errorf("reply = %+v", reply)
	}
	if nested.InReplyTo != 10 {
		t.Errorf("an answer to an answer points to %d, not to the discussion's start", nested.InReplyTo)
	}
	if !orphan.AuthorIsBot || orphan.Body != "@{acc-gone} still?" || orphan.Line != 13 {
		t.Errorf("first surviving comment = %+v", orphan)
	}
	if left.Side != "LEFT" || left.Line != 0 || left.OriginalLine != 0 {
		t.Errorf("comment on a removed line = %+v", left)
	}
	if old.Line != 0 || old.CommitID != "" || old.OriginalLine != 14 || old.OriginalCommitID != sha {
		t.Errorf("outdated comment = %+v: it must keep where it was written, and no current place", old)
	}
}

func TestBitbucketLeavesOutCommitsItCannotNameInFull(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case bbAPI + "/pullrequests/7/comments":
			_, _ = w.Write([]byte(`{"values":[{"id":1,"created_on":"2026-01-01T00:00:00Z","content":{"raw":"q?"},"user":{},
				"inline":{"path":"a.go","to":3}}]}`))
		case bbAPI + "/pullrequests/7/comments/1":
			_, _ = fmt.Fprintf(w, `{"inline":{"path":"a.go","to":3,"context_lines":"@@ -1,3 +1,3 @@\n a\n b\n c\n","src_rev":%q}}`, shortSHA)
		case bbAPI + "/commit/" + shortSHA:
			_, _ = w.Write([]byte(`{"hash":"ffffffffffffffffffffffffffffffffffffffff"}`)) // not the commit asked for
		}
	})
	cs, err := b.ReviewComments(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].CommitID != "" || cs[0].OriginalCommitID != "" || cs[0].Line != 3 {
		t.Errorf("comments = %+v", cs)
	}
}

func TestHunkUpToEndsWithTheCommentedLine(t *testing.T) {
	diff := "--- a/f\n+++ b/f\n@@ -1,3 +1,4 @@\n a\n-b\n+B\n+C\n d\n"
	for line, want := range map[int]string{
		1: "@@ -1,3 +1,4 @@\n a\n",
		3: "@@ -1,3 +1,4 @@\n a\n-b\n+B\n+C\n",
		4: "@@ -1,3 +1,4 @@\n a\n-b\n+B\n+C\n d\n",
		5: "",
	} {
		if got := hunkUpTo(diff, line); got != want {
			t.Errorf("line %d: %q, want %q", line, got, want)
		}
	}
	if got := hunkUpTo("--- a/f\n+++ b/f\n", 1); got != "" {
		t.Errorf("no hunk: %q", got)
	}
}

func TestBitbucketRefsArePullRequestsOfThisRepository(t *testing.T) {
	b, _ := NewBitbucket(BitbucketConfig{Repo: bbRepo})
	text := "Fixes pull request #3, see PR #4 and " + bbPage + "/pull-requests/5 " +
		"but not https://bitbucket.org/other/repo/pull-requests/6, issue #7 or <!-- pull request #8 -->"
	var got []string
	for _, r := range b.Refs(text) {
		if r.Kind != PullRef {
			t.Errorf("%+v is not a pull request", r)
		}
		got = append(got, fmt.Sprint(r.Number))
	}
	if strings.Join(got, " ") != "3 4 5" {
		t.Errorf("refs = %v", got)
	}
}

func TestBitbucketRecognisesItsMergeCommits(t *testing.T) {
	b, _ := NewBitbucket(BitbucketConfig{Repo: bbRepo})
	for subject, want := range map[string]int{
		"Merged in feature/round (pull request #615)": 615,
		"Merged in fix (pull request #3) extra":       3,
		"Round per line (#12)":                        0, // #12 would name an issue on Bitbucket
		"Merge pull request #12 from acme/x":          0,
	} {
		if n, ok := b.PullNumberFromCommit(subject, ""); n != want || ok != (want > 0) {
			t.Errorf("%q: %d %v, want %d", subject, n, ok, want)
		}
	}
}

func TestBitbucketTokenFromTheEnvironment(t *testing.T) {
	t.Setenv("BITBUCKET_TOKEN", "access")
	t.Setenv("BITBUCKET_EMAIL", "")
	t.Setenv("BITBUCKET_API_TOKEN", "api")
	if e, tok := DiscoverBitbucketToken(); e != "" || tok != "access" {
		t.Errorf("without an email: %q %q, want the access token", e, tok)
	}
	t.Setenv("BITBUCKET_EMAIL", "ada@example.com")
	if e, tok := DiscoverBitbucketToken(); e != "ada@example.com" || tok != "api" {
		t.Errorf("with an email: %q %q, want the API token", e, tok)
	}
	t.Setenv("BITBUCKET_API_TOKEN", "")
	if e, tok := DiscoverBitbucketToken(); e != "" || tok != "access" {
		t.Errorf("an email alone: %q %q", e, tok)
	}
}

func TestBitbucketPlacesADiscussionFromOneConsistentAnswer(t *testing.T) {
	// The list was read before a push moved the comment from line 3 to 5;
	// the comment's own answer, read after, says 5 in the new commit.
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case bbAPI + "/pullrequests/7/comments":
			_, _ = w.Write([]byte(`{"values":[{"id":1,"created_on":"2026-01-01T00:00:00Z","content":{"raw":"q?"},"user":{},
				"inline":{"path":"old.go","to":3}}]}`))
		case bbAPI + "/pullrequests/7/comments/1":
			_, _ = fmt.Fprintf(w, `{"inline":{"path":"new.go","to":5,"context_lines":"@@ -1,5 +1,5 @@\n a\n b\n c\n d\n e\n","src_rev":%q}}`, shortSHA)
		case bbAPI + "/commit/" + shortSHA:
			_, _ = fmt.Fprintf(w, `{"hash":%q}`, sha)
		}
	})
	cs, err := b.ReviewComments(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if c := cs[0]; c.Path != "new.go" || c.Line != 5 || c.CommitID != sha || !strings.HasSuffix(c.DiffHunk, " e\n") {
		t.Errorf("placed at %s:%d in %s with %q: lines and commit must come from the same answer", c.Path, c.Line, c.CommitID, c.DiffHunk)
	}
}

func TestBitbucketPagesThroughACommitsPullRequests(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == bbAPI+"/commit/"+sha+"/pullrequests" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(`{"next":"more","values":[{"id":8,"links":{"html":{"href":"https://bitbucket.org/evil/fork/pull-requests/8"}}}]}`))
		case r.URL.Path == bbAPI+"/commit/"+sha+"/pullrequests" && r.URL.Query().Get("page") == "2":
			_, _ = fmt.Fprintf(w, `{"values":[{"id":7,"links":{"html":{"href":"%s/pull-requests/7"}}}]}`, bbPage)
		case r.URL.Path == bbAPI+"/pullrequests/7":
			_, _ = w.Write([]byte(bbPullJSON("MERGED")))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	prs, err := b.PullRequestsForCommit(context.Background(), sha)
	if err != nil || len(prs) != 1 || prs[0].Number != 7 {
		t.Errorf("prs = %+v, %v: the pull request on the second page is missed", prs, err)
	}
}

func TestBitbucketKeepsTheAccountOfEachComment(t *testing.T) {
	b, _ := newTestBitbucket(t, BitbucketConfig{}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"values":[{"id":1,"created_on":"2026-01-01T00:00:00Z","content":{"raw":"why?"},
			"user":{"nickname":"alex","account_id":"acc-1"},"inline":{"path":"a.go","to":null,"from":2}}]}`))
	})
	cs, err := b.ReviewComments(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if cs[0].Author != "alex" || cs[0].AuthorID != "acc-1" {
		t.Errorf("author %q, account %q", cs[0].Author, cs[0].AuthorID)
	}
}
