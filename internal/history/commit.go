package history

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Commit is the metadata of one commit.
type Commit struct {
	SHA         string    `json:"sha"`
	Parents     []string  `json:"parents,omitempty"`
	Author      string    `json:"author"`
	AuthorEmail string    `json:"author_email,omitempty"`
	AuthorTime  time.Time `json:"author_time"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body,omitempty"`
}

// trailerPattern matches git trailers like "Signed-off-by: x" or
// "Change-Id: x". Keys need a hyphen: a final "Note: ..." or "Context: ..."
// is more likely prose, and often the very reason worth quoting.
var trailerPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[A-Za-z0-9-]*: \S`)

// StripTrailers removes the final paragraph of a commit message body when
// it consists only of git trailers (Co-Authored-By:, Signed-off-by:, ...).
func StripTrailers(body string) string {
	body = strings.TrimRight(body, "\n ")
	i := strings.LastIndex(body, "\n\n")
	last := body[i+1:]
	for _, l := range strings.Split(strings.TrimSpace(last), "\n") {
		if !trailerPattern.MatchString(l) {
			return body
		}
	}
	if i < 0 {
		return ""
	}
	return strings.TrimRight(body[:i], "\n ")
}

// Message returns the full commit message.
func (c *Commit) Message() string {
	if c.Body == "" {
		return c.Subject
	}
	return c.Subject + "\n\n" + c.Body
}

// Commit reads the metadata of the commit with the given full SHA.
func (g *Git) Commit(ctx context.Context, sha string) (*Commit, error) {
	if !IsSHA(sha) {
		return nil, fmt.Errorf("invalid commit %q", sha)
	}
	out, err := g.run(ctx, "show", "-s", "--no-show-signature",
		"--format=%H%x00%P%x00%an%x00%ae%x00%at%x00%s%x00%b", sha, "--")
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(string(out), "\x00", 7)
	if len(parts) != 7 {
		return nil, fmt.Errorf("unexpected output describing commit %s", sha)
	}
	c := &Commit{
		SHA:         parts[0],
		Parents:     strings.Fields(parts[1]),
		Author:      parts[2],
		AuthorEmail: parts[3],
		Subject:     parts[5],
		Body:        strings.TrimSpace(parts[6]),
	}
	if secs, err := strconv.ParseInt(parts[4], 10, 64); err == nil {
		c.AuthorTime = time.Unix(secs, 0).UTC()
	}
	return c, nil
}

// MaxLog is the most commits worth reading back for pull requests.
const MaxLog = 5000

// Log lists the subjects and messages of the commits on the first-parent
// line of HEAD, newest first, at most limit. With paths, only
// commits that changed them are listed. A repository without commits has
// none.
func (g *Git) Log(ctx context.Context, limit int, paths []string) ([]Commit, error) {
	if g.Head(ctx) == "" {
		return nil, nil
	}
	args := []string{"log", "--first-parent", "--no-show-signature", "-z",
		"--max-count=" + strconv.Itoa(limit), "--format=%H%x00%s%x00%b", "HEAD", "--"}
	args = append(args, paths...)
	out, err := g.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	// -z ends each commit with a NUL; with the two NULs of the format,
	// that is three fields per commit.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	var commits []Commit
	for i := 0; i+2 < len(fields); i += 3 {
		sha := strings.TrimSpace(fields[i])
		if !IsSHA(sha) {
			return nil, fmt.Errorf("unexpected output listing commits")
		}
		commits = append(commits, Commit{SHA: sha, Subject: fields[i+1], Body: strings.TrimSpace(fields[i+2])})
	}
	return commits, nil
}
