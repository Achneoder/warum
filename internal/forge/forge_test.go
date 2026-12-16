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
	"time"
)

func TestParseRemote(t *testing.T) {
	ok := map[string]Repo{
		"https://github.com/Achneoder/warum.git":      {"github.com", "Achneoder", "warum"},
		"https://github.com/Achneoder/warum":          {"github.com", "Achneoder", "warum"},
		"https://token@GitHub.com/a/b.git/":           {"github.com", "a", "b"},
		"git@github.com:a/b.git":                      {"github.com", "a", "b"},
		"ssh://git@github.com:22/a/my.repo.git":       {"github.com", "a", "my.repo"},
		"git@gitlab.example.com:group/project.git":    {"gitlab.example.com", "group", "project"},
		"  https://github.com/owner-1/name_2.git  \n": {"github.com", "owner-1", "name_2"},
	}
	for raw, want := range ok {
		got, err := ParseRemote(raw)
		if err != nil || got != want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	bad := []string{
		"",
		"/local/path/repo",
		"../relative/repo",
		"https://github.com/only-owner",
		"https://github.com/a/b/c",
		"https://github.com/../b",
		"https://github.com/a/%2e%2e",
		"https://github.com/a/b?x=1#frag/../../evil",
		"git@github.com:a/b c.git",
		"file:///srv/repo.git",
		"git@evil.example;echo hacked:acme/shop.git",
		"git@evil.example$(id):acme/shop.git",
	}
	for _, raw := range bad {
		if got, err := ParseRemote(raw); err == nil {
			t.Errorf("ParseRemote(%q) accepted as %+v", raw, got)
		}
	}
}

func TestPullNumberFromSubject(t *testing.T) {
	cases := map[string]int{
		"Merge pull request #12 from a/b":          12,
		"fix(billing): round per line item (#412)": 412,
		"fix: something (#7)  ":                    7,
		"fix: mentions #12 in the middle":          0,
		"Revert \"x (#5)\"":                        0,
	}
	for subject, want := range cases {
		got, ok := PullNumberFromSubject(subject)
		if got != want || ok != (want > 0) {
			t.Errorf("%q → %d, %v; want %d", subject, got, ok, want)
		}
	}
}

func TestFindRefsOnlyReturnsReferencesIntoTheSameRepository(t *testing.T) {
	repo := Repo{Host: "github.com", Owner: "acme", Name: "shop"}
	text := strings.Join([]string{
		"Fixes #398 and refs #12.",
		"See acme/shop#55 and other/repo#66 and acme/shop-fork#67.",
		"https://github.com/acme/shop/issues/77 https://github.com/evil/shop/pull/88",
		"Color &#123; word#99 path/#98 ##97",
		"<!-- template: closes #96 -->",
		"Resolves: #12",
	}, "\n")
	got := FindRefs(text, repo)
	want := []Ref{{398, true, 0}, {12, true, 0}, {55, false, 0}, {77, false, 0}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("FindRefs = %v\nwant       %v", got, want)
	}
}

func TestFindRefsMatchesRepositoryCaseInsensitively(t *testing.T) {
	got := FindRefs("ACME/Shop#5", Repo{Owner: "acme", Name: "shop"})
	if len(got) != 1 || got[0].Number != 5 {
		t.Errorf("got %v", got)
	}
}

type memCache struct{ m map[string][]byte }

func (c *memCache) Get(key string, _ time.Duration) ([]byte, bool) { b, ok := c.m[key]; return b, ok }
func (c *memCache) Put(key string, b []byte) error                 { c.m[key] = b; return nil }

func newTestGitHub(t *testing.T, token string, cache Cache, h http.HandlerFunc) (*GitHub, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	gh, err := NewGitHub(GitHubConfig{Repo: Repo{"github.com", "acme", "shop"}, Token: token, Cache: cache, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return gh, &hits
}

const sha = "0123456789abcdef0123456789abcdef01234567"

func TestGitHubSendsTheTokenAndQueriesOnlyItsRepository(t *testing.T) {
	var auth, path string
	gh, _ := newTestGitHub(t, "s3cret", nil, func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte(`[{"number":5,"title":"t","merged_at":"2026-01-01T00:00:00Z","user":{"login":"ada"}}]`))
	})
	prs, err := gh.PullRequestsForCommit(context.Background(), sha)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer s3cret" {
		t.Errorf("Authorization = %q", auth)
	}
	if path != "/repos/acme/shop/commits/"+sha+"/pulls" {
		t.Errorf("path = %q", path)
	}
	if len(prs) != 1 || prs[0].State != "merged" || prs[0].Author != "ada" {
		t.Errorf("prs = %+v", prs)
	}
}

func TestGitHubSendsNoAuthorizationHeaderWithoutToken(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		if v, ok := r.Header["Authorization"]; ok {
			t.Errorf("Authorization sent without a token: %q", v)
		}
		_, _ = w.Write([]byte(`[]`))
	})
	if _, err := gh.PullRequestsForCommit(context.Background(), sha); err != nil {
		t.Fatal(err)
	}
}

