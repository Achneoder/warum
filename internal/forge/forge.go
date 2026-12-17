// Package forge looks up what a code host knows about a commit: the pull
// request that brought it in, the review discussion and linked issues.
package forge

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrNotFound means the host has no such object, or will not admit it to the
// caller (hosts answer "not found" for private repositories without access).
var ErrNotFound = errors.New("not found")

// PullRequest is a pull (or merge) request.
type PullRequest struct {
	Number int `json:"number"`
	// Ref is how people write it on the host: #12, or !12 on GitLab.
	Ref      string     `json:"ref"`
	Title    string     `json:"title"`
	Body     string     `json:"body,omitempty"`
	URL      string     `json:"url"`
	State    string     `json:"state"`
	Author   string     `json:"author,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	// Head is the pull request's last commit, and MergeCommit the commit
	// that brought it in once merged (a merge or squash commit): full
	// names, or empty where the host does not say.
	Head        string `json:"-"`
	MergeCommit string `json:"-"`
	// Base is the branch the pull request was opened against. Branch is
	// the one it was opened from, if that is in the same repository: a
	// branch of a fork can share a name with one here. Empty where the
	// host does not say.
	Base   string `json:"-"`
	Branch string `json:"-"`
}

// IsMergeRequest reports whether the host calls it a merge request.
func (p PullRequest) IsMergeRequest() bool { return strings.HasPrefix(p.Ref, "!") }

// ReviewComment is a comment on a line of a pull request's diff.
type ReviewComment struct {
	ID           int64  `json:"id"`
	InReplyTo    int64  `json:"in_reply_to,omitempty"`
	Path         string `json:"path"`
	Line         int    `json:"line,omitempty"`
	OriginalLine int    `json:"original_line,omitempty"`
	// StartLine and OriginalStartLine are set when the comment covers
	// several lines, up to Line and OriginalLine. Line and StartLine refer
	// to CommitID, the pull request's latest commit; they are 0 when the
	// comment is outdated. The original fields refer to OriginalCommitID,
	// the commit the comment was written on.
	StartLine         int `json:"start_line,omitempty"`
	OriginalStartLine int `json:"original_start_line,omitempty"`
	// OnFile is set for a comment on the whole file rather than on lines;
	// its line fields are 0.
	OnFile           bool   `json:"on_file,omitempty"`
	CommitID         string `json:"-"`
	OriginalCommitID string `json:"-"`
	// Side is "LEFT" for a comment on removed lines, "RIGHT" otherwise.
	Side     string `json:"-"`
	DiffHunk string `json:"-"`
	Body     string `json:"body"`
	Author   string `json:"author,omitempty"`
	// AuthorID tells people apart where Author, a display name, need not
	// be unique (Bitbucket); empty where Author is a unique login.
	AuthorID    string    `json:"-"`
	AuthorIsBot bool      `json:"-"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
}

// Identity is who wrote the comment: AuthorID where the host has one,
// else Author.
func (c ReviewComment) Identity() string {
	if c.AuthorID != "" {
		return c.AuthorID
	}
	return c.Author
}

// Issue is an issue, or a pull request referenced like one.
type Issue struct {
	Number int `json:"number"`
	// Ref is how people write it on the host: #12, or !12 for a GitLab
	// merge request.
	Ref           string `json:"ref"`
	Title         string `json:"title"`
	Body          string `json:"body,omitempty"`
	URL           string `json:"url"`
	State         string `json:"state"`
	IsPullRequest bool   `json:"is_pull_request,omitempty"`
}

// Provider is a code host scoped to exactly one repository. Implementations
// must never return data from any other repository.
//
// Pull requests are GitLab's merge requests; their numbers are the ones
// people write (GitLab's iid).
type Provider interface {
	Repo() Repo
	PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error)
	PullRequest(ctx context.Context, number int) (*PullRequest, error)
	// ReviewComments lists the comments on lines of a pull request. DiffHunk
	// ends with the commented lines; it is empty if they cannot be shown.
	ReviewComments(ctx context.Context, number int) ([]ReviewComment, error)
	Issue(ctx context.Context, number int) (*Issue, error)
	// Refs lists the references in text that point into the repository,
	// in the host's syntax.
	Refs(text string) []Ref
	// PullNumberFromCommit recognises the pull request a merge or squash
	// commit names in its message, as the host writes it.
	PullNumberFromCommit(subject, message string) (int, bool)
	// CommitURL is the web page of a commit.
	CommitURL(sha string) string
}

// CommitReader is implemented by providers that can list the commits of a
// pull request and what each changed: to find, inside a pull request that
// integrated others, the one that brought a line.
type CommitReader interface {
	// PullRequestCommits lists a pull request's commits, oldest first, at
	// most MaxPullCommits.
	PullRequestCommits(ctx context.Context, number int) ([]PullCommit, error)
	// CommitFiles lists the files a commit changed, with their patches.
	CommitFiles(ctx context.Context, sha string) ([]ChangedFile, error)
}

// MaxPullCommits bounds the commits PullRequestCommits lists.
const MaxPullCommits = 250

// PullCommit is a commit of a pull request.
type PullCommit struct {
	SHA     string    `json:"sha"`
	Message string    `json:"message"`
	Author  string    `json:"author,omitempty"`
	Date    time.Time `json:"date,omitzero"`
	// Merge is set for a commit with more than one parent.
	Merge bool `json:"merge,omitempty"`
}

// Subject is the first line of the commit's message.
func (c PullCommit) Subject() string {
	s, _, _ := strings.Cut(c.Message, "\n")
	return s
}

// ChangedFile is a file a commit changed. Patch is its unified diff, empty
// for binary files and for changes too large to show.
type ChangedFile struct {
	Path         string `json:"path"`
	PreviousPath string `json:"previous_path,omitempty"`
	Patch        string `json:"patch,omitempty"`
}

// MaxFileSize bounds the files a FileReader reads.
const MaxFileSize = 1 << 20

// ErrFileTooLarge is returned for files above MaxFileSize.
var ErrFileTooLarge = errors.New("file too large to compare")

// FileReader is implemented by providers that can read a file as it was in
// a commit of the repository, which a clone may lack: the commits of a
// squash-merged pull request.
type FileReader interface {
	FileAt(ctx context.Context, commit, path string) ([]byte, error)
}

// validFilePath reports whether path is a plain relative path, fit to put
// in an API request.
func validFilePath(path string) bool {
	if strings.ContainsAny(path, "\\?#\x00") {
		return false
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
