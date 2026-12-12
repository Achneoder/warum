package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
)

// GiteaHosts are the Gitea and Forgejo instances warum knows without being
// told. Others are used only once the user names them (see
// docs/adr/0015-gitea-and-forgejo.md).
var GiteaHosts = []string{"codeberg.org", "gitea.com"}

// GiteaConfig configures a Gitea or Forgejo provider.
type GiteaConfig struct {
	Repo  Repo
	Token string // optional; for Repo.Host only
	Cache Cache  // optional
	// BaseURL overrides the API endpoint (tests only).
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
}

// Gitea is a Provider for one repository on a Gitea or Forgejo instance;
// Forgejo keeps Gitea's API.
type Gitea struct {
	apiClient
	repo Repo
	path string // /repos/owner/name
	web  string // https://host/owner/name
}

// NewGitea returns a provider for cfg.Repo on the instance at its host.
// The caller decides that the host runs Gitea or Forgejo; the token, if
// any, must be one stored for that host.
func NewGitea(cfg GiteaConfig) (*Gitea, error) {
	r := cfg.Repo
	if !ValidHost(r.Host) {
		return nil, fmt.Errorf("%w %q", ErrUnsupportedHost, r.Host)
	}
	for _, s := range []string{r.Owner, r.Name} {
		if !segmentPattern.MatchString(s) || s == "." || s == ".." {
			return nil, fmt.Errorf("invalid repository %q", r)
		}
	}
	login := fmt.Sprintf("set GITEA_TOKEN, and GITEA_HOST=%s", r.Host)
	return &Gitea{
		apiClient: newAPIClient("Gitea", r.Host, cfg.BaseURL, "https://"+r.Host+"/api/v1", "token ", cfg.Token, login,
			cfg.Cache, cfg.HTTPClient, cfg.UserAgent),
		repo: r,
		path: "/repos/" + r.Owner + "/" + r.Name,
		web:  "https://" + r.Host + "/" + r.Owner + "/" + r.Name,
	}, nil
}

// Repo returns the repository this provider is scoped to.
func (c *Gitea) Repo() Repo { return c.repo }

// CommitURL implements Provider.
func (c *Gitea) CommitURL(sha string) string { return c.web + "/commit/" + sha }

// Refs implements Provider: Gitea writes references as GitHub does.
func (c *Gitea) Refs(text string) []Ref { return FindRefs(text, c.repo) }

// giteaMerge is the subject Gitea writes for merge commits.
var giteaMerge = regexp.MustCompile(`^Merge pull request '.*' \(#(\d{1,7})\) from `)

// PullNumberFromCommit recognises Gitea's merge commits ("Merge pull
// request 'Title' (#12) from branch into main") and squash merges
// ("Title (#12)").
func (c *Gitea) PullNumberFromCommit(subject, _ string) (int, bool) {
	if m := giteaMerge.FindStringSubmatch(subject); m != nil {
		var n int
		if _, err := fmt.Sscan(m[1], &n); err == nil && n > 0 {
			return n, true
		}
	}
	return PullNumberFromSubject(subject)
}

type giteaUser struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "Bot" for bots, since Gitea 1.24
}

type giteaPull struct {
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	Body     string     `json:"body"`
	HTMLURL  string     `json:"html_url"`
	State    string     `json:"state"`
	Merged   bool       `json:"merged"`
	MergedAt *time.Time `json:"merged_at"`
	User     giteaUser  `json:"user"`
}

func (p giteaPull) convert() PullRequest {
	state := p.State
	if p.Merged {
		state = "merged"
	}
	return PullRequest{Number: p.Number, Ref: fmt.Sprintf("#%d", p.Number), Title: p.Title, Body: p.Body,
		URL: p.HTMLURL, State: state, Author: p.User.Login, MergedAt: p.MergedAt}
}

// ours reports whether a web URL is that of issue or pull request n of
// this repository.
func (c *Gitea) ours(webURL string, n int) bool {
	return strings.EqualFold(webURL, fmt.Sprintf("%s/pulls/%d", c.web, n)) ||
		strings.EqualFold(webURL, fmt.Sprintf("%s/issues/%d", c.web, n))
}

