package forge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
)

// GitHubHost is the only host the GitHub provider talks to. Credentials are
// never sent anywhere else (see docs/adr/0007-send-credentials-only-to-their-host.md).
const GitHubHost = "github.com"

const (
	defaultAPI      = "https://api.github.com"
	maxResponseSize = 10 << 20
	maxPages        = 10
	perPage         = 100

	ttlPullsFound = 30 * 24 * time.Hour // which PR merged a commit never changes
	ttlPullsEmpty = time.Hour           // but one may still be opened
	ttlContent    = 24 * time.Hour      // descriptions and comments get edited
)

// ErrUnsupportedHost is returned for repositories not hosted on github.com.
var ErrUnsupportedHost = errors.New("unsupported host")

// Cache stores raw API responses.
type Cache interface {
	Get(key string, maxAge time.Duration) ([]byte, bool)
	Put(key string, data []byte) error
}

// GitHubConfig configures a GitHub provider.
type GitHubConfig struct {
	Repo  Repo
	Token string // optional; without it only public repositories work
	Cache Cache  // optional
	// BaseURL overrides the API endpoint (tests only).
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
}

// GitHub is a Provider for one repository on github.com.
type GitHub struct {
	repo      Repo
	base      string
	token     string
	cache     Cache
	http      *http.Client
	userAgent string
}

