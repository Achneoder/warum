package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/harvest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

const (
	// defaultScanLimit is how many pull requests --scan reads: each costs
	// a few requests to the code host.
	defaultScanLimit = 30
	maxScanLimit     = 200
	// maxScanFailures stops a scan after that many pull requests in a row
	// the code host did not serve: it is down, or the rate limit is hit.
	maxScanFailures = 3
)

// runScan lists, for the pull requests merged last, the review discussions
// that can be recorded as reasons: answered, started by a person, on lines
// that are here unchanged, and not recorded yet. It records nothing:
// each is recorded on its own, after someone read it.
func runScan(ctx context.Context, args []string, limit int, noCache bool, stdout, stderr io.Writer) int {
	g, err := openHere(ctx)
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 1
	}
	var paths []string
	for _, a := range args {
		pg, rel, err := locateDir(ctx, a)
		if err != nil || !sameDir(pg.Root, g.Root) {
			_, _ = fmt.Fprintf(stderr, "warum harvest: %s is not in this repository\n", render.Sanitize(a))
			return 2
		}
		if rel == "" {
			rel = "."
		}
		paths = append(paths, ":(literal)"+rel)
	}
	provider, notes := harvestProvider(ctx, g, noCache)
	if provider == nil {
		_, _ = fmt.Fprintln(stderr, "warum harvest: needs the code host:", render.Sanitize(strings.Join(notes, " ")))
		return 1
	}
	prs, err := mergedPullRequests(ctx, g, provider, limit, paths)
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 1
	}
	if len(prs) == 0 {
		_, _ = fmt.Fprintln(stdout, "No merged pull request found in the history of HEAD: warum looks for the merge or squash commits the code host writes.")
		return 0
	}

	store := &knowledge.Store{Root: g.Root, Git: g}
	src := harvest.Memo(store)
	recorded := recordedDiscussions(store)
	found, with, read, failures := 0, 0, 0, 0
	for _, n := range prs {
		p, comments, err := reviewOf(ctx, provider, n)
		switch {
		case errors.Is(err, forge.ErrNotFound):
			// An answer, too: the code host serves.
			failures = 0
			_, _ = fmt.Fprintf(stderr, "warum harvest: skipped #%d: the code host does not know it\n", n)
			continue
		case err != nil:
			printErr(stderr, fmt.Sprintf("warum harvest: skipped #%d:", n), err)
			if failures++; failures == maxScanFailures {
				_, _ = fmt.Fprintf(stderr, "warum harvest: stopped after %d pull requests in a row failed; try again later\n", failures)
				summary(stdout, read, found, with)
				return 1
			}
			continue
		}
		failures = 0
		if p.State != "merged" {
			// A commit may name a pull request that was never merged.
			_, _ = fmt.Fprintf(stderr, "warum harvest: skipped %s: not merged\n", refOf(p))
			continue
		}
		read++
		fix := &harvest.Fix{Ends: []string{p.MergeCommit, p.Head}, Read: revisions(g, provider)}
		var takeable []harvest.Candidate
		for _, c := range harvest.Candidates(ctx, harvest.Threads(comments), src, fix, false) {
			if c.Location.State == knowledge.Current && recorded[c.Root().URL] == "" {
				takeable = append(takeable, c)
			}
		}
		if len(takeable) == 0 {
			continue
		}
		if with > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
		_, _ = fmt.Fprintf(stdout, "Review discussions of %s %q:\n", refOf(p), render.Sanitize(p.Title))
		for _, c := range takeable {
			printCandidate(stdout, c, "")
		}
		found += len(takeable)
		with++
	}
	summary(stdout, read, found, with)
	return 0
}

func summary(w io.Writer, read, found, with int) {
	if found == 0 {
		_, _ = fmt.Fprintf(w, "Read %d pull request(s): no discussion left to record.\n", read)
		return
	}
	_, _ = fmt.Fprintf(w, "\nRead %d pull request(s): %d discussion(s) to record in %d of them.\n", read, found, with)
	_, _ = fmt.Fprintln(w, "Record one with: warum harvest <pull request> <number>...")
	_, _ = fmt.Fprintln(w, "It quotes the discussion; add -m to word the reason yourself.")
}

// mergedPullRequests finds the pull requests merged last into HEAD from the
// merge and squash commits on its first-parent line, newest first, at most
// limit; with paths, only those that changed them.
func mergedPullRequests(ctx context.Context, g *history.Git, p forge.Provider, limit int, paths []string) ([]int, error) {
	commits, err := g.Log(ctx, history.MaxLog, paths)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	var out []int
	for _, c := range commits {
		n, ok := p.PullNumberFromCommit(c.Subject, c.Message())
		if !ok || seen[n] {
			continue
		}
		seen[n] = true
		if out = append(out, n); len(out) == limit {
			break
		}
	}
	return out, nil
}

// reviewOf reads a pull request and the comments of its review.
func reviewOf(ctx context.Context, p forge.Provider, n int) (*forge.PullRequest, []forge.ReviewComment, error) {
	pr, err := p.PullRequest(ctx, n)
	if err != nil {
		return nil, nil, err
	}
	comments, err := p.ReviewComments(ctx, n)
	if err != nil {
		return nil, nil, err
	}
	return pr, comments, nil
}
