package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestValidFilePathRefusesWhatCouldLeaveTheRepository(t *testing.T) {
	for _, p := range []string{"src/billing.ts", "a b/c.go", "docs/ünïcode.md", ".github/workflows/ci.yml"} {
		if !validFilePath(p) {
			t.Errorf("validFilePath(%q) = false", p)
		}
	}
	for _, p := range []string{"", "/etc/passwd", "../secrets", "a/../../b", "a/./b", "a//b", "a/", `a\b`, "a?ref=main", "a#x", "a\x00b"} {
		if validFilePath(p) {
			t.Errorf("validFilePath(%q) = true", p)
		}
	}
}

func TestGitHubReadsAFileAsItWasInACommit(t *testing.T) {
	var path, query string
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.EscapedPath(), r.URL.RawQuery
		enc := base64.StdEncoding.EncodeToString([]byte("line one\nline two\n"))
		_, _ = w.Write([]byte(`{"type":"file","path":"src/50% off.ts","encoding":"base64","content":"` + enc[:8] + `\n` + enc[8:] + `"}`))
	})
	got, err := gh.FileAt(context.Background(), sha, "src/50% off.ts")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "line one\nline two\n" {
		t.Errorf("FileAt = %q", got)
	}
	if path != "/repos/acme/shop/contents/src/50%25%20off.ts" || query != "ref="+sha {
		t.Errorf("requested %s?%s", path, query)
	}
}

func TestGitHubReadsNoFileItCannotNameSafely(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"type":"submodule","encoding":"base64","content":""}`))
	})
	ctx := context.Background()
	for _, c := range [][2]string{{"main", "a.go"}, {sha, "../a.go"}, {sha, "a.go?ref=main"}, {sha, ""}} {
		if _, err := gh.FileAt(ctx, c[0], c[1]); err == nil {
			t.Errorf("FileAt(%q, %q) accepted", c[0], c[1])
		}
	}
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Errorf("%d requests for invalid files", n)
	}
	if _, err := gh.FileAt(ctx, sha, "src"); err == nil {
		t.Error("a submodule was read as a file")
	}
}

func TestGitHubReadsNoFileALinkPointsTo(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		// GitHub's answer for src/link.ts, a symbolic link to config/secret.ts
		_, _ = w.Write([]byte(`{"type":"file","path":"config/secret.ts","encoding":"base64","content":"c2VjcmV0"}`))
	})
	if got, err := gh.FileAt(context.Background(), sha, "src/link.ts"); err == nil {
		t.Errorf("read %q through a link", got)
	}
}

func TestFilesAboveTheLimitAreNeitherReadNorCached(t *testing.T) {
	big := strings.Repeat("x", MaxFileSize+1)
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"type":"file","path":"big.txt","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte(big)) + `"}`))
	})
	if _, err := gh.FileAt(context.Background(), sha, "big.txt"); !errors.Is(err, ErrFileTooLarge) {
		t.Errorf("GitHub: %v", err)
	}
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(big + strings.Repeat("y", 4<<20)))
	})
	cache := &memCache{m: map[string][]byte{}}
	gl.cache = cache
	if _, err := gl.FileAt(context.Background(), sha, "big.txt"); !errors.Is(err, ErrFileTooLarge) {
		t.Errorf("GitLab: %v", err)
	}
	if len(cache.m) != 0 {
		t.Error("an oversized file was cached")
	}
	// An oversized entry already in the cache is not served.
	gl2 := newTestGitLab(t, "", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("small\n")) })
	gl2.cache = cache
	cache.m[gl2.base+gl2.projectPath("/repository/files/big.txt/raw?ref="+sha)] = []byte(big)
	if got, err := gl2.FileAt(context.Background(), sha, "big.txt"); err != nil || string(got) != "small\n" {
		t.Errorf("served %d bytes from the cache, %v", len(got), err)
	}
}

