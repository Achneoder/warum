package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var giteaRepo = Repo{Host: "git.example.com", Owner: "acme", Name: "shop"}

const giteaPage = "https://git.example.com/acme/shop"

func newTestGitea(t *testing.T, token string, h http.HandlerFunc) *Gitea {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g, err := NewGitea(GiteaConfig{Repo: giteaRepo, Token: token, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNewGiteaRefusesWhatCouldAlterTheURL(t *testing.T) {
	for _, r := range []Repo{
		{"git.example.com:3000", "acme", "shop"},
		{"localhost", "acme", "shop"},
		{"git.example.com", "acme/sub", "shop"},
		{"git.example.com", "..", "shop"},
		{"git.example.com", "acme", ""},
	} {
		if _, err := NewGitea(GiteaConfig{Repo: r, Token: "s3cret"}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	g, err := NewGitea(GiteaConfig{Repo: giteaRepo})
	if err != nil || g.base != "https://git.example.com/api/v1" {
		t.Errorf("base = %q, %v", g.base, err)
	}
}

func TestGiteaFindsThePullRequestThatMergedACommit(t *testing.T) {
	var auth, path string
	g := newTestGitea(t, "s3cret", func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_, _ = fmt.Fprintf(w, `{"number":7,"title":"Round per line","state":"closed","merged":true,
			"merged_at":"2026-01-01T00:00:00Z","html_url":"%s/pulls/7","user":{"login":"ada"}}`, giteaPage)
	})
	prs, err := g.PullRequestsForCommit(context.Background(), sha)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "token s3cret" || path != "/repos/acme/shop/commits/"+sha+"/pull" {
		t.Errorf("Authorization %q, path %q", auth, path)
	}
	if len(prs) != 1 || prs[0].Number != 7 || prs[0].Ref != "#7" || prs[0].State != "merged" || prs[0].Author != "ada" {
		t.Errorf("prs = %+v", prs)
	}
}

func TestGiteaTellsNoPullRequestFromNoAccess(t *testing.T) {
	repoVisible := true
	g := newTestGitea(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/shop" && repoVisible {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	})
	if prs, err := g.PullRequestsForCommit(context.Background(), sha); err != nil || len(prs) != 0 {
		t.Errorf("pushed directly: %v, %v", prs, err)
	}
	repoVisible = false
	if _, err := g.PullRequestsForCommit(context.Background(), sha); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "GITEA_HOST=git.example.com") {
		t.Errorf("private repository: %v", err)
	}
}

func TestGiteaAdmitsOnlyObjectsOfItsRepository(t *testing.T) {
	g := newTestGitea(t, "", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"number":7,"html_url":"https://git.example.com/fork/shop/pulls/7"}`))
	})
	if prs, err := g.PullRequestsForCommit(context.Background(), sha); err != nil || len(prs) != 0 {
		t.Errorf("a fork's pull request: %v, %v", prs, err)
	}
	if _, err := g.PullRequest(context.Background(), 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("pull request: %v", err)
	}
	if _, err := g.Issue(context.Background(), 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("issue: %v", err)
	}
}

func TestGiteaReadsReviewCommentsAsDiscussions(t *testing.T) {
	var commentReads int32
	g := newTestGitea(t, "", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/acme/shop/pulls/7/reviews" && r.URL.Query().Get("page") == "1":
			// This instance lists 20 per page, whatever is asked for.
			var page []string
			for i := 1; i <= 20; i++ {
				count := 0
				if i == 1 {
					count = 2
				}
				page = append(page, fmt.Sprintf(`{"id":%d,"comments_count":%d,"commit_id":"%s"}`, i, count, sha))
			}
			w.Header().Set("X-Total-Count", "21")
			_, _ = w.Write([]byte("[" + strings.Join(page, ",") + "]"))
		case r.URL.Path == "/repos/acme/shop/pulls/7/reviews" && r.URL.Query().Get("page") == "2":
			w.Header().Set("X-Total-Count", "21")
			_, _ = w.Write([]byte(`[{"id":99,"comments_count":2,"commit_id":"short"}]`))
		case r.URL.Path == "/repos/acme/shop/pulls/7/reviews/1/comments":
			atomic.AddInt32(&commentReads, 1)
			_, _ = fmt.Fprintf(w, `[
			 {"id":10,"body":"Why per line?","user":{"login":"rev"},"created_at":"2026-01-01T00:00:00Z","path":"src/total.ts",
			  "commit_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","diff_hunk":"@@ -1 +1 @@\n+x","position":12,"original_position":0,"html_url":"%[2]s/pulls/7#issuecomment-10"},
			 {"id":11,"body":"gone?","user":{"login":"rev"},"created_at":"2026-01-01T00:01:00Z","path":"src/total.ts",
			  "position":0,"original_position":12}]`, sha, giteaPage)
		case r.URL.Path == "/repos/acme/shop/pulls/7/reviews/99/comments":
			atomic.AddInt32(&commentReads, 1)
			_, _ = w.Write([]byte(`[
			 {"id":20,"body":"The tax authority rounds per line.","user":{"login":"dev"},"created_at":"2026-01-01T01:00:00Z","path":"src/total.ts","position":12},
			 {"id":21,"body":"Noted.","user":{"login":"ci","type":"Bot"},"created_at":"2026-01-01T02:00:00Z","path":"src/total.ts","position":12}]`))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	})
	cs, err := g.ReviewComments(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if commentReads != 2 {
		t.Errorf("read comments of %d reviews, want only the 2 that have some, on both pages", commentReads)
	}
	if len(cs) != 4 {
		t.Fatalf("comments = %+v", cs)
	}
	// A comment's own commit_id is git blame's; its line refers to the
	// head the review saw.
	root, left, reply, bot := cs[0], cs[1], cs[2], cs[3]
	if root.ID != 10 || root.InReplyTo != 0 || root.Side != "RIGHT" || root.Line != 12 || root.OriginalLine != 12 ||
		root.CommitID != sha || root.OriginalCommitID != sha || root.DiffHunk == "" || root.Author != "rev" {
		t.Errorf("root = %+v", root)
	}
	// The old side's line 12 is another place than the new side's.
	if left.ID != 11 || left.InReplyTo != 0 || left.Side != "LEFT" {
		t.Errorf("comment on a removed line = %+v", left)
	}
	// The line numbers of review 99 refer to no full commit name.
	if reply.ID != 20 || reply.InReplyTo != 10 || reply.AuthorIsBot || reply.CommitID != "" {
		t.Errorf("reply = %+v", reply)
	}
	if bot.InReplyTo != 10 || !bot.AuthorIsBot {
		t.Errorf("bot = %+v", bot)
	}
}

func TestGiteaReadsIssuesAndPullRequestsAsIssues(t *testing.T) {
	g := newTestGitea(t, "", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/issues/3") {
			_, _ = fmt.Fprintf(w, `{"number":3,"title":"Totals are off","state":"closed","html_url":"%s/issues/3"}`, giteaPage)
			return
		}
		_, _ = fmt.Fprintf(w, `{"number":4,"title":"Fix","state":"closed","html_url":"%s/pulls/4","pull_request":{}}`, giteaPage)
	})
	if is, err := g.Issue(context.Background(), 3); err != nil || is.IsPullRequest || is.Title != "Totals are off" {
		t.Errorf("issue: %+v, %v", is, err)
	}
	if is, err := g.Issue(context.Background(), 4); err != nil || !is.IsPullRequest {
		t.Errorf("pull request: %+v, %v", is, err)
	}
}

func TestGiteaRecognisesItsMergeCommitsAndLinks(t *testing.T) {
	g := newTestGitea(t, "", func(http.ResponseWriter, *http.Request) {})
	for subject, want := range map[string]int{
		"Merge pull request 'Round per line (#3)' (#12) from ada/round into main": 12,
		"Round per line (#13)":             13,
		"Merge branch 'main' into feature": 0,
	} {
		if got, ok := g.PullNumberFromCommit(subject, subject); got != want || ok != (want > 0) {
			t.Errorf("%q: %d, %v; want %d", subject, got, ok, want)
		}
	}
	text := "See " + giteaPage + "/pulls/5 and " + giteaPage + "/issues/6, not https://github.com/acme/shop/issues/7 or https://git.example.com/evil/shop/issues/8."
	got := g.Refs(text)
	if fmt.Sprint(got) != fmt.Sprint([]Ref{{5, false, IssueOrPull}, {6, false, IssueOrPull}}) {
		t.Errorf("Refs = %v", got)
	}
	if u := g.CommitURL(sha); u != giteaPage+"/commit/"+sha {
		t.Errorf("CommitURL = %q", u)
	}
}

func TestGiteaTokensGoOnlyToTheHostTheUserNamed(t *testing.T) {
	t.Setenv("GITEA_TOKEN", "gitea-s3cret")
	t.Setenv("GITEA_HOST", "")
	t.Setenv("FORGEJO_TOKEN", "forgejo-s3cret")
	t.Setenv("FORGEJO_HOST", "https://codeberg.org")
	if got := DiscoverGiteaToken("gitea.com"); got != "" {
		t.Errorf("a token without a host went to gitea.com: %q", got)
	}
	if got := DiscoverGiteaToken("codeberg.org"); got != "forgejo-s3cret" {
		t.Errorf("codeberg.org: %q", got)
	}
	t.Setenv("GITEA_HOST", "git.example.com")
	if got := DiscoverGiteaToken("git.example.com"); got != "gitea-s3cret" {
		t.Errorf("git.example.com: %q", got)
	}
	if got := DiscoverGiteaToken("git.example.com.evil.example"); got != "" {
		t.Errorf("a look-alike host got %q", got)
	}
}

func TestGiteaReadsReviewsUntilTheTotalEvenPastShortPages(t *testing.T) {
	var pages int32
	g := newTestGitea(t, "", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&pages, 1)
		w.Header().Set("X-Total-Count", "3")
		switch r.URL.Query().Get("page") {
		case "1": // a full page, one of it someone's pending review, hidden
			_, _ = w.Write([]byte(`[{"id":1}]`))
		case "2":
			_, _ = w.Write([]byte(`[{"id":2},{"id":3}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	})
	if _, err := g.ReviewComments(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if pages != 2 {
		t.Errorf("read %d pages, want 2", pages)
	}
}

func TestGiteaAsksAboutAccessAfreshEachTime(t *testing.T) {
	visible := true
	cache := &memCache{m: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/shop" && visible {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	g, err := NewGitea(GiteaConfig{Repo: giteaRepo, Cache: cache, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.PullRequestsForCommit(context.Background(), sha); err != nil {
		t.Fatal(err)
	}
	visible = false // the repository went private
	if _, err := g.PullRequestsForCommit(context.Background(), sha); !errors.Is(err, ErrNotFound) {
		t.Errorf("after access ended: %v, want not found", err)
	}
}
