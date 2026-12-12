package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

var shopRepo = Repo{Host: "gitlab.example.com", Owner: "acme/backend", Name: "shop"}

const projectPage = "https://gitlab.example.com/acme/backend/shop"

func newTestGitLab(t *testing.T, token string, h http.HandlerFunc) *GitLab {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	gl, err := NewGitLab(GitLabConfig{Repo: shopRepo, Token: token, BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return gl
}

func TestParseRemoteKeepsGitLabSubgroups(t *testing.T) {
	for raw, want := range map[string]Repo{
		"git@gitlab.example.com:acme/backend/shop.git":        shopRepo,
		"https://gitlab.example.com/acme/backend/shop.git":    shopRepo,
		"ssh://git@GitLab.Example.com:2222/acme/backend/shop": shopRepo,
		"https://gitlab.com/acme/shop.git":                    {"gitlab.com", "acme", "shop"},
	} {
		if got, err := ParseRemote(raw); err != nil || got != want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	deep := "https://gitlab.com/" + strings.Repeat("g/", maxNamespaceDepth+1) + "shop"
	for _, raw := range []string{deep, "https://gitlab.com/acme/../shop", "https://gitlab.com/acme//shop"} {
		if got, err := ParseRemote(raw); err == nil {
			t.Errorf("ParseRemote(%q) accepted as %+v", raw, got)
		}
	}
}

func TestNewGitLabRefusesWhatCouldAlterTheURL(t *testing.T) {
	for _, r := range []Repo{
		{"gitlab.example.com:8080", "acme", "shop"},
		{"user@gitlab.example.com", "acme", "shop"},
		{"gitlab.example.com/evil", "acme", "shop"},
		{"localhost", "acme", "shop"},
		{"", "acme", "shop"},
		{"gitlab.com", "acme/..", "shop"},
		{"gitlab.com", "", "shop"},
		{"gitlab.com", "acme", "sh?op"},
	} {
		if _, err := NewGitLab(GitLabConfig{Repo: r, Token: "s3cret"}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	gl, err := NewGitLab(GitLabConfig{Repo: shopRepo})
	if err != nil || gl.base != "https://gitlab.example.com/api/v4" {
		t.Errorf("base = %q, %v", gl.base, err)
	}
}

func TestGitLabSendsTheTokenAndListsOnlyItsOwnMergeRequests(t *testing.T) {
	var auth, path string
	gl := newTestGitLab(t, "glpat-s3cret", func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.EscapedPath()
		_, _ = fmt.Fprintf(w, `[
			{"iid":5,"title":"Round per line","state":"merged","merged_at":"2026-01-01T00:00:00Z","web_url":"%s/-/merge_requests/5","author":{"username":"ada"}},
			{"iid":9,"title":"from a fork","state":"opened","web_url":"https://gitlab.example.com/evil/shop/-/merge_requests/9"}]`, projectPage)
	})
	prs, err := gl.PullRequestsForCommit(context.Background(), sha)
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer glpat-s3cret" {
		t.Errorf("Authorization = %q", auth)
	}
	if path != "/projects/acme%2Fbackend%2Fshop/repository/commits/"+sha+"/merge_requests" {
		t.Errorf("path = %q", path)
	}
	if len(prs) != 1 || prs[0].Number != 5 || prs[0].State != "merged" || prs[0].Author != "ada" {
		t.Errorf("prs = %+v", prs)
	}
}

func TestGitLabReadsDiscussionsOnLines(t *testing.T) {
	var fileReads int32
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.EscapedPath() == "/projects/acme%2Fbackend%2Fshop/repository/files/src%2Ftotal.ts/raw" && r.URL.Query().Get("ref") == sha:
			atomic.AddInt32(&fileReads, 1)
			_, _ = w.Write([]byte(strings.Repeat("// header\r\n", 8) + "a\nb\nc\nd\n"))
		case strings.HasSuffix(r.URL.Path, "/merge_requests/5"):
			_, _ = fmt.Fprintf(w, `{"iid":5,"title":"t","state":"merged","web_url":"%s/-/merge_requests/5"}`, projectPage)
		case strings.HasSuffix(r.URL.Path, "/merge_requests/5/discussions"):
			_, _ = fmt.Fprintf(w, `[
			 {"notes":[
			  {"id":100,"type":"DiffNote","body":"Why per line?","author":{"username":"rev"},"created_at":"2026-01-01T00:00:00Z",
			   "position":{"head_sha":"%[1]s","new_path":"src/total.ts","position_type":"text","new_line":12,"old_line":null,
			     "line_range":{"start":{"new_line":10},"end":{"new_line":12}}}},
			  {"id":101,"system":true,"body":"changed this line in version 2","author":{"username":"rev"}},
			  {"id":102,"type":"DiffNote","body":"The tax authority rounds per line.","author":{"username":"dev"},"created_at":"2026-01-01T01:00:00Z"},
			  {"id":103,"body":"Noted.","author":{"username":"project_7_bot_3f2a"},"created_at":"2026-01-01T02:00:00Z"}]},
			 {"notes":[{"id":200,"body":"general comment","author":{"username":"rev"}}]},
			 {"notes":[{"id":250,"type":"DiffNote","body":"and here?","author":{"username":"rev"},
			   "position":{"head_sha":"%[1]s","new_path":"src/total.ts","position_type":"text","new_line":9}}]},
			 {"notes":[{"id":300,"type":"DiffNote","body":"gone?","author":{"username":"rev"},
			   "position":{"head_sha":"HEAD~1","new_path":"src/old.ts","position_type":"text","new_line":null,"old_line":4}}]},
			 {"notes":[{"id":400,"type":"DiffNote","body":"image","author":{"username":"rev"},
			   "position":{"head_sha":"%[1]s","new_path":"logo.png","position_type":"image"}}]}]`, sha)
		default:
			http.NotFound(w, r)
		}
	})
	cs, err := gl.ReviewComments(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 5 {
		t.Fatalf("comments = %+v", cs)
	}
	root, reply, bot, other, left := cs[0], cs[1], cs[2], cs[3], cs[4]
	// The hunk shows the commented lines (10-12) and three above, as
	// GitHub's does; a file read once serves every discussion on it.
	if want := "@@ -0,0 +7,6 @@\n+// header\n+// header\n+a\n+b\n+c\n+d"; root.DiffHunk != want {
		t.Errorf("hunk = %q, want %q", root.DiffHunk, want)
	}
	if other.ID != 250 || !strings.HasSuffix(other.DiffHunk, "+a") || fileReads != 1 {
		t.Errorf("second discussion on the file: %+v, %d reads", other, fileReads)
	}
	if left.DiffHunk != "" || reply.DiffHunk != "" {
		t.Error("a hunk was made for a reply or a removed line")
	}
	if root.ID != 100 || root.Path != "src/total.ts" || root.Side != "RIGHT" || root.StartLine != 10 || root.Line != 12 ||
		root.CommitID != sha || root.OriginalLine != 12 || root.OriginalStartLine != 10 || root.OriginalCommitID != sha ||
		root.URL != projectPage+"/-/merge_requests/5#note_100" || root.Author != "rev" || root.InReplyTo != 0 {
		t.Errorf("root = %+v", root)
	}
	if reply.ID != 102 || reply.InReplyTo != 100 || reply.Author != "dev" || reply.AuthorIsBot || reply.Path != "src/total.ts" {
		t.Errorf("reply = %+v", reply)
	}
	if bot.ID != 103 || !bot.AuthorIsBot {
		t.Errorf("bot = %+v", bot)
	}
	if left.ID != 300 || left.Side != "LEFT" || left.CommitID != "" {
		t.Errorf("comment on a removed line = %+v", left)
	}
}

func TestGitLabFindsTheMergingRequestOnALaterPage(t *testing.T) {
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprintf(w, `[{"iid":500,"state":"merged","merged_at":"2026-01-01T00:00:00Z","web_url":"%s/-/merge_requests/500"}]`, projectPage)
			return
		}
		var page []string
		for i := 1; i <= perPage; i++ {
			page = append(page, fmt.Sprintf(`{"iid":%d,"state":"closed","web_url":"%s/-/merge_requests/%d"}`, i, projectPage, i))
		}
		_, _ = w.Write([]byte("[" + strings.Join(page, ",") + "]"))
	})
	prs, err := gl.PullRequestsForCommit(context.Background(), sha)
	if err != nil || len(prs) != perPage+1 || prs[perPage].Number != 500 || prs[perPage].MergedAt == nil {
		t.Errorf("%d merge requests, %v", len(prs), err)
	}
}

