// Package story assembles everything known about why a line exists: its
// origin in history, the pull request, the review discussion and linked
// issues.
package story

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/trace"
	"github.com/Achneoder/warum/internal/tracker"
)

const (
	maxThreads = 3
	maxIssues  = 5
	// References that cannot be fetched still cost a request each; a
	// description full of them must not exhaust the rate limit.
	maxIssueLookups = 10
	// Review comments within this many lines count as "near" the line.
	nearLines = 3
)

// Story is the answer to "why is this line here?". Every part names its
// source; nothing in it is inferred.
type Story struct {
	Path        string `json:"path"`
	Line        int    `json:"line"`
	Content     string `json:"content"`
	Uncommitted bool   `json:"uncommitted,omitempty"`
	// Incomplete: the walk stopped early (shallow clone, depth limit), so
	// the origin shown may not be the real one.
	Incomplete bool `json:"incomplete,omitempty"`

	// Recorded are reasons people confirmed for this line (.warum/).
	Recorded []Recorded `json:"recorded,omitempty"`

	Origin  *Origin         `json:"origin,omitempty"`
	Skipped []trace.Skipped `json:"skipped,omitempty"`

	PullRequest *forge.PullRequest `json:"pull_request,omitempty"`
	// IntegratedBy is the pull request that brought PullRequest into the
	// main line with others: an integration or feature branch's.
	IntegratedBy *forge.PullRequest `json:"integrated_by,omitempty"`
	// BranchCommit is the commit of IntegratedBy that added the line, if it
	// is not a merge commit.
	BranchCommit *BranchCommit `json:"branch_commit,omitempty"`
	Discussion   []Thread      `json:"discussion,omitempty"`
	Issues       []LinkedIssue `json:"issues,omitempty"`
	// Tickets are references to items in trackers outside the code host,
	// linked by the team's patterns and not fetched.
	Tickets []tracker.Item `json:"tickets,omitempty"`

	Notes []string `json:"notes,omitempty"`
}

// Recorded is a confirmed reason anchored to the line.
type Recorded struct {
	ID        string          `json:"id"`
	File      string          `json:"file"`
	Confirmed time.Time       `json:"confirmed"`
	State     knowledge.State `json:"state"`
	Path      string          `json:"path"`
	Start     int             `json:"start"`
	End       int             `json:"end"`
	Reason    string          `json:"reason"`
	Sources   []string        `json:"sources,omitempty"`
}

// AddRecorded attaches confirmed reasons found for the line.
func (s *Story) AddRecorded(matches []knowledge.Match) {
	for _, m := range matches {
		s.Recorded = append(s.Recorded, Recorded{
			ID: m.Record.ID, File: knowledge.Dir + "/" + m.Record.ID + ".md", Confirmed: m.Record.Confirmed,
			State: m.Location.State, Path: m.Location.Path, Start: m.Location.Start, End: m.Location.End,
			Reason: m.Record.Body, Sources: m.Record.Sources,
		})
	}
}

// AddTickets links the tracker items that the origin commit and its pull
// request name.
func (s *Story) AddTickets(links []tracker.Link) {
	if len(links) == 0 || s.Origin == nil {
		return
	}
	text := s.Origin.Subject + "\n" + s.Origin.Body
	if s.IntegratedBy != nil {
		text = s.IntegratedBy.Title + "\n" + s.IntegratedBy.Body + "\n" + text
	}
	if s.PullRequest != nil {
		text = s.PullRequest.Title + "\n" + s.PullRequest.Body + "\n" + text
	}
	s.Tickets = tracker.Find(text, links)
}

// BranchCommit is the commit that added the line to an integration
// branch: mostly the squash of the pull request the line came with. Its
// message is about that pull request; the origin's, the squash of the
// whole branch, about all the branch brought.
type BranchCommit struct {
	Commit  string    `json:"commit"`
	Subject string    `json:"subject"`
	Body    string    `json:"body,omitempty"`
	Author  string    `json:"author,omitempty"`
	Date    time.Time `json:"date,omitzero"`
}

