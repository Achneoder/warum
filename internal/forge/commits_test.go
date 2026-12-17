package forge

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGitHubListsAPullRequestsCommitsPageByPageUpToTheLimit(t *testing.T) {
	var pages []string
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/shop/pulls/7/commits" {
			t.Errorf("path = %q", r.URL.Path)
		}
		pages = append(pages, r.URL.Query().Get("page"))
		items := make([]string, perPage)
		for i := range items {
			items[i] = fmt.Sprintf(`{"sha":"%040x","commit":{"message":"m%d\n\nbody"}}`, len(pages)*1000+i, i)
		}
		_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
	})
	cs, err := gh.PullRequestCommits(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != MaxPullCommits || strings.Join(pages, ",") != "1,2,3" {
		t.Errorf("got %d commits from pages %v", len(cs), pages)
	}
	if cs[0].SHA != fmt.Sprintf("%040x", 1000) || cs[0].Message != "m0\n\nbody" || cs[0].Subject() != "m0" {
		t.Errorf("first = %+v", cs[0])
	}
}

func TestGitHubReadsWhoWroteAPullRequestsCommitWhenAndWhetherItMerges(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"sha":"` + sha + `","commit":{"message":"a","author":{"name":"Grace","date":"2026-03-04T05:06:07Z"}},"parents":[{"sha":"1"}]},` +
			`{"sha":"` + strings.Repeat("b", 40) + `","commit":{"message":"Merge"},"parents":[{"sha":"1"},{"sha":"2"}]}]`))
	})
	cs, err := gh.PullRequestCommits(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Author != "Grace" || cs[0].Date != time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) || cs[0].Merge || !cs[1].Merge {
		t.Errorf("got %+v", cs)
	}
}

func TestGitHubStopsListingCommitsAtAShortPageAndSkipsMalformedNames(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"sha":"` + sha + `","commit":{"message":"a"}},{"sha":"../../etc","commit":{"message":"b"}}]`))
	})
	cs, err := gh.PullRequestCommits(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].SHA != sha || *hits != 1 {
		t.Errorf("got %+v in %d requests", cs, *hits)
	}
}

func TestGitHubReadsACommitsChangedFilesAndKeepsThem(t *testing.T) {
	cache := &memCache{m: map[string][]byte{}}
	gh, hits := newTestGitHub(t, "", cache, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/shop/commits/"+sha {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"files":[{"filename":"b.go","previous_filename":"a.go","patch":"@@ -1 +1 @@\n+x"},{"filename":"img.png"}]}`))
	})
	for range 2 {
		fs, err := gh.CommitFiles(context.Background(), sha)
		if err != nil {
			t.Fatal(err)
		}
		if len(fs) != 2 || fs[0] != (ChangedFile{Path: "b.go", PreviousPath: "a.go", Patch: "@@ -1 +1 @@\n+x"}) || fs[1].Path != "img.png" {
			t.Errorf("files = %+v", fs)
		}
	}
	if *hits != 1 {
		t.Errorf("asked %d times; a commit's changes do not change", *hits)
	}
}

func TestGitHubRefusesToReadTheChangesOfAMalformedCommit(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(http.ResponseWriter, *http.Request) {})
	for _, c := range []string{"", "main", "../pulls/1", sha[:10]} {
		if _, err := gh.CommitFiles(context.Background(), c); err == nil {
			t.Errorf("CommitFiles(%q) succeeded", c)
		}
	}
	if *hits != 0 {
		t.Errorf("sent %d requests", *hits)
	}
}

func TestGitHubListsABoundedNumberOfPagesOfCommitsWhateverTheHostSends(t *testing.T) {
	gh, hits := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		items := make([]string, perPage)
		for i := range items {
			items[i] = `{"sha":"not-a-commit","commit":{"message":"x"}}`
		}
		_, _ = w.Write([]byte("[" + strings.Join(items, ",") + "]"))
	})
	cs, err := gh.PullRequestCommits(context.Background(), 7)
	if err != nil || len(cs) != 0 || *hits != MaxPullCommits/perPage+1 {
		t.Errorf("got %d commits in %d requests, %v", len(cs), *hits, err)
	}
}

func TestGitHubRefusesAPartialListOfACommitsChangedFiles(t *testing.T) {
	gh, _ := newTestGitHub(t, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		items := make([]string, maxCommitFiles)
		for i := range items {
			items[i] = fmt.Sprintf(`{"filename":"f%d.go","patch":"+x"}`, i)
		}
		_, _ = w.Write([]byte(`{"files":[` + strings.Join(items, ",") + `]}`))
	})
	if fs, err := gh.CommitFiles(context.Background(), sha); err == nil {
		t.Errorf("got %d files and no error; further files may hold the change asked about", len(fs))
	}
}