// NewGitHub returns a provider for cfg.Repo, which must be on github.com.
func NewGitHub(cfg GitHubConfig) (*GitHub, error) {
	if cfg.Repo.Host != GitHubHost {
		return nil, fmt.Errorf("%w %q", ErrUnsupportedHost, cfg.Repo.Host)
	}
	if !segmentPattern.MatchString(cfg.Repo.Owner) || !segmentPattern.MatchString(cfg.Repo.Name) {
		return nil, fmt.Errorf("invalid repository %q", cfg.Repo)
	}
	c := &GitHub{
		repo:      cfg.Repo,
		base:      strings.TrimSuffix(cfg.BaseURL, "/"),
		token:     cfg.Token,
		cache:     cfg.Cache,
		http:      cfg.HTTPClient,
		userAgent: cfg.UserAgent,
	}
	if c.base == "" {
		c.base = defaultAPI
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	if c.userAgent == "" {
		c.userAgent = "warum"
	}
	return c, nil
}

// Repo returns the repository this provider is scoped to.
func (c *GitHub) Repo() Repo { return c.repo }

// Refs implements Provider.
func (c *GitHub) Refs(text string) []Ref { return FindRefs(text, c.repo) }

// PullNumberFromCommit implements Provider.
func (c *GitHub) PullNumberFromCommit(subject, _ string) (int, bool) {
	return PullNumberFromSubject(subject)
}

// CommitURL implements Provider.
func (c *GitHub) CommitURL(sha string) string {
	return fmt.Sprintf("https://github.com/%s/%s/commit/%s", c.repo.Owner, c.repo.Name, sha)
}

type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

type ghPull struct {
	Number         int        `json:"number"`
	Title          string     `json:"title"`
	Body           string     `json:"body"`
	HTMLURL        string     `json:"html_url"`
	State          string     `json:"state"`
	MergedAt       *time.Time `json:"merged_at"`
	User           ghUser     `json:"user"`
	Head           ghBranch   `json:"head"`
	Base           ghBranch   `json:"base"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
}

// ghBranch is one side of a pull request. Repo is null when the fork it
// came from was deleted.
type ghBranch struct {
	SHA  string `json:"sha"`
	Ref  string `json:"ref"`
	Repo *struct {
		ID int64 `json:"id"`
	} `json:"repo"`
}

func (p ghPull) convert() PullRequest {
	state := p.State
	if p.MergedAt != nil {
		state = "merged"
	}
	pr := PullRequest{Number: p.Number, Ref: fmt.Sprintf("#%d", p.Number), Title: p.Title, Body: p.Body, URL: p.HTMLURL,
		State: state, Author: p.User.Login, MergedAt: p.MergedAt}
	// Only full commit names are passed on: they reach git. Before the
	// merge, merge_commit_sha names a test merge, not history.
	if history.IsSHA(p.Head.SHA) {
		pr.Head = p.Head.SHA
	}
	if p.MergedAt != nil && history.IsSHA(p.MergeCommitSHA) {
		pr.MergeCommit = p.MergeCommitSHA
	}
	pr.Base = p.Base.Ref
	if p.Head.Repo != nil && p.Base.Repo != nil && p.Head.Repo.ID == p.Base.Repo.ID {
		pr.Branch = p.Head.Ref
	}
	return pr
}

// PullRequestsForCommit lists the pull requests that contain sha.
func (c *GitHub) PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error) {
	if !isHex(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	var raw []ghPull
	path := c.repoPath("/commits/" + sha + "/pulls")
	if err := c.getJSON(ctx, path, ttlPullsFound, true, &raw); err != nil {
		return nil, err
	}
	out := make([]PullRequest, 0, len(raw))
	for _, p := range raw {
		out = append(out, p.convert())
	}
	return out, nil
}

// PullRequest fetches one pull request.
func (c *GitHub) PullRequest(ctx context.Context, number int) (*PullRequest, error) {
	var raw ghPull
	if err := c.getJSON(ctx, c.repoPath(fmt.Sprintf("/pulls/%d", number)), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	p := raw.convert()
	return &p, nil
}

type ghComment struct {
	ID                int64     `json:"id"`
	InReplyToID       int64     `json:"in_reply_to_id"`
	Path              string    `json:"path"`
	Line              *int      `json:"line"`
	OriginalLine      *int      `json:"original_line"`
	StartLine         *int      `json:"start_line"`
	OriginalStartLine *int      `json:"original_start_line"`
	CommitID          string    `json:"commit_id"`
	OriginalCommitID  string    `json:"original_commit_id"`
	Side              string    `json:"side"`
	DiffHunk          string    `json:"diff_hunk"`
	Body              string    `json:"body"`
	HTMLURL           string    `json:"html_url"`
	CreatedAt         time.Time `json:"created_at"`
	User              ghUser    `json:"user"`
	SubjectType       string    `json:"subject_type"`
}

// ReviewComments lists the line comments of a pull request's reviews.
func (c *GitHub) ReviewComments(ctx context.Context, number int) ([]ReviewComment, error) {
	var out []ReviewComment
	for page := 1; page <= maxPages; page++ {
		var raw []ghComment
		path := c.repoPath(fmt.Sprintf("/pulls/%d/comments?per_page=%d&page=%d", number, perPage, page))
		if err := c.getJSON(ctx, path, ttlContent, false, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			rc := ReviewComment{ID: r.ID, InReplyTo: r.InReplyToID, Path: r.Path, DiffHunk: r.DiffHunk,
				Body: r.Body, Author: r.User.Login, AuthorIsBot: r.User.Type == "Bot", URL: r.HTMLURL,
				CreatedAt: r.CreatedAt, Side: r.Side, Line: deref(r.Line), OriginalLine: deref(r.OriginalLine),
				StartLine: deref(r.StartLine), OriginalStartLine: deref(r.OriginalStartLine), OnFile: r.SubjectType == "file"}
			// Only full commit names are passed on: they reach git.
			if history.IsSHA(r.CommitID) {
				rc.CommitID = r.CommitID
			}
			if history.IsSHA(r.OriginalCommitID) {
				rc.OriginalCommitID = r.OriginalCommitID
			}
			out = append(out, rc)
		}
		if len(raw) < perPage {
			break
		}
	}
	return out, nil
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

type ghIssue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	State       string    `json:"state"`
	PullRequest *struct{} `json:"pull_request"`
}

// Issue fetches one issue (or pull request, addressed as an issue).
func (c *GitHub) Issue(ctx context.Context, number int) (*Issue, error) {
	var raw ghIssue
	if err := c.getJSON(ctx, c.repoPath(fmt.Sprintf("/issues/%d", number)), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	return &Issue{Number: raw.Number, Ref: fmt.Sprintf("#%d", raw.Number), Title: raw.Title, Body: raw.Body, URL: raw.HTMLURL,
		State: raw.State, IsPullRequest: raw.PullRequest != nil}, nil
}

func (c *GitHub) repoPath(suffix string) string {
	return "/repos/" + c.repo.Owner + "/" + c.repo.Name + suffix
}

// getJSON fetches path, from the cache when fresh enough, and decodes it into
// out. With shortIfEmpty, an empty list is cached only briefly: "no pull
// request yet" may change soon, a found pull request will not.
func (c *GitHub) getJSON(ctx context.Context, path string, maxAge time.Duration, shortIfEmpty bool, out any) error {
	key := c.base + path
	if c.cache != nil {
		if b, ok := c.cache.Get(key, maxAge); ok && json.Unmarshal(b, out) == nil {
			return nil
		}
		if shortIfEmpty {
			if b, ok := c.cache.Get(key+"#empty", ttlPullsEmpty); ok && json.Unmarshal(b, out) == nil {
				return nil
			}
		}
	}
	body, err := c.get(ctx, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("GitHub returned unexpected data for %s: %w", path, err)
	}
	if c.cache != nil {
		if shortIfEmpty && strings.TrimSpace(string(body)) == "[]" {
			key += "#empty"
		}
		_ = c.cache.Put(key, body)
	}
	return nil
}

func (c *GitHub) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", c.userAgent)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub unreachable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return body, nil
	}
	var apiErr struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &apiErr)
	switch resp.StatusCode {
	case http.StatusNotFound:
		if c.token == "" {
			return nil, fmt.Errorf("%w (private repository? no GitHub token found: set GH_TOKEN or run 'gh auth login')", ErrNotFound)
		}
		return nil, ErrNotFound
	case http.StatusUnauthorized:
		return nil, errors.New("GitHub rejected the token (401); check GH_TOKEN or 'gh auth status'")
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			hint := ""
			if c.token == "" {
				hint = "; authenticate (GH_TOKEN or 'gh auth login') for a higher limit"
			}
			return nil, fmt.Errorf("GitHub rate limit reached%s", hint)
		}
		return nil, fmt.Errorf("GitHub refused the request (%d): %s", resp.StatusCode, apiErr.Message)
	default:
		return nil, fmt.Errorf("GitHub answered %d: %s", resp.StatusCode, apiErr.Message)
	}
}

func isHex(s string) bool {
	if len(s) < 4 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

var _ CommitReader = (*GitHub)(nil)

// PullRequestCommits implements CommitReader.
func (c *GitHub) PullRequestCommits(ctx context.Context, number int) ([]PullCommit, error) {
	var out []PullCommit
	for page := 1; page <= MaxPullCommits/perPage+1 && len(out) < MaxPullCommits; page++ {
		var raw []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
				Author  struct {
					Name string    `json:"name"`
					Date time.Time `json:"date"`
				} `json:"author"`
			} `json:"commit"`
			Parents []struct{} `json:"parents"`
		}
		path := c.repoPath(fmt.Sprintf("/pulls/%d/commits?per_page=%d&page=%d", number, perPage, page))
		if err := c.getJSON(ctx, path, ttlContent, false, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			// Only full commit names are passed on.
			if history.IsSHA(r.SHA) && len(out) < MaxPullCommits {
				out = append(out, PullCommit{SHA: r.SHA, Message: r.Commit.Message,
					Author: r.Commit.Author.Name, Date: r.Commit.Author.Date, Merge: len(r.Parents) > 1})
			}
		}
		if len(raw) < perPage {
			break
		}
	}
	return out, nil
}

// maxCommitFiles is how many changed files GitHub lists of a commit at once.
const maxCommitFiles = 300

// CommitFiles implements CommitReader. A commit does not change, so the
// answer is kept long. A commit that changes more files than GitHub lists
// at once is an error rather than a partial answer.
func (c *GitHub) CommitFiles(ctx context.Context, sha string) ([]ChangedFile, error) {
	if !history.IsSHA(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	var raw struct {
		Files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
			Patch            string `json:"patch"`
		} `json:"files"`
	}
	if err := c.getJSON(ctx, c.repoPath("/commits/"+sha), ttlPullsFound, false, &raw); err != nil {
		return nil, err
	}
	if len(raw.Files) >= maxCommitFiles {
		// The rest are on further pages: a change to the file asked about
		// may be among them.
		return nil, fmt.Errorf("commit %.10s changes more files than the code host lists at once", sha)
	}
	out := make([]ChangedFile, 0, len(raw.Files))
	for _, f := range raw.Files {
		out = append(out, ChangedFile{Path: f.Filename, PreviousPath: f.PreviousFilename, Patch: f.Patch})
	}
	return out, nil
}

// FileAt implements FileReader: path as it was in commit, through the
// contents API (files up to 1 MB). Commits do not change, so the answer is
// kept long.
func (c *GitHub) FileAt(ctx context.Context, commit, path string) ([]byte, error) {
	if !history.IsSHA(commit) || !validFilePath(path) {
		return nil, fmt.Errorf("invalid file %s:%s", commit, path)
	}
	segs := strings.Split(path, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	var raw struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
	}
	if err := c.getJSON(ctx, c.repoPath("/contents/"+strings.Join(segs, "/")+"?ref="+commit), ttlPullsFound, false, &raw); err != nil {
		return nil, err
	}
	// GitHub answers for a symbolic link with the file it points to, under
	// that file's path: only the path asked for is this file.
	if raw.Type != "file" || raw.Path != path || raw.Encoding != "base64" {
		return nil, fmt.Errorf("%s at %.10s cannot be read through the API", path, commit)
	}
	data, err := base64.StdEncoding.DecodeString(raw.Content) // skips the line breaks GitHub puts in
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileSize {
		return nil, ErrFileTooLarge
	}
	return data, nil
}