// Origin is the commit that gave the line its meaning.
type Origin struct {
	Commit  string    `json:"commit"`
	Subject string    `json:"subject"`
	Body    string    `json:"body,omitempty"`
	Author  string    `json:"author"`
	Date    time.Time `json:"date"`
	Path    string    `json:"path"` // where the line lived in that commit
	Line    int       `json:"line"`
}

// LinkedIssue is an issue referenced by the pull request or commit.
type LinkedIssue struct {
	forge.Issue
	// Closes is set when the reference used a closing keyword ("fixes #12"):
	// the change was made to resolve this issue.
	Closes bool `json:"closes,omitempty"`
}

// Thread is a review conversation relevant to the line.
type Thread struct {
	// Match says why the thread is shown: "on this line" when the reviewed
	// code contains the line, "near this line" when it is a few lines away,
	// "about this file" when it was started on the whole file.
	Match    string                `json:"match"`
	Comments []forge.ReviewComment `json:"comments"`
}

// Build turns a trace into a story. With a nil provider, or when the
// provider fails, the story holds what git alone knows, plus a note.
func Build(ctx context.Context, tr *trace.Result, p forge.Provider) *Story {
	return BuildWith(ctx, tr, p, Options{})
}

// Options are what Build may ask of the repository.
type Options struct {
	// SameChange reports whether two commits make the same change: a
	// commit copied onto another branch from the one a pull request was
	// merged with.
	SameChange func(ctx context.Context, a, b string) bool
	// ReadFile reads path as commit left it.
	ReadFile func(ctx context.Context, commit, path string) ([]byte, error)
}

// BuildWith is Build with options.
func BuildWith(ctx context.Context, tr *trace.Result, p forge.Provider, opt Options) *Story {
	s := &Story{Path: tr.Path, Line: tr.Line, Content: tr.Content, Uncommitted: tr.Uncommitted, Skipped: tr.Skipped}
	if tr.Uncommitted {
		s.Notes = append(s.Notes, "This line has uncommitted changes; there is no history to explain it yet.")
		return s
	}
	c := tr.Commit
	s.Origin = &Origin{Commit: c.SHA, Subject: c.Subject, Body: c.Body, Author: c.Author,
		Date: c.AuthorTime, Path: tr.Origin.Path, Line: tr.Origin.Line}
	s.Incomplete = tr.Boundary || tr.DepthExhausted
	if tr.Boundary {
		s.Notes = append(s.Notes, "The history is shallow, so the line may be older than shown. Fetch more history (git fetch --deepen=1000) and ask again.")
	}
	if tr.DepthExhausted {
		s.Notes = append(s.Notes, fmt.Sprintf("Stopped after looking past %d cosmetic commits; the shown commit may not be the origin.", len(tr.Skipped)))
	}
	if p != nil {
		s.addForge(ctx, p, c, tr.Origin.Content, opt)
	}
	return s
}