func TestGitHubKnowsAPullRequestsLastCommitAndOnlyARealMergeCommit(t *testing.T) {
	const head, merge = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		at := `"2026-01-01T00:00:00Z"`
		if r.URL.Path == "/repos/acme/shop/pulls/2" {
			at = `null` // open: merge_commit_sha is a test merge
		}
		_, _ = w.Write([]byte(`{"number":1,"title":"t","merged_at":` + at + `,"head":{"sha":"` + head + `"},"merge_commit_sha":"` + merge + `","user":{"login":"ada"}}`))
	})
	p, err := gh.PullRequest(context.Background(), 1)
	if err != nil || p.Head != head || p.MergeCommit != merge {
		t.Errorf("merged: %+v, %v", p, err)
	}
	p, err = gh.PullRequest(context.Background(), 2)
	if err != nil || p.Head != head || p.MergeCommit != "" {
		t.Errorf("open: %+v, %v; a test merge was taken for the merge commit", p, err)
	}
}

func TestGitHubNamesTheBranchAPullRequestCameFromOnlyIfItIsInTheSameRepository(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		head := `{"repo":{"id":1}}` // same repository
		switch r.URL.Path {
		case "/repos/acme/shop/pulls/2":
			head = `{"repo":{"id":2}}` // a fork
		case "/repos/acme/shop/pulls/3":
			head = `{"repo":null}` // a deleted fork
		}
		head = strings.Replace(head, "{", `{"ref":"feature/billing",`, 1)
		_, _ = w.Write([]byte(`{"number":1,"title":"t","head":` + head + `,"base":{"ref":"main","repo":{"id":1}},"user":{"login":"ada"}}`))
	})
	for n, want := range map[int]string{1: "feature/billing", 2: "", 3: ""} {
		p, err := gh.PullRequest(context.Background(), n)
		if err != nil || p.Base != "main" || p.Branch != want {
			t.Errorf("#%d: base %q, branch %q, %v; want branch %q", n, p.Base, p.Branch, err, want)
		}
	}
}

func TestGitLabReadsAFileAsItWasInACommit(t *testing.T) {
	var path, query string
	gl := newTestGitLab(t, "", func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.EscapedPath(), r.URL.RawQuery
		_, _ = w.Write([]byte("line one\n"))
	})
	got, err := gl.FileAt(context.Background(), sha, "src/billing.ts")
	if err != nil || string(got) != "line one\n" {
		t.Fatalf("FileAt = %q, %v", got, err)
	}
	if path != "/projects/acme%2Fbackend%2Fshop/repository/files/src%2Fbilling.ts/raw" || query != "ref="+sha {
		t.Errorf("requested %s?%s", path, query)
	}
	for _, c := range [][2]string{{"main", "a.go"}, {sha, "../a.go"}, {sha, "a.go?ref=main"}} {
		if _, err := gl.FileAt(context.Background(), c[0], c[1]); err == nil {
			t.Errorf("FileAt(%q, %q) accepted", c[0], c[1])
		}
	}
}

func TestGitLabKnowsAMergeRequestsLastCommitAndWhatLandedIt(t *testing.T) {
	const head, merge, squash = "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222", "3333333333333333333333333333333333333333"
	tests := []struct {
		name, json, wantMerge string
	}{
		{"merged with a merge commit", `"state":"merged","merge_commit_sha":"` + merge + `","squash_commit_sha":"` + squash + `"`, merge},
		{"squashed without one", `"state":"merged","merge_commit_sha":null,"squash_commit_sha":"` + squash + `"`, squash},
		{"still open", `"state":"opened","merge_commit_sha":"` + merge + `"`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var m glMergeRequest
			if err := json.Unmarshal([]byte(`{"iid":3,"sha":"`+head+`",`+tt.json+`}`), &m); err != nil {
				t.Fatal(err)
			}
			p := m.convert()
			if p.Head != head || p.MergeCommit != tt.wantMerge {
				t.Errorf("Head %q MergeCommit %q; want %q", p.Head, p.MergeCommit, tt.wantMerge)
			}
		})
	}
}
