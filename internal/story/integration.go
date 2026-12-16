package story

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
//
// The line is found by its text, so it must be the only line of the file
// that reads so, as the origin commit left it: else a pull request that
// added the same text elsewhere in the file could be taken for this
// line's. Without opt.ReadFile that cannot be told, and pr is kept.
func innerPullRequest(ctx context.Context, p forge.Provider, pr *forge.PullRequest, origin *Origin, content string, opt Options) (inner *forge.PullRequest, note string) {
	cr, ok := p.(forge.CommitReader)
	if !ok || opt.ReadFile == nil {
		return nil, ""
	}
	path := origin.Path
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
	if len(commits) >= forge.MaxPullCommits {
		// The host lists only the oldest commits of a longer pull request:
		// the line may have been changed after them.
		return nil, fmt.Sprintf("%s integrated other pull requests; it has more commits than the code host lists, so the one that added the line cannot be told.", prRef(pr))
	}
	file, err := opt.ReadFile(ctx, origin.Commit, path)
	if err != nil {
		return nil, ""
	}
	if n := occurrences(file, want); n != 1 {
		if n > 1 {
			return nil, fmt.Sprintf("%s integrated other pull requests; the line reads the same as %d others in the file, so the one that added this one cannot be told.", prRef(pr), n-1)
		}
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
		net, known := added(files, path, want)
		switch {
		case !known:
			return nil, fmt.Sprintf("%s integrated other pull requests; the code host does not show all changes of %.10s, so the one that added the line cannot be told.", prRef(pr), c.SHA)
		case net < 0:
			// A copy of the line was removed: an older commit that added
			// it may have added that copy, not this one.
			return nil, fmt.Sprintf("%s integrated other pull requests; %.10s removed a line that read the same, so the one that added this one cannot be told.", prRef(pr), c.SHA)
		case net == 0:
			// Untouched, or reformatted or moved: added before.
			continue
		}
		inner, err := pullRequestOf(ctx, p, pr, c)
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

// occurrences counts the lines of file that read as want.
func occurrences(file []byte, want string) int {
	n := 0
	for _, l := range strings.Split(string(file), "\n") {
		if history.Normalize(l) == want {
			n++
		}
	}
	return n
}

// added counts the lines that read as want which files add to path, less
// those they remove: more than 0 if a commit brought the line, 0 if it left
// it alone, reformatted or moved it. known is false if the host left out
// the change to path (a large diff).
func added(files []forge.ChangedFile, path, want string) (net int, known bool) {
	for _, f := range files {
		if f.Path != path {
			continue
		}
		if f.Patch == "" {
			return 0, false
		}
		// GitHub's patch of a file has no file header: every line that
		// starts with "+" or "-" is one the commit added or removed.
		for _, l := range strings.Split(f.Patch, "\n") {
			switch {
			case l == "":
			case l[0] == '+' && history.Normalize(l[1:]) == want:
				net++
			case l[0] == '-' && history.Normalize(l[1:]) == want:
				net--
			}
		}
	}
	return net, true
}

// pullRequestOf finds the merged pull request, other than outer, that c
// belongs to: the one its message names if it was merged with c (a squash
// or merge into the integration branch) or into outer's branch (whose
// commits a rebase rewrote), else one the code host lists for it. A message
// may name an earlier pull request it follows up on.
func pullRequestOf(ctx context.Context, p forge.Provider, outer *forge.PullRequest, c forge.PullCommit) (*forge.PullRequest, error) {
	if n, ok := p.PullNumberFromCommit(c.Subject(), c.Message); ok && n != outer.Number {
		got, err := p.PullRequest(ctx, n)
		switch {
		case err == nil && got.State == "merged" && (got.MergeCommit == c.SHA || mergedIntoBranchOf(got, outer)):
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
		if q.Number != outer.Number && q.State == "merged" {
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

// Integrated is a pull request named by commits of an integrating one.
type Integrated struct {
	Number int
	// Commits are the commits that name it, newest first. It was merged
	// into the integration branch if it was merged with one of them.
	Commits []string
}

// MergedWith tells whether got, the pull request i names, was merged into
// the branch of by, the pull request that integrated it: merged with one of
// the commits that name it, or into by's branch, whose commits a rebase may
// have rewritten. A commit may also name an earlier pull request it follows
// up on.
func (i Integrated) MergedWith(got, by *forge.PullRequest) bool {
	return got != nil && got.Number == i.Number && got.State == "merged" &&
		(slices.Contains(i.Commits, got.MergeCommit) || mergedIntoBranchOf(got, by))
}

// mergedIntoBranchOf tells whether got, a merged pull request, went into
// the branch outer was opened from, before outer was merged. A rebase of
// that branch gives the commits that brought got in new names, so they no
// longer match got's merge commit; the branch still says where got went.
func mergedIntoBranchOf(got, outer *forge.PullRequest) bool {
	if outer == nil || outer.Branch == "" || got.Base != outer.Branch {
		return false
	}
	return got.MergedAt == nil || outer.MergedAt == nil || !got.MergedAt.After(*outer.MergedAt)
}

// IntegratedPullRequests lists the other pull requests that commits of pr
// name, newest first: the ones it integrated, once confirmed with
// MergedWith. It is empty if the code host cannot list a pull request's
// commits. truncated is set if pr has more commits than the host lists, so
// that the pull requests merged into it last may be missing.
func IntegratedPullRequests(ctx context.Context, p forge.Provider, pr *forge.PullRequest) (out []Integrated, truncated bool, err error) {
	cr, ok := p.(forge.CommitReader)
	if !ok {
		return nil, false, nil
	}
	commits, err := cr.PullRequestCommits(ctx, pr.Number)
	if err != nil {
		return nil, false, err
	}
	at := map[int]int{}
	for i := len(commits) - 1; i >= 0; i-- {
		c := commits[i]
		n, ok := p.PullNumberFromCommit(c.Subject(), c.Message)
		if !ok || n == pr.Number {
			continue
		}
		if j, seen := at[n]; seen {
			out[j].Commits = append(out[j].Commits, c.SHA)
			continue
		}
		at[n] = len(out)
		out = append(out, Integrated{Number: n, Commits: []string{c.SHA}})
	}
	return out, len(commits) >= forge.MaxPullCommits, nil
}