func (s *Story) addForge(ctx context.Context, p forge.Provider, c *history.Commit, originContent string, opt Options) {
	// A commit that names its pull request (a squash merge's "(#12)", a
	// merge commit) was made by it: that is where it was reviewed, even if
	// a later release or integration pull request also contains it. The
	// message alone does not prove it (a follow-up commit may name an
	// earlier pull request), so the host must confirm it: as the commit
	// the pull request was merged with (or a copy of it, cherry-picked onto
	// a release branch), or among the commit's pull requests.
	var named *forge.PullRequest
	if n, ok := p.PullNumberFromCommit(c.Subject, c.Message()); ok {
		if got, err := p.PullRequest(ctx, n); err == nil {
			named = got
		} else if !errors.Is(err, forge.ErrNotFound) {
			s.Notes = append(s.Notes, "Could not fetch pull request: "+err.Error())
		}
	}
	pr := named
	mergedWith := named != nil && (named.MergeCommit == c.SHA ||
		opt.SameChange != nil && named.MergeCommit != "" && opt.SameChange(ctx, named.MergeCommit, c.SHA))
	if !mergedWith {
		prs, err := p.PullRequestsForCommit(ctx, c.SHA)
		if err != nil {
			s.Notes = append(s.Notes, "Could not look up pull requests: "+err.Error())
			return
		}
		switch {
		case named != nil && (len(prs) == 0 || slices.ContainsFunc(prs, func(q forge.PullRequest) bool { return q.Number == named.Number })):
			// Confirmed, or the host has not indexed the commit yet.
		default:
			pr = pickPullRequest(prs)
			if pr != nil {
				// Which pull request merged a commit is cached for long;
				// its title and description are not, so fetch them as
				// they read now.
				if fresh, err := p.PullRequest(ctx, pr.Number); err == nil {
					pr = fresh
				}
			}
		}
	}

	if pr != nil {
		inner, by, note := innerPullRequest(ctx, p, pr, s.Origin, originContent, opt)
		if note != "" {
			s.Notes = append(s.Notes, note)
		}
		if inner != nil {
			s.IntegratedBy, pr = pr, inner
			// A merge commit's message names the pull request and no more:
			// its description says it better.
			if !by.Merge {
				s.BranchCommit = &BranchCommit{Commit: by.SHA, Subject: by.Subject(),
					Body: strings.TrimSpace(strings.TrimPrefix(by.Message, by.Subject())), Author: by.Author, Date: by.Date}
			}
		}
	}

	refText := c.Message()
	if pr == nil {
		s.Notes = append(s.Notes, fmt.Sprintf("No pull request found for %s; it was probably pushed directly.", c.SHA[:10]))
	} else {
		s.PullRequest = pr
		refText = pr.Title + "\n" + pr.Body + "\n" + refText
		reviewed := []*forge.PullRequest{pr}
		if s.IntegratedBy != nil {
			// Its own pull request's references first: it is what the
			// story tells.
			refText = pr.Title + "\n" + pr.Body + "\n" + s.IntegratedBy.Title + "\n" + s.IntegratedBy.Body + "\n" + c.Message()
			reviewed = append(reviewed, s.IntegratedBy)
		}
		for _, r := range reviewed {
			comments, err := p.ReviewComments(ctx, r.Number)
			if err != nil {
				s.Notes = append(s.Notes, "Could not fetch review comments: "+err.Error())
			}
			// The review saw the line as the pull request left it, at its
			// place then; it may have been reformatted or moved since. The
			// origin commit's place is the integrating pull request's: in
			// the one it integrated, the line may have been elsewhere.
			line := s.Origin.Line
			if s.IntegratedBy != nil && r == pr {
				line = 0
			}
			s.Discussion = append(s.Discussion, relevantThreads(comments, []place{
				{path: s.Origin.Path, line: line, content: originContent},
				{path: s.Path, content: s.Content},
			})...)
		}
	}
	s.addIssues(ctx, p, refText)
}

func (s *Story) addIssues(ctx context.Context, p forge.Provider, text string) {
	// FindRefs only returns references into the provider's own repository.
	refs := p.Refs(text)
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].Closing && !refs[j].Closing })
	lookups := 0
	for _, ref := range refs {
		if len(s.Issues) == maxIssues || lookups == maxIssueLookups {
			break
		}
		if ref.Kind != forge.IssueRef && (s.PullRequest != nil && ref.Number == s.PullRequest.Number ||
			s.IntegratedBy != nil && ref.Number == s.IntegratedBy.Number) {
			continue
		}
		lookups++
		is, err := lookUp(ctx, p, ref)
		if errors.Is(err, forge.ErrNotFound) {
			continue
		}
		if err != nil {
			// Rate limits and outages affect every further lookup too.
			s.Notes = append(s.Notes, fmt.Sprintf("Could not fetch %s: %v", refName(ref), err))
			return
		}
		s.Issues = append(s.Issues, LinkedIssue{Issue: *is, Closes: ref.Closing})
	}
}