// PullRequestsForCommit returns the pull request that merged sha, if any:
// Gitea knows only that one.
func (c *Gitea) PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error) {
	if !isHex(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	var raw giteaPull
	err := c.getJSON(ctx, c.path+"/commits/"+sha+"/pull", ttlPullsFound, false, &raw)
	if errors.Is(err, ErrNotFound) {
		// No pull request merged it, or the repository is out of reach:
		// the repository itself tells which.
		// Uncached: access may have been taken away since.
		if _, err := c.get(ctx, c.path); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !c.ours(raw.HTMLURL, raw.Number) {
		return nil, nil
	}
	return []PullRequest{raw.convert()}, nil
}

// PullRequest fetches one pull request.
func (c *Gitea) PullRequest(ctx context.Context, number int) (*PullRequest, error) {
	var raw giteaPull
	if err := c.getJSON(ctx, fmt.Sprintf("%s/pulls/%d", c.path, number), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	if !c.ours(raw.HTMLURL, number) {
		return nil, ErrNotFound
	}
	p := raw.convert()
	return &p, nil
}

type giteaReview struct {
	ID            int64  `json:"id"`
	CommentsCount int    `json:"comments_count"`
	CommitID      string `json:"commit_id"` // the head the review saw
}

type giteaComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	User      giteaUser `json:"user"`
	CreatedAt time.Time `json:"created_at"`
	Path      string    `json:"path"`
	CommitID  string    `json:"commit_id"`
	DiffHunk  string    `json:"diff_hunk"`
	NewLine   int       `json:"position"`          // the line on the new side, 0 if on the old
	OldLine   int       `json:"original_position"` // the line on the old side
	HTMLURL   string    `json:"html_url"`
}

// giteaPageSize is the most a Gitea instance lists per page by default.
const giteaPageSize = 50

// maxReviews bounds the reviews read for one pull request.
const maxReviews = 200

// ReviewComments lists the comments on lines of a pull request. Gitea
// keeps them per review and gives no reply links; like its web page,
// comments on the same line of the same file make one discussion, the
// first one starting it. A comment's position is in the commit it was
// written on (the review's head), so current and original fields are the
// same; history tells whether the lines changed later.
func (c *Gitea) ReviewComments(ctx context.Context, number int) ([]ReviewComment, error) {
	// A short page need not be the last: an instance may allow fewer per
	// page, and it hides other people's pending reviews after paging. Read
	// until the total the instance names, or an empty page.
	var reviews []giteaReview
	for page := 1; page <= maxPages && len(reviews) < maxReviews; page++ {
		var raw []giteaReview
		path := fmt.Sprintf("%s/pulls/%d/reviews?limit=%d&page=%d", c.path, number, giteaPageSize, page)
		total, err := c.getList(ctx, path, &raw)
		if err != nil {
			return nil, err
		}
		reviews = append(reviews, raw...)
		if len(raw) == 0 || (total >= 0 && len(reviews) >= total) {
			break
		}
	}
	type located struct {
		giteaComment
		reviewed string // the commit its line number refers to
	}
	var raw []located
	for _, r := range reviews {
		if r.CommentsCount == 0 {
			continue
		}
		var cs []giteaComment
		if err := c.getJSON(ctx, fmt.Sprintf("%s/pulls/%d/reviews/%d/comments", c.path, number, r.ID), ttlContent, false, &cs); err != nil {
			return nil, err
		}
		for _, cm := range cs {
			raw = append(raw, located{cm, r.CommitID})
		}
	}
	sort.SliceStable(raw, func(i, j int) bool {
		if !raw[i].CreatedAt.Equal(raw[j].CreatedAt) {
			return raw[i].CreatedAt.Before(raw[j].CreatedAt)
		}
		return raw[i].ID < raw[j].ID
	})
	type place struct {
		path string
		line int // negative on the old side
	}
	roots := map[place]int64{}
	out := make([]ReviewComment, 0, len(raw))
	for _, r := range raw {
		rc := ReviewComment{ID: r.ID, Path: r.Path, DiffHunk: r.DiffHunk, Body: r.Body, Author: r.User.Login,
			AuthorIsBot: r.User.Type == "Bot", URL: r.HTMLURL, CreatedAt: r.CreatedAt, Side: "RIGHT"}
		at := place{r.Path, r.NewLine}
		if r.NewLine > 0 {
			rc.Line, rc.OriginalLine = r.NewLine, r.NewLine
		} else {
			rc.Side, at.line = "LEFT", -r.OldLine
		}
		// A comment's own commit_id is the last commit that changed its
		// line (git blame), not the one its line number refers to: that is
		// the head the review saw. Only full commit names are passed on:
		// they reach git.
		if history.IsSHA(r.reviewed) {
			rc.CommitID, rc.OriginalCommitID = r.reviewed, r.reviewed
		}
		if root, ok := roots[at]; ok {
			rc.InReplyTo = root
		} else {
			roots[at] = r.ID
		}
		out = append(out, rc)
	}
	return out, nil
}

type giteaIssue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	State       string    `json:"state"`
	PullRequest *struct{} `json:"pull_request"`
}

// Issue fetches one issue (or pull request, addressed as an issue).
func (c *Gitea) Issue(ctx context.Context, number int) (*Issue, error) {
	var raw giteaIssue
	if err := c.getJSON(ctx, fmt.Sprintf("%s/issues/%d", c.path, number), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	if !c.ours(raw.HTMLURL, number) {
		return nil, ErrNotFound
	}
	return &Issue{Number: raw.Number, Ref: fmt.Sprintf("#%d", raw.Number), Title: raw.Title, Body: raw.Body,
		URL: raw.HTMLURL, State: raw.State, IsPullRequest: raw.PullRequest != nil}, nil
}
