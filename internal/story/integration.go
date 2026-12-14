package story

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
)

// maxIntegrationCommits bounds the commits of an integrating pull request
// whose changes are read, newest first, to find the one that brought a
// line: each is a request to the code host (then cached for long).
const maxIntegrationCommits = 50

// innerPullRequest looks into pr for the pull request that brought the
// line content at path, if pr integrated others: an integration or
// feature branch whose pull requests were merged into it and then, as one,
// into the main line, often squashed, so that their review is not in the
// history here. It returns nil if pr integrated none, or if the line's
// pull request cannot be told; note says why, if worth saying.
func innerPullRequest(ctx context.Context, p forge.Provider, pr *forge.PullRequest, path, content string) (inner *forge.PullRequest, note string) {
	cr, ok := p.(forge.CommitReader)
	if !ok {
		return nil, ""
	}
	want := history.Normalize(content)
	if len(want) < 4 {
		return nil, "" // too short to tell where it came from
	}
	commits, err := cr.PullRequestCommits(ctx, pr.Number)
	if err != nil {
		return nil, ""
	}
	if !integrates(p, pr.Number, commits) {
		return nil, ""
	}
	looked := 0
	for i := len(commits) - 1; i >= 0 && looked < maxIntegrationCommits; i-- {
		c := commits[i]
		looked++
		files, err := cr.CommitFiles(ctx, c.SHA)
		if err != nil {
			return nil, fmt.Sprintf("Could not look into %s, which integrated other pull requests: %v", prRef(pr), err)
		}
		if !adds(files, path, want) {
			continue
		}
		inner, err := pullRequestOf(ctx, p, pr.Number, c)
		switch {
		case err != nil:
			return nil, fmt.Sprintf("Could not look into %s, which integrated other pull requests: %v", prRef(pr), err)
		case inner == nil:
			// Committed on the integration branch itself.
			return nil, ""
		}
		return inner, ""
	}
	if looked < len(commits) {
		return nil, fmt.Sprintf("%s integrated other pull requests; the line was not found in its last %d commits.", prRef(pr), looked)
	}
	return nil, ""
}

// integrates tells whether commits of pull request n name other pull
// requests: merges or squashes of pull requests into its branch.
func integrates(p forge.Provider, n int, commits []forge.PullCommit) bool {
	for _, c := range commits {
		if m, ok := p.PullNumberFromCommit(c.Subject(), c.Message); ok && m != n {
			return true
		}
	}
	return false
}

// adds tells whether one of files adds a line that reads as want to path.
func adds(files []forge.ChangedFile, path, want string) bool {
	for _, f := range files {
		if f.Path != path {
			continue
		}
		// GitHub's patch of a file has no file header: every line that
		// starts with "+" is one the commit added.
		for _, l := range strings.Split(f.Patch, "\n") {
			if strings.HasPrefix(l, "+") && history.Normalize(l[1:]) == want {
				return true
			}
		}
	}
	return false
}

// pullRequestOf finds the merged pull request, other than outer, that c
// belongs to: the one its message names (a squash or merge into the
// integration branch), else one the code host lists for it.
func pullRequestOf(ctx context.Context, p forge.Provider, outer int, c forge.PullCommit) (*forge.PullRequest, error) {
	if n, ok := p.PullNumberFromCommit(c.Subject(), c.Message); ok && n != outer {
		got, err := p.PullRequest(ctx, n)
		switch {
		case err == nil && got.State == "merged":
			return got, nil
		case err != nil && !errors.Is(err, forge.ErrNotFound):
			return nil, err
		}
	}
	prs, err := p.PullRequestsForCommit(ctx, c.SHA)
	if err != nil {
		return nil, err
	}
	var others []forge.PullRequest
	for _, q := range prs {
		if q.Number != outer {
			others = append(others, q)
		}
	}
	found := pickPullRequest(others)
	if found == nil {
		return nil, nil
	}
	if fresh, err := p.PullRequest(ctx, found.Number); err == nil {
		found = fresh
	}
	return found, nil
}

func prRef(pr *forge.PullRequest) string {
	if pr.Ref != "" {
		return pr.Ref
	}
	return fmt.Sprintf("#%d", pr.Number)
}
