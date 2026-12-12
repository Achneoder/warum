package forge

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
)

// BitbucketHost is Bitbucket Cloud. Bitbucket Data Center has another API
// and is not supported (see docs/adr/0016-bitbucket-cloud.md).
const BitbucketHost = "bitbucket.org"

// BitbucketConfig configures a Bitbucket Cloud provider.
type BitbucketConfig struct {
	Repo Repo
	// Token is an access token (of the repository, project or workspace),
	// or, with Email, an Atlassian account's API token. Optional.
	Token string
	Email string
	Cache Cache // optional
	// BaseURL overrides the API endpoint (tests only).
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
}

// Bitbucket is a Provider for one repository on Bitbucket Cloud.
type Bitbucket struct {
	apiClient
	repo Repo
	path string // /repositories/workspace/slug
	web  string // https://bitbucket.org/workspace/slug
}

// NewBitbucket returns a provider for cfg.Repo, which must be on
// bitbucket.org.
func NewBitbucket(cfg BitbucketConfig) (*Bitbucket, error) {
	r := cfg.Repo
	if r.Host != BitbucketHost {
		return nil, fmt.Errorf("%w %q", ErrUnsupportedHost, r.Host)
	}
	for _, s := range []string{r.Owner, r.Name} {
		if !segmentPattern.MatchString(s) || s == "." || s == ".." {
			return nil, fmt.Errorf("invalid repository %q", r)
		}
	}
	prefix, token := "Bearer ", cfg.Token
	if cfg.Email != "" && cfg.Token != "" {
		prefix, token = "Basic ", base64.StdEncoding.EncodeToString([]byte(cfg.Email+":"+cfg.Token))
	}
	login := "set BITBUCKET_TOKEN to an access token, or BITBUCKET_EMAIL and BITBUCKET_API_TOKEN"
	return &Bitbucket{
		apiClient: newAPIClient("Bitbucket", r.Host, cfg.BaseURL, "https://api.bitbucket.org/2.0", prefix, token, login,
			cfg.Cache, cfg.HTTPClient, cfg.UserAgent),
		repo: r,
		path: "/repositories/" + r.Owner + "/" + r.Name,
		web:  "https://" + BitbucketHost + "/" + r.Owner + "/" + r.Name,
	}, nil
}

// Repo returns the repository this provider is scoped to.
func (c *Bitbucket) Repo() Repo { return c.repo }

// CommitURL implements Provider.
func (c *Bitbucket) CommitURL(sha string) string { return c.web + "/commits/" + sha }

var (
	// bbMerge is the subject Bitbucket writes for merges of every kind:
	// "Merged in branch (pull request #12)".
	bbMerge    = regexp.MustCompile(`^Merged in \S+ \(pull request #(\d{1,7})\)`)
	bbPullWord = regexp.MustCompile(`(?i)\b(?:pull request|PR) #(\d{1,7})\b`)
	bbPullURL  = regexp.MustCompile(`https://bitbucket\.org/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/pull-requests/(\d{1,7})\b`)
)

// PullNumberFromCommit recognises Bitbucket's merge commits.
func (c *Bitbucket) PullNumberFromCommit(subject, _ string) (int, bool) {
	if m := bbMerge.FindStringSubmatch(subject); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, n > 0
	}
	return 0, false
}

// Refs implements Provider. Bitbucket Cloud has no issues any more (its
// tracker was retired), so references are to pull requests only: "pull
// request #12" (or "PR #12") and links to them. A bare #12 named an issue
// and names nothing now.
func (c *Bitbucket) Refs(text string) []Ref {
	text = htmlComment.ReplaceAllString(text, "")
	var hits []refHit
	for _, m := range bbPullURL.FindAllStringSubmatchIndex(text, -1) {
		if c.repo.Same(text[m[2]:m[3]], text[m[4]:m[5]]) {
			hits = addRef(hits, text, m[0], text[m[6]:m[7]], PullRef)
		}
	}
	for _, m := range bbPullWord.FindAllStringSubmatchIndex(text, -1) {
		hits = addRef(hits, text, m[0], text[m[2]:m[3]], PullRef)
	}
	return orderRefs(hits)
}

