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
// pull request cannot be told; note says why, if worth saying. by is the
// commit of pr that added the line, if inner is found.
//
// The line is found by its text, so it must be told apart from every other
// line of the file, as the origin commit left it: else a pull request that
// added the same text elsewhere in the file could be taken for this
// line's. A line that reads like others is told apart by its neighbours,
// the closest lines that are not blank, if no other copy has the same.
// Without opt.ReadFile that cannot be told, and pr is kept.
func innerPullRequest(ctx context.Context, p forge.Provider, pr *forge.PullRequest, origin *Origin, content string, opt Options) (inner *forge.PullRequest, by *forge.PullCommit, note string) {
	cr, ok := p.(forge.CommitReader)
	if !ok || opt.ReadFile == nil {
		return nil, nil, ""
	}
	path := origin.Path
	want := history.Normalize(content)
	if len(want) < 4 {
		return nil, nil, "" // too short to tell where it came from
	}
	commits, err := cr.PullRequestCommits(ctx, pr.Number)
	if err != nil {
		return nil, nil, ""
	}
	if !integrates(p, pr.Number, commits) {
		return nil, nil, ""
	}
	if len(commits) >= forge.MaxPullCommits {
		// The host lists only the oldest commits of a longer pull request:
		// the line may have been changed after them.
		return nil, nil, fmt.Sprintf("%s integrated other pull requests; it has more commits than the code host lists, so the one that added the line cannot be told.", prRef(pr))
	}
	file, err := opt.ReadFile(ctx, origin.Commit, path)
	if err != nil {
		return nil, nil, ""
	}
	lines := normalized(strings.Split(string(file), "\n"))
	var around *neighbours
	if n := occurrences(lines, want); n != 1 {
		if n == 0 {
			return nil, nil, ""
		}
		around = apart(lines, origin.Line-1, want)
		if around == nil {
			return nil, nil, fmt.Sprintf("%s integrated other pull requests; the line reads the same as %d others in the file, so the one that added this one cannot be told.", prRef(pr), n-1)
		}
	}
	looked := 0
	for i := len(commits) - 1; i >= 0 && looked < maxIntegrationCommits; i-- {
		c := commits[i]
		looked++
		files, err := cr.CommitFiles(ctx, c.SHA)
		if err != nil {
			return nil, nil, fmt.Sprintf("Could not look into %s, which integrated other pull requests: %v", prRef(pr), err)
		}
		net, known := added(files, path, want, around)
		switch {
		case !known:
			return nil, nil, fmt.Sprintf("%s integrated other pull requests; the code host does not show all changes of %.10s, so the one that added the line cannot be told.", prRef(pr), c.SHA)
		case net < 0:
			// A copy of the line was removed: an older commit that added
			// it may have added that copy, not this one.
			return nil, nil, fmt.Sprintf("%s integrated other pull requests; %.10s removed a line that read the same, so the one that added this one cannot be told.", prRef(pr), c.SHA)
		case net == 0:
			// Untouched, or reformatted or moved: added before.
			continue
		}
		inner, err := pullRequestOf(ctx, p, pr, c)
		switch {
		case err != nil:
			return nil, nil, fmt.Sprintf("Could not look into %s, which integrated other pull requests: %v", prRef(pr), err)
		case inner == nil && c.Merge:
			// A merge of no pull request, such as the integration branch
			// merged into a feature branch, brought the line from its other
			// side: an older commit added it.
			continue
		case inner == nil:
			// Committed on the integration branch itself.
			return nil, nil, ""
		}
		return inner, &c, ""
	}
	if looked < len(commits) {
		return nil, nil, fmt.Sprintf("%s integrated other pull requests; the line was not found in its last %d commits.", prRef(pr), looked)
	}
	return nil, nil, ""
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

// normalized is lines as history.Normalize reads them.
func normalized(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = history.Normalize(l)
	}
	return out
}

// occurrences counts the lines that read as want.
func occurrences(lines []string, want string) int {
	n := 0
	for _, l := range lines {
		if l == want {
			n++
		}
	}
	return n
}

// neighbours are the closest lines before and after one that are not
// blank, normalised; "" past the start or end.
type neighbours struct{ before, after string }

func neighboursOf(lines []string, i int) neighbours {
	var nb neighbours
	for j := i - 1; j >= 0; j-- {
		if lines[j] != "" {
			nb.before = lines[j]
			break
		}
	}
	for j := i + 1; j < len(lines); j++ {
		if lines[j] != "" {
			nb.after = lines[j]
			break
		}
	}
	return nb
}

// apart returns the neighbours of lines[i], which reads as want, if no
// other line that reads so has the same; else nil.
func apart(lines []string, i int, want string) *neighbours {
	if i < 0 || i >= len(lines) || lines[i] != want {
		return nil
	}
	nb := neighboursOf(lines, i)
	for j, l := range lines {
		if j != i && l == want && neighboursOf(lines, j) == nb {
			return nil
		}
	}
	return &nb
}

// added counts the lines that read as want which files add to path, less
// those they remove: more than 0 if a commit brought the line, 0 if it left
// it alone, reformatted or moved it. With around, only added lines with
// those neighbours count; every removed one does, as it may have been
// this line before its neighbours changed. known is false if the host
// left out the change to path (a large diff).
func added(files []forge.ChangedFile, path, want string, around *neighbours) (net int, known bool) {
	for _, f := range files {
		if f.Path != path {
			continue
		}
		if f.Patch == "" {
			return 0, false
		}
		// GitHub's patch of a file has no file header: every line that
		// starts with "+" or "-" is one the commit added or removed, and
		// one that starts with " " is around them. Each "@@" starts a
		// hunk; the lines of different hunks are not neighbours.
		for _, h := range strings.Split("\n"+f.Patch, "\n@@") {
			var after []string // the hunk as the commit left it
			var adds []int
			for _, l := range strings.Split(h, "\n")[1:] {
				switch {
				case l == "":
				case l[0] == '+' || l[0] == ' ':
					if l[0] == '+' && history.Normalize(l[1:]) == want {
						adds = append(adds, len(after))
					}
					after = append(after, history.Normalize(l[1:]))
				case l[0] == '-' && history.Normalize(l[1:]) == want:
					net--
				}
			}
			for _, i := range adds {
				if around == nil || neighboursOf(after, i) == *around {
					net++
				}
			}
		}
	}
	return net, true
}

// pullRequestOf finds the merged pull request, other than outer, that c
// belongs to: the one its message names if it was merged with c (a squash
// or merge into the integration branch) or into outer's branch (whose
// commits a rebase rewrote), else, if c is not a merge, one the code host
// lists for it. A message may name an earlier pull request it follows up
// on.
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
	if c.Merge {
		// Pull requests the host lists for a merge it did not make only
		// contain it.
		return nil, nil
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