// lookUp fetches what a reference points to; a pull request is shown as an
// issue that is one.
func lookUp(ctx context.Context, p forge.Provider, ref forge.Ref) (*forge.Issue, error) {
	if ref.Kind != forge.PullRef {
		return p.Issue(ctx, ref.Number)
	}
	pr, err := p.PullRequest(ctx, ref.Number)
	if err != nil {
		return nil, err
	}
	state := pr.State
	if state == "merged" {
		state = "closed"
	}
	return &forge.Issue{Number: pr.Number, Ref: pr.Ref, Title: pr.Title, Body: pr.Body, URL: pr.URL, State: state, IsPullRequest: true}, nil
}

func refName(ref forge.Ref) string {
	if ref.Kind == forge.PullRef {
		return fmt.Sprintf("pull request %d", ref.Number)
	}
	return fmt.Sprintf("#%d", ref.Number)
}

// pickPullRequest picks, among the pull requests that contain a commit,
// the one it was reviewed in.
func pickPullRequest(prs []forge.PullRequest) *forge.PullRequest {
	// The first pull request merged with the commit brought it in and was
	// reviewed for it; release and integration pull requests that carry it
	// further are merged later.
	var first *forge.PullRequest
	for i := range prs {
		if m := prs[i].MergedAt; m != nil && (first == nil || m.Before(*first.MergedAt)) {
			first = &prs[i]
		}
	}
	if first != nil {
		return first
	}
	if len(prs) > 0 {
		return &prs[0]
	}
	return nil
}

// place is where a line was and how it read there; line is 0 when the
// position says nothing about the review.
type place struct {
	path    string
	line    int
	content string
}

// relevantThreads selects review threads about the line: comments on a
// file the line lived in whose reviewed code contains the line, or which
// sit a few lines from where it was.
func relevantThreads(comments []forge.ReviewComment, places []place) []Thread {
	type scored struct {
		thread Thread
		score  int
		first  time.Time
	}
	roots := map[int64]*scored{}
	var order []int64
	for _, c := range comments {
		if c.InReplyTo != 0 {
			continue
		}
		score, match := rate(c, places)
		if score == 0 {
			continue
		}
		roots[c.ID] = &scored{thread: Thread{Match: match, Comments: []forge.ReviewComment{c}}, score: score, first: c.CreatedAt}
		order = append(order, c.ID)
	}
	for _, c := range comments {
		if r, ok := roots[c.InReplyTo]; ok && c.InReplyTo != 0 {
			r.thread.Comments = append(r.thread.Comments, c)
		}
	}
	list := make([]*scored, 0, len(order))
	for _, id := range order {
		r := roots[id]
		sort.SliceStable(r.thread.Comments, func(i, j int) bool {
			return r.thread.Comments[i].CreatedAt.Before(r.thread.Comments[j].CreatedAt)
		})
		list = append(list, r)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		return list[i].first.Before(list[j].first)
	})
	var out []Thread
	for i := 0; i < len(list) && i < maxThreads; i++ {
		out = append(out, list[i].thread)
	}
	return out
}

// rate scores how closely comment c concerns one of places: 3 on the
// line, 2 near it, 1 on its whole file, 0 not at all.
func rate(c forge.ReviewComment, places []place) (int, string) {
	best, match := 0, ""
	for _, pl := range places {
		if pl.path == "" || c.Path != pl.path {
			continue
		}
		if c.OnFile {
			return 1, "about this file"
		}
		if n := history.Normalize(pl.content); len(n) >= 4 && hunkContains(c.DiffHunk, n) {
			return 3, "on this line"
		}
		for _, l := range []int{c.Line, c.OriginalLine} {
			if pl.line > 0 && l > 0 && abs(l-pl.line) <= nearLines {
				best, match = 2, "near this line"
			}
		}
	}
	return best, match
}

// hunkContains reports whether a diff hunk shows a line equal to the
// normalised text n. Removed lines count too: the comment may predate the
// line's final form.
func hunkContains(hunk, n string) bool {
	for _, l := range strings.Split(hunk, "\n") {
		if l == "" || strings.HasPrefix(l, "@@") {
			continue
		}
		if history.Normalize(l[1:]) == n {
			return true
		}
	}
	return false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