func TestNewGitHubRefusesOtherHostsSoTheTokenNeverLeaves(t *testing.T) {
	for _, host := range []string{"github.com.evil.example", "evil.example", "gitlab.com", ""} {
		if _, err := NewGitHub(GitHubConfig{Repo: Repo{host, "acme", "shop"}, Token: "s3cret"}); !errors.Is(err, ErrUnsupportedHost) {
			t.Errorf("host %q: err = %v", host, err)
		}
	}
	if _, err := NewGitHub(GitHubConfig{Repo: Repo{"github.com", "../x", "shop"}}); err == nil {
		t.Error("accepted an owner that would escape the API path")
	}
}

func TestGitHubRejectsMalformedCommitsBeforeAnyRequest(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(http.ResponseWriter, *http.Request) {})
	for _, bad := range []string{"../../user", "HEAD", "abc/def", ""} {
		if _, err := gh.PullRequestsForCommit(context.Background(), bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if *hits != 0 {
		t.Errorf("%d requests sent for malformed input", *hits)
	}
}

func TestGitHubExplainsNotFoundWithoutToken(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	})
	_, err := gh.PullRequest(context.Background(), 1)
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "gh auth login") {
		t.Errorf("err = %v", err)
	}
}

func TestGitHubReportsRateLimits(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	})
	if _, err := gh.Issue(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("err = %v", err)
	}
}

func TestGitHubPagesThroughReviewComments(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		n := perPage
		if r.URL.Query().Get("page") == "2" {
			n = 1
		}
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"id":%d,"path":"a.go","line":3,"body":"b","user":{"login":"x"}}`, i+1)
		}
		_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
	})
	cs, err := gh.ReviewComments(context.Background(), 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != perPage+1 || *hits != 2 {
		t.Errorf("got %d comments in %d requests", len(cs), *hits)
	}
}

func TestGitHubServesRepeatedQuestionsFromTheCache(t *testing.T) {
	cache := &memCache{m: map[string][]byte{}}
	gh, hits := newTestGitHub(t, "", cache, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"number":3,"title":"cached","state":"open"}`))
	})
	for i := 0; i < 3; i++ {
		is, err := gh.Issue(context.Background(), 3)
		if err != nil || is.Title != "cached" {
			t.Fatalf("issue = %+v, %v", is, err)
		}
	}
	if *hits != 1 {
		t.Errorf("%d requests, want 1", *hits)
	}
}

func TestGitHubCachesNoPullRequestYetUnderAShortLivedKey(t *testing.T) {
	cache := &memCache{m: map[string][]byte{}}
	gh, _ := newTestGitHub(t, "", cache, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	if _, err := gh.PullRequestsForCommit(context.Background(), sha); err != nil {
		t.Fatal(err)
	}
	for k := range cache.m {
		if !strings.HasSuffix(k, "#empty") {
			t.Errorf("empty result cached under long-lived key %q", k)
		}
	}
}

func TestGitHubDoesNotCacheErrors(t *testing.T) {
	cache := &memCache{m: map[string][]byte{}}
	gh, _ := newTestGitHub(t, "", cache, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, _ = gh.Issue(context.Background(), 3)
	if len(cache.m) != 0 {
		t.Errorf("error response cached: %v", cache.m)
	}
}

func TestGitHubReadsWhereAReviewCommentIsAndWhoWroteIt(t *testing.T) {
	sha := strings.Repeat("a", 40)
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"id":1,"path":"a.go","line":5,"start_line":3,"original_line":7,"original_start_line":6,
			"commit_id":%q,"original_commit_id":"--upload-pack=evil","side":"RIGHT","body":"b","user":{"login":"Copilot","type":"Bot"},"subject_type":"line"},
			{"id":2,"path":"a.go","line":null,"body":"c","user":{"login":"ada","type":"User"}},
			{"id":3,"path":"a.go","line":null,"original_line":null,"body":"d","user":{"login":"ada","type":"User"},"subject_type":"file"}]`, sha)
	})
	cs, err := gh.ReviewComments(context.Background(), 9)
	if err != nil || len(cs) != 3 {
		t.Fatalf("%v %+v", err, cs)
	}
	c := cs[0]
	if c.Line != 5 || c.StartLine != 3 || c.OriginalLine != 7 || c.OriginalStartLine != 6 || c.Side != "RIGHT" || !c.AuthorIsBot {
		t.Errorf("comment = %+v", c)
	}
	if c.CommitID != sha || c.OriginalCommitID != "" {
		t.Errorf("commits = %q, %q: only full commit names may pass", c.CommitID, c.OriginalCommitID)
	}
	if cs[1].Line != 0 || cs[1].AuthorIsBot {
		t.Errorf("outdated comment by a person = %+v", cs[1])
	}
	if c.OnFile || cs[1].OnFile || !cs[2].OnFile {
		t.Errorf("on the file: %v, %v, %v; want only the comment GitHub says is on the file", c.OnFile, cs[1].OnFile, cs[2].OnFile)
	}
}