func TestGitLabAdmitsOnlyObjectsOfItsProject(t *testing.T) {
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"iid":3,"title":"elsewhere","web_url":"https://gitlab.example.com/other/shop/-/issues/3"}`))
	})
	if _, err := gl.Issue(context.Background(), 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("issue of another project: %v", err)
	}
	if _, err := gl.PullRequest(context.Background(), 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("merge request of another project: %v", err)
	}
}

func TestGitLabNeverFollowsARedirectWithTheToken(t *testing.T) {
	var elsewhere int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { atomic.AddInt32(&elsewhere, 1) }))
	t.Cleanup(other.Close)
	gl := newTestGitLab(t, "glpat-s3cret", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	})
	if _, err := gl.Issue(context.Background(), 1); err == nil {
		t.Error("a redirect was accepted")
	}
	if elsewhere != 0 {
		t.Error("the redirect was followed")
	}
}

func TestGitLabExplainsNotFoundAndLimits(t *testing.T) {
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/issues/") {
			http.Error(w, `{"message":"404 Project Not Found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if _, err := gl.Issue(context.Background(), 1); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "glab auth login --hostname gitlab.example.com") {
		t.Errorf("not found: %v", err)
	}
	if _, err := gl.PullRequest(context.Background(), 1); err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Errorf("limit: %v", err)
	}
}

