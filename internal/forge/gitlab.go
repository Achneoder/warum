package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
)

// GitLabHost is the GitLab instance warum knows without being told.
// Self-hosted instances are used only once the user names them (see
// docs/adr/0014-gitlab-and-self-hosted-instances.md).
const GitLabHost = "gitlab.com"

// GitLabConfig configures a GitLab provider.
type GitLabConfig struct {
	Repo  Repo
	Token string // optional; for Repo.Host only
	Cache Cache  // optional
	// BaseURL overrides the API endpoint (tests only).
	BaseURL    string
	HTTPClient *http.Client
	UserAgent  string
}

// GitLab is a Provider for one project on a GitLab instance.
type GitLab struct {
	repo      Repo
	base      string // https://host/api/v4
	project   string // the project path, escaped as one segment
	web       string // https://host/group/project
	token     string
	cache     Cache
	http      *http.Client
	userAgent string
}

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// ValidHost reports whether host is a plain DNS name (no port, user,
// path or IP literal tricks), fit to build a URL from.
func ValidHost(host string) bool { return len(host) <= 253 && hostPattern.MatchString(host) }

// NewGitLab returns a provider for cfg.Repo on the instance at its host.
// The caller decides that the host is a GitLab instance; the token, if
// any, must be one stored for that host.
func NewGitLab(cfg GitLabConfig) (*GitLab, error) {
	r := cfg.Repo
	if !ValidHost(r.Host) {
		return nil, fmt.Errorf("%w %q", ErrUnsupportedHost, r.Host)
	}
	segments := strings.Split(r.Owner, "/")
	if r.Owner == "" || len(segments) > maxNamespaceDepth || !segmentPattern.MatchString(r.Name) {
		return nil, fmt.Errorf("invalid repository %q", r)
	}
	for _, s := range append(segments, r.Name) {
		if !segmentPattern.MatchString(s) || s == "." || s == ".." {
			return nil, fmt.Errorf("invalid repository %q", r)
		}
	}
	c := &GitLab{
		repo:      r,
		base:      strings.TrimSuffix(cfg.BaseURL, "/"),
		project:   url.PathEscape(r.Owner + "/" + r.Name),
		web:       "https://" + r.Host + "/" + r.Owner + "/" + r.Name,
		token:     cfg.Token,
		cache:     cfg.Cache,
		http:      cfg.HTTPClient,
		userAgent: cfg.UserAgent,
	}
	if c.base == "" {
		c.base = "https://" + r.Host + "/api/v4"
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	if c.userAgent == "" {
		c.userAgent = "warum"
	}
	return c, nil
}

// Repo returns the project this provider is scoped to.
func (c *GitLab) Repo() Repo { return c.repo }

// CommitURL implements Provider.
func (c *GitLab) CommitURL(sha string) string { return c.web + "/-/commit/" + sha }

type glUser struct {
	Username string `json:"username"`
	Bot      bool   `json:"bot"`
}

// projectBot matches the users GitLab creates for project and group
// access tokens, whose notes carry no bot flag.
var projectBot = regexp.MustCompile(`^(project|group)_\d+_bot(_[0-9a-f]+)?$`)

func (u glUser) isBot() bool { return u.Bot || projectBot.MatchString(u.Username) }

type glMergeRequest struct {
	IID         int        `json:"iid"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	WebURL      string     `json:"web_url"`
	State       string     `json:"state"`
	MergedAt    *time.Time `json:"merged_at"`
	Author      glUser     `json:"author"`
}

func (m glMergeRequest) convert() PullRequest {
	state := m.State
	switch state {
	case "opened":
		state = "open"
	case "locked":
		state = "closed"
	}
	return PullRequest{Number: m.IID, Ref: fmt.Sprintf("!%d", m.IID), Title: m.Title, Body: m.Description, URL: m.WebURL,
		State: state, Author: m.Author.Username, MergedAt: m.MergedAt}
}

// ours reports whether a web URL is that of an object of this project
// (kind "merge_requests" or "issues"): a merge request listed for a
// commit may belong to a fork.
func (c *GitLab) ours(webURL, kind string, number int) bool {
	return strings.EqualFold(webURL, fmt.Sprintf("%s/-/%s/%d", c.web, kind, number))
}

// PullRequestsForCommit lists the merge requests of this project that
// contain sha.
func (c *GitLab) PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error) {
	if !isHex(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	var out []PullRequest
	for page := 1; page <= maxPages; page++ {
		var raw []glMergeRequest
		path := c.projectPath(fmt.Sprintf("/repository/commits/%s/merge_requests?per_page=%d&page=%d", sha, perPage, page))
		if err := c.getJSON(ctx, path, ttlPullsFound, page == 1, &raw); err != nil {
			return nil, err
		}
		for _, m := range raw {
			if c.ours(m.WebURL, "merge_requests", m.IID) {
				out = append(out, m.convert())
			}
		}
		if len(raw) < perPage {
			break
		}
	}
	return out, nil
}

// PullRequest fetches one merge request by the number people write (!12).
func (c *GitLab) PullRequest(ctx context.Context, number int) (*PullRequest, error) {
	var raw glMergeRequest
	if err := c.getJSON(ctx, c.projectPath(fmt.Sprintf("/merge_requests/%d", number)), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	if !c.ours(raw.WebURL, "merge_requests", number) {
		return nil, ErrNotFound
	}
	p := raw.convert()
	return &p, nil
}

type glLineEnd struct {
	NewLine *int `json:"new_line"`
}

type glPosition struct {
	HeadSHA      string `json:"head_sha"`
	NewPath      string `json:"new_path"`
	PositionType string `json:"position_type"`
	NewLine      *int   `json:"new_line"`
	LineRange    *struct {
		Start glLineEnd `json:"start"`
	} `json:"line_range"`
}

type glNote struct {
	ID        int64       `json:"id"`
	Body      string      `json:"body"`
	Author    glUser      `json:"author"`
	CreatedAt time.Time   `json:"created_at"`
	System    bool        `json:"system"`
	Position  *glPosition `json:"position"`
}

type glDiscussion struct {
	Notes []glNote `json:"notes"`
}

// ReviewComments lists the discussions on lines of a merge request. GitLab
// places a comment only in the commit it was written on, so the current
// and original fields are the same; history tells whether the lines
// changed later. GitLab shows no diff hunk either: one is made from the
// file in that commit, read through the API (the instance keeps every
// merge request's commits, even after a squash merge).
func (c *GitLab) ReviewComments(ctx context.Context, number int) ([]ReviewComment, error) {
	mr, err := c.PullRequest(ctx, number)
	if err != nil {
		return nil, err
	}
	var out []ReviewComment
	for page := 1; page <= maxPages; page++ {
		var raw []glDiscussion
		path := c.projectPath(fmt.Sprintf("/merge_requests/%d/discussions?per_page=%d&page=%d", number, perPage, page))
		if err := c.getJSON(ctx, path, ttlContent, false, &raw); err != nil {
			return nil, err
		}
		for _, d := range raw {
			out = append(out, c.discussion(mr.URL, d)...)
		}
		if len(raw) < perPage {
			break
		}
	}
	files := map[string][]string{}
	for i := range out {
		rc := &out[i]
		if rc.InReplyTo != 0 || rc.Side != "RIGHT" || rc.CommitID == "" || rc.Line < 1 {
			continue
		}
		if lines := c.fileAt(ctx, rc.CommitID, rc.Path, files); lines != nil {
			rc.DiffHunk = hunkOf(lines, max(1, rc.StartLine), rc.Line)
		}
	}
	return out, nil
}

// maxFileReads bounds the files read to make hunks for one merge request.
const maxFileReads = 50

// hunkContext is the lines shown above a comment's lines, as GitHub does.
const hunkContext = 3

// fileAt returns the lines of path in commit, read once per call of
// ReviewComments (files) and cached for long: a commit's files never
// change. nil if it cannot be read.
func (c *GitLab) fileAt(ctx context.Context, sha, path string, files map[string][]string) []string {
	key := sha + "\x00" + path
	if lines, ok := files[key]; ok {
		return lines
	}
	if len(files) >= maxFileReads || path == "" {
		return nil
	}
	files[key] = nil
	api := c.projectPath("/repository/files/" + url.PathEscape(path) + "/raw?ref=" + sha)
	body, ok := []byte(nil), false
	if c.cache != nil {
		body, ok = c.cache.Get(c.base+api, ttlPullsFound)
	}
	if !ok {
		b, err := c.get(ctx, api)
		if err != nil {
			return nil
		}
		body = b
		if c.cache != nil {
			_ = c.cache.Put(c.base+api, body)
		}
	}
	lines := strings.Split(strings.TrimSuffix(string(body), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	files[key] = lines
	return lines
}

// hunkOf shows lines start..end of a file, with a few lines above, as the
// new side of a diff hunk. "" if the file is shorter.
func hunkOf(lines []string, start, end int) string {
	if start > end || end > len(lines) {
		return ""
	}
	from := max(1, start-hunkContext)
	var b strings.Builder
	fmt.Fprintf(&b, "@@ -0,0 +%d,%d @@", from, end-from+1)
	for _, l := range lines[from-1 : end] {
		b.WriteString("\n+")
		b.WriteString(l)
	}
	return b.String()
}

// discussion turns a discussion on lines into comments: the first note
// and replies to it. Other discussions give nothing.
func (c *GitLab) discussion(mrURL string, d glDiscussion) []ReviewComment {
	if len(d.Notes) == 0 {
		return nil
	}
	first := d.Notes[0]
	pos := first.Position
	if first.System || pos == nil || pos.PositionType != "text" || pos.NewPath == "" {
		return nil
	}
	root := ReviewComment{ID: first.ID, Path: pos.NewPath, Side: "RIGHT"}
	if pos.NewLine == nil {
		root.Side = "LEFT" // on a removed line
	} else {
		root.Line = *pos.NewLine
		if lr := pos.LineRange; lr != nil && lr.Start.NewLine != nil && *lr.Start.NewLine < root.Line {
			root.StartLine = *lr.Start.NewLine
		}
	}
	// Only full commit names are passed on: they reach git.
	if history.IsSHA(pos.HeadSHA) {
		root.CommitID = pos.HeadSHA
	}
	root.OriginalLine, root.OriginalStartLine, root.OriginalCommitID = root.Line, root.StartLine, root.CommitID
	var out []ReviewComment
	for _, n := range d.Notes {
		if n.System {
			continue
		}
		rc := root
		if n.ID != first.ID {
			rc = ReviewComment{InReplyTo: first.ID, Path: root.Path}
		}
		rc.ID, rc.Body, rc.Author, rc.AuthorIsBot, rc.CreatedAt = n.ID, n.Body, n.Author.Username, n.Author.isBot(), n.CreatedAt
		rc.URL = fmt.Sprintf("%s#note_%d", mrURL, n.ID)
		out = append(out, rc)
	}
	return out
}

type glIssue struct {
	IID         int    `json:"iid"`
	Title       string `json:"title"`
	Description string `json:"description"`
	WebURL      string `json:"web_url"`
	State       string `json:"state"`
}

// Issue fetches one issue (#12; merge requests are !12).
func (c *GitLab) Issue(ctx context.Context, number int) (*Issue, error) {
	var raw glIssue
	if err := c.getJSON(ctx, c.projectPath(fmt.Sprintf("/issues/%d", number)), ttlContent, false, &raw); err != nil {
		return nil, err
	}
	if !c.ours(raw.WebURL, "issues", number) {
		return nil, ErrNotFound
	}
	state := raw.State
	if state == "opened" {
		state = "open"
	}
	return &Issue{Number: raw.IID, Ref: fmt.Sprintf("#%d", raw.IID), Title: raw.Title, Body: raw.Description, URL: raw.WebURL, State: state}, nil
}

var (
	glShortRef     = regexp.MustCompile(`([#!])(\d{1,7})\b`)
	glQualifiedRef = regexp.MustCompile(`([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+)([#!])(\d{1,7})\b`)
	glURLRef       = regexp.MustCompile(`https://([A-Za-z0-9.-]+)/([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+)/-/(issues|merge_requests)/(\d{1,7})\b`)
	glMergeCommit  = regexp.MustCompile(`(?m)^See merge request ([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+)!(\d{1,7})\s*$`)
)

// samePath reports whether a full project path ("group/sub/name") is this
// project.
func (c *GitLab) samePath(path string) bool {
	return strings.EqualFold(path, c.repo.Owner+"/"+c.repo.Name)
}

// Refs implements Provider: #12 is an issue and !12 a merge request, also
// as group/project#12 and as links to this project on this instance.
func (c *GitLab) Refs(text string) []Ref {
	text = htmlComment.ReplaceAllString(text, "")
	var hits []refHit
	for _, m := range glURLRef.FindAllStringSubmatchIndex(text, -1) {
		if strings.EqualFold(text[m[2]:m[3]], c.repo.Host) && c.samePath(text[m[4]:m[5]]) {
			hits = addRef(hits, text, m[0], text[m[8]:m[9]], glKind(text[m[6]:m[7]] == "merge_requests"))
		}
	}
	for _, m := range glQualifiedRef.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && (text[m[0]-1] == '/' || text[m[0]-1] == '.') {
			continue // the tail of a link
		}
		if c.samePath(text[m[2]:m[3]]) {
			hits = addRef(hits, text, m[0], text[m[6]:m[7]], glKind(text[m[4]:m[5]] == "!"))
		}
	}
	for _, m := range glShortRef.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && isRefBlocker(text[m[0]-1]) {
			continue
		}
		hits = addRef(hits, text, m[0], text[m[4]:m[5]], glKind(text[m[2]:m[3]] == "!"))
	}
	return orderRefs(hits)
}

func glKind(pull bool) RefKind {
	if pull {
		return PullRef
	}
	return IssueRef
}

// PullNumberFromCommit recognises GitLab's merge commits, whose message
// ends "See merge request group/project!12". Squash commits name none.
func (c *GitLab) PullNumberFromCommit(_, message string) (int, bool) {
	for _, m := range glMergeCommit.FindAllStringSubmatch(message, -1) {
		if c.samePath(m[1]) {
			var n int
			if _, err := fmt.Sscan(m[2], &n); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

func (c *GitLab) projectPath(suffix string) string { return "/projects/" + c.project + suffix }

// getJSON is GitHub.getJSON for GitLab.
func (c *GitLab) getJSON(ctx context.Context, path string, maxAge time.Duration, shortIfEmpty bool, out any) error {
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
		return fmt.Errorf("GitLab returned unexpected data for %s: %w", path, err)
	}
	if c.cache != nil {
		if shortIfEmpty && strings.TrimSpace(string(body)) == "[]" {
			key += "#empty"
		}
		_ = c.cache.Put(key, body)
	}
	return nil
}

func (c *GitLab) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	// Redirects could lead the token elsewhere; GitLab's API does not need
	// them.
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitLab at %s unreachable: %w", c.repo.Host, err)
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
		Message any    `json:"message"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(body, &apiErr)
	msg := apiErr.Error
	if s, ok := apiErr.Message.(string); ok {
		msg = s
	}
	login := "set GITLAB_TOKEN or run 'glab auth login'"
	if c.repo.Host != GitLabHost {
		login = fmt.Sprintf("run 'glab auth login --hostname %s'", c.repo.Host)
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		if c.token == "" {
			return nil, fmt.Errorf("%w (private project? no GitLab token found: %s)", ErrNotFound, login)
		}
		return nil, ErrNotFound
	case http.StatusUnauthorized:
		if c.token == "" {
			// gitlab.com shows merge request discussions only to signed-in
			// users, even on public projects.
			return nil, fmt.Errorf("GitLab answers this only with a token: %s", login)
		}
		return nil, fmt.Errorf("GitLab rejected the token (401); %s", login)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.StatusCode == http.StatusTooManyRequests || resp.Header.Get("RateLimit-Remaining") == "0" {
			return nil, errors.New("GitLab rate limit reached")
		}
		return nil, fmt.Errorf("GitLab refused the request (%d): %s", resp.StatusCode, msg)
	default:
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, fmt.Errorf("GitLab answered with a redirect (%d); is %s a GitLab instance?", resp.StatusCode, c.repo.Host)
		}
		return nil, fmt.Errorf("GitLab answered %d: %s", resp.StatusCode, msg)
	}
}