type bbUser struct {
	DisplayName string `json:"display_name"`
	Nickname    string `json:"nickname"`
	Type        string `json:"type"` // "app_user" for apps and bots
	AccountID   string `json:"account_id"`
}

// name is how the user appears; Bitbucket has no login names in its API.
func (u bbUser) name() string {
	if u.Nickname != "" {
		return u.Nickname
	}
	return u.DisplayName
}

type bbLinks struct {
	HTML struct {
		Href string `json:"href"`
	} `json:"html"`
}

type bbPull struct {
	ID          int        `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	State       string     `json:"state"` // OPEN, MERGED, DECLINED, SUPERSEDED
	Author      bbUser     `json:"author"`
	ClosedOn    *time.Time `json:"closed_on"`
	Links       bbLinks    `json:"links"`
}

func (p bbPull) convert() PullRequest {
	pr := PullRequest{Number: p.ID, Ref: fmt.Sprintf("#%d", p.ID), Title: p.Title, Body: p.Description,
		URL: p.Links.HTML.Href, Author: p.Author.name()}
	switch p.State {
	case "OPEN":
		pr.State = "open"
	case "MERGED":
		pr.State, pr.MergedAt = "merged", p.ClosedOn
	default:
		pr.State = "closed"
	}
	return pr
}

// ours reports whether a web URL is that of pull request n of this
// repository.
func (c *Bitbucket) ours(webURL string, n int) bool {
	return strings.EqualFold(webURL, fmt.Sprintf("%s/pull-requests/%d", c.web, n))
}

// maxPullsPerCommit bounds the pull requests fetched for one commit.
const maxPullsPerCommit = 10

// PullRequestsForCommit returns the pull requests that contain sha.
// Bitbucket answers only once it has indexed the repository; until then
// there is no answer, and the merge commit's subject may still tell.
func (c *Bitbucket) PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error) {
	if !isHex(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	var prs []PullRequest
	for page := 1; page <= maxPages && len(prs) < maxPullsPerCommit; page++ {
		var raw struct {
			Values []struct {
				ID    int     `json:"id"`
				Links bbLinks `json:"links"`
			} `json:"values"`
			Next string `json:"next"`
		}
		err := c.getJSON(ctx, fmt.Sprintf("%s/commit/%s/pullrequests?pagelen=50&page=%d", c.path, sha, page), ttlPullsFound, true, &raw)
		switch {
		case errors.Is(err, errNotReady):
			return nil, nil
		case errors.Is(err, ErrNotFound) && page == 1:
			// Bitbucket does not know the commit, or the repository is out
			// of reach: the repository itself tells which. Uncached: access
			// may have been taken away since.
			if _, err := c.get(ctx, c.path); err != nil {
				return nil, err
			}
			return nil, nil
		case err != nil:
			return nil, err
		}
		for _, v := range raw.Values {
			if len(prs) == maxPullsPerCommit {
				break
			}
			if !c.ours(v.Links.HTML.Href, v.ID) {
				continue
			}
			pr, err := c.PullRequest(ctx, v.ID)
			if err != nil {
				return nil, err
			}
			prs = append(prs, *pr)
		}
		if raw.Next == "" || len(raw.Values) == 0 {
			break
		}
	}
	return prs, nil
}

// PullRequest fetches one pull request.
func (c *Bitbucket) PullRequest(ctx context.Context, number int) (*PullRequest, error) {
	var raw bbPull
	// closed_on is left out unless asked for.
	if err := c.getJSON(ctx, fmt.Sprintf("%s/pullrequests/%d?fields=%%2Bclosed_on", c.path, number), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	if !c.ours(raw.Links.HTML.Href, number) {
		return nil, ErrNotFound
	}
	p := raw.convert()
	return &p, nil
}

type bbInline struct {
	Path      string `json:"path"`
	From      *int   `json:"from"` // the line on the old side
	To        *int   `json:"to"`   // the line on the new side
	StartTo   *int   `json:"start_to"`
	Context   string `json:"context_lines"`
	Outdated  bool   `json:"outdated"`
	SourceRev string `json:"src_rev"`
}

type bbComment struct {
	ID      int64 `json:"id"`
	Content struct {
		Raw string `json:"raw"`
	} `json:"content"`
	User      bbUser    `json:"user"`
	CreatedOn time.Time `json:"created_on"`
	Deleted   bool      `json:"deleted"`
	Pending   bool      `json:"pending"`
	Parent    *struct {
		ID int64 `json:"id"`
	} `json:"parent"`
	Inline *bbInline `json:"inline"`
	Links  bbLinks   `json:"links"`
}

// ReviewComments lists the comments on lines of a pull request, as
// discussions: a reply points to the first surviving comment of its
// thread. Where a discussion's lines are, and in which commit, Bitbucket
// tells only comment by comment, so that is asked for the first comment of
// each discussion only.
func (c *Bitbucket) ReviewComments(ctx context.Context, number int) ([]ReviewComment, error) {
	var all []bbComment
	for page := 1; page <= maxPages; page++ {
		var raw struct {
			Values []bbComment `json:"values"`
			Next   string      `json:"next"`
		}
		path := fmt.Sprintf("%s/pullrequests/%d/comments?pagelen=100&page=%d", c.path, number, page)
		if err := c.getJSON(ctx, path, ttlContent, false, &raw); err != nil {
			return nil, err
		}
		all = append(all, raw.Values...)
		if raw.Next == "" || len(raw.Values) == 0 {
			break
		}
	}
	parent := map[int64]int64{}
	for _, cm := range all {
		if cm.Parent != nil {
			parent[cm.ID] = cm.Parent.ID
		}
	}
	// top is the comment a thread started with, deleted or not.
	top := func(id int64) int64 {
		for range len(parent) + 1 {
			p, ok := parent[id]
			if !ok {
				break
			}
			id = p
		}
		return id
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].CreatedOn.Equal(all[j].CreatedOn) {
			return all[i].CreatedOn.Before(all[j].CreatedOn)
		}
		return all[i].ID < all[j].ID
	})
	names := map[string]string{} // who is who, for mentions
	for _, cm := range all {
		if cm.User.AccountID != "" {
			names[cm.User.AccountID] = cm.User.name()
		}
	}
	roots := map[int64]ReviewComment{} // by thread
	commits := map[string]string{}     // short commit names made full
	var out []ReviewComment
	for _, cm := range all {
		if cm.Deleted || cm.Pending || cm.Inline == nil || cm.Inline.Path == "" {
			continue
		}
		rc := ReviewComment{ID: cm.ID, Path: cm.Inline.Path, Body: mentionNames(cm.Content.Raw, names), Author: cm.User.name(),
			AuthorID: cm.User.AccountID, AuthorIsBot: cm.User.Type == "app_user", URL: cm.Links.HTML.Href, CreatedAt: cm.CreatedOn, Side: "RIGHT"}
		thread := top(cm.ID)
		if root, ok := roots[thread]; ok {
			rc.InReplyTo, rc.Path = root.ID, root.Path
			rc.Side, rc.Line, rc.StartLine, rc.CommitID = root.Side, root.Line, root.StartLine, root.CommitID
			rc.OriginalLine, rc.OriginalStartLine, rc.OriginalCommitID = root.OriginalLine, root.OriginalStartLine, root.OriginalCommitID
			out = append(out, rc)
			continue
		}
		if cm.Inline.To == nil {
			rc.Side = "LEFT" // on removed lines: no lines to place
		} else if err := c.place(ctx, number, cm.ID, commits, &rc); err != nil {
			return nil, err
		}
		roots[thread] = rc
		out = append(out, rc)
	}
	return out, nil
}

var bbMention = regexp.MustCompile(`@\{([^{}\s]{1,128})\}`)

// mentionNames writes mentions, which Bitbucket stores as @{account id},
// with the names of the people known; others stay as they are.
func mentionNames(body string, names map[string]string) string {
	return bbMention.ReplaceAllStringFunc(body, func(m string) string {
		if n, ok := names[m[2:len(m)-1]]; ok {
			return "@" + n
		}
		return m
	})
}

// place sets where the first comment of a discussion is: its file, lines,
// the commit they refer to and the diff that shows them, all from one
// answer, so they agree. A comment on removed lines has no new-side lines.
// commits remembers the short commit names already made full.
func (c *Bitbucket) place(ctx context.Context, number int, id int64, commits map[string]string, rc *ReviewComment) error {
	var pos struct {
		Inline *bbInline `json:"inline"`
	}
	// The commit a comment's lines refer to (src_rev) is the pull
	// request's latest if they are unchanged since (Bitbucket moves them
	// along), else the one it was written on. Neither it nor whether the
	// comment is outdated comes in the list of comments. Only "inline.*"
	// brings the diff (naming inline.context_lines drops it), and src_rev
	// must be named besides.
	path := fmt.Sprintf("%s/pullrequests/%d/comments/%d?fields=inline.*,inline.src_rev", c.path, number, id)
	if err := c.getJSON(ctx, path, ttlContent, false, &pos); err != nil {
		return err
	}
	in := pos.Inline
	if in == nil || in.Path == "" {
		return nil
	}
	rc.Path = in.Path
	if in.To == nil || *in.To < 1 {
		rc.Side = "LEFT"
		return nil
	}
	commit, ok := commits[in.SourceRev]
	if !ok {
		var err error
		if commit, err = c.fullCommit(ctx, in.SourceRev); err != nil {
			return err
		}
		commits[in.SourceRev] = commit
	}
	line, start := *in.To, 0
	if in.StartTo != nil && *in.StartTo >= 1 && *in.StartTo < line {
		start = *in.StartTo
	}
	rc.OriginalLine, rc.OriginalStartLine, rc.OriginalCommitID = line, start, commit
	if !in.Outdated {
		rc.Line, rc.StartLine, rc.CommitID = line, start, commit
	}
	rc.DiffHunk = hunkUpTo(in.Context, line)
	return nil
}

// fullCommit turns the short commit name Bitbucket gives into the full one
// git needs; "" if there is none.
func (c *Bitbucket) fullCommit(ctx context.Context, rev string) (string, error) {
	if rev == "" || !isHex(rev) || len(rev) > 40 {
		return "", nil
	}
	if history.IsSHA(rev) {
		return rev, nil
	}
	var raw struct {
		Hash string `json:"hash"`
	}
	err := c.getJSON(ctx, c.path+"/commit/"+rev+"?fields=hash", ttlPullsFound, false, &raw)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !history.IsSHA(raw.Hash) || !strings.HasPrefix(raw.Hash, rev) {
		return "", nil
	}
	return raw.Hash, nil
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// hunkUpTo cuts a diff down to end with new-side line `line`: Bitbucket
// shows a few lines on either side of the commented one. "" if the diff
// does not show that line.
func hunkUpTo(diff string, line int) string {
	var out []string
	next := 0 // the new-side number of the next line; 0 before a hunk
	for _, l := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			next, _ = strconv.Atoi(m[1])
			out = append(out, l)
			continue
		}
		if next == 0 {
			continue // the file names before the first hunk
		}
		if strings.HasPrefix(l, "-") || strings.HasPrefix(l, `\`) {
			out = append(out, l)
			continue
		}
		if next > line {
			break
		}
		out = append(out, l)
		if next == line {
			return strings.Join(out, "\n") + "\n"
		}
		next++
	}
	return ""
}

// Issue implements Provider. Bitbucket Cloud retired its issue tracker, so
// there are none.
func (c *Bitbucket) Issue(context.Context, int) (*Issue, error) { return nil, ErrNotFound }