func TestGitLabRefsTellIssuesFromMergeRequests(t *testing.T) {
	gl := newTestGitLab(t, "", func(http.ResponseWriter, *http.Request) {})
	text := strings.Join([]string{
		"Closes #12, see !34.",
		"Also acme/backend/shop#56 and acme/backend/shop!78, not acme/other#90 or other/acme/backend/shop#91.",
		projectPage + "/-/issues/13 " + projectPage + "/-/merge_requests/35",
		"https://gitlab.com/acme/backend/shop/-/issues/92 https://gitlab.example.com/evil/shop/-/issues/93",
		"word#94 path/#95 a!96 <!-- closes #97 -->",
	}, "\n")
	got := gl.Refs(text)
	want := []Ref{{12, true, IssueRef}, {34, false, PullRef}, {56, false, IssueRef}, {78, false, PullRef},
		{13, false, IssueRef}, {35, false, PullRef}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Refs = %v\nwant   %v", got, want)
	}
}

func TestGitLabRecognisesItsMergeCommits(t *testing.T) {
	gl := newTestGitLab(t, "", func(http.ResponseWriter, *http.Request) {})
	for msg, want := range map[string]int{
		"Merge branch 'round' into 'main'\n\nRound per line\n\nSee merge request acme/backend/shop!12": 12,
		"Merge branch 'x' into 'main'\n\nSee merge request evil/shop!13":                               0,
		"Round per line (!14)": 0,
	} {
		subject, _, _ := strings.Cut(msg, "\n")
		if got, ok := gl.PullNumberFromCommit(subject, msg); got != want || ok != (want > 0) {
			t.Errorf("%q: %d, %v; want %d", msg, got, ok, want)
		}
	}
	if got := gl.CommitURL(sha); got != projectPage+"/-/commit/"+sha {
		t.Errorf("CommitURL = %q", got)
	}
}

func TestGitLabTokensFromTheEnvironmentGoOnlyToTheirHost(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no glab
	t.Setenv("GITLAB_TOKEN", "glpat-env")
	t.Setenv("GITLAB_HOST", "")
	if got := DiscoverGitLabToken(context.Background(), "gitlab.com"); got != "glpat-env" {
		t.Errorf("gitlab.com: %q", got)
	}
	if got := DiscoverGitLabToken(context.Background(), "git.example.com"); got != "" {
		t.Errorf("a token meant for gitlab.com went to git.example.com")
	}
	t.Setenv("GITLAB_HOST", "https://Git.Example.com/")
	if got := DiscoverGitLabToken(context.Background(), "git.example.com"); got != "glpat-env" {
		t.Errorf("GITLAB_HOST's own host: %q", got)
	}
	if got := DiscoverGitLabToken(context.Background(), "gitlab.com"); got != "" {
		t.Errorf("a token meant for git.example.com went to gitlab.com")
	}
}

func TestGitLabTokenFromGlabIsTheOneStoredForTheHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as glab")
	}
	dir := t.TempDir()
	// The fake glab answers with what the environment would make it say,
	// or with the token it stored for the host asked about.
	script := "#!/bin/sh\nif [ -n \"$GITLAB_TOKEN$GITLAB_ACCESS_TOKEN$OAUTH_TOKEN\" ]; then echo leaked; exit 0; fi\n" +
		"[ \"$4 $5\" = \"--host git.example.com\" ] && echo glpat-stored\n"
	if err := os.WriteFile(filepath.Join(dir, "glab"), []byte(script), 0o700); err != nil { //nolint:gosec // an executable test script
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("GITLAB_TOKEN", "glpat-env")
	t.Setenv("GITLAB_HOST", "")
	if got := DiscoverGitLabToken(context.Background(), "git.example.com"); got != "glpat-stored" {
		t.Errorf("token = %q, want the one glab stored for the host", got)
	}
}

func TestGitLabSaysWhenItWantsATokenItWasNotGiven(t *testing.T) {
	for token, want := range map[string]string{"": "only with a token", "glpat-old": "rejected the token"} {
		gl := newTestGitLab(t, token, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"401 Unauthorized"}`, http.StatusUnauthorized)
		})
		if _, err := gl.Issue(context.Background(), 1); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("token %q: %v, want %q", token, err, want)
		}
	}
}
