// Package forge looks up what a code host knows about a commit: the pull
// request that brought it in, the review discussion and linked issues.
package forge

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound means the host has no such object, or will not admit it to the
// caller (hosts answer "not found" for private repositories without access).
var ErrNotFound = errors.New("not found")

// PullRequest is a pull (or merge) request.
type PullRequest struct {
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	Body     string     `json:"body,omitempty"`
	URL      string     `json:"url"`
	State    string     `json:"state"`
	Author   string     `json:"author,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
}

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
	StartLine         int    `json:"start_line,omitempty"`
	OriginalStartLine int    `json:"original_start_line,omitempty"`
	CommitID          string `json:"-"`
	OriginalCommitID  string `json:"-"`
	// Side is "LEFT" for a comment on removed lines, "RIGHT" otherwise.
	Side        string    `json:"-"`
	DiffHunk    string    `json:"-"`
	Body        string    `json:"body"`
	Author      string    `json:"author,omitempty"`
	AuthorIsBot bool      `json:"-"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
}

// Issue is an issue, or a pull request referenced like one.
type Issue struct {
	Number        int    `json:"number"`
	Title         string `json:"title"`
	Body          string `json:"body,omitempty"`
	URL           string `json:"url"`
	State         string `json:"state"`
	IsPullRequest bool   `json:"is_pull_request,omitempty"`
}

// Provider is a code host scoped to exactly one repository. Implementations
// must never return data from any other repository.
type Provider interface {
	Repo() Repo
	PullRequestsForCommit(ctx context.Context, sha string) ([]PullRequest, error)
	PullRequest(ctx context.Context, number int) (*PullRequest, error)
	ReviewComments(ctx context.Context, number int) ([]ReviewComment, error)
	Issue(ctx context.Context, number int) (*Issue, error)
}
