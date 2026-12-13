// Package history answers questions about a repository's past by driving the
// git command-line tool (see docs/adr/0005-use-the-git-cli.md).
package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ErrNotARepository is returned when a directory is not inside a git work tree.
var ErrNotARepository = errors.New("not inside a git repository")

// Error is a failed git invocation, carrying git's own message.
type Error struct {
	Command string
	Message string
}

func (e *Error) Error() string { return "git " + e.Command + ": " + e.Message }

// Git runs git commands inside one repository.
type Git struct {
	// Root is the absolute path of the repository's top-level directory.
	Root string
}

// Open finds the repository that contains dir.
func Open(ctx context.Context, dir string) (*Git, error) {
	out, err := runGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrNotARepository, dir)
	}
	return &Git{Root: strings.TrimSpace(string(out))}, nil
}

var shaPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// IsSHA reports whether s is a full SHA-1 or SHA-256 object name. Only such
// names are ever passed to git as revisions, so no caller-supplied text can
// be mistaken for an option.
func IsSHA(s string) bool { return shaPattern.MatchString(s) }

// ResolveCommit turns a user-supplied revision (branch, tag, abbreviated SHA,
// HEAD~2, ...) into a full commit SHA.
func (g *Git) ResolveCommit(ctx context.Context, rev string) (string, error) {
	// --end-of-options below already keeps rev from being read as an
	// option; rejecting a leading dash as well is deliberate redundancy.
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("invalid revision %q", rev)
	}
	out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("unknown revision %q", rev)
	}
	return strings.TrimSpace(string(out)), nil
}

// RemoteURL returns the fetch URL of the named remote, with url.*.insteadOf
// rewrites applied.
func (g *Git) RemoteURL(ctx context.Context, remote string) (string, error) {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return "", fmt.Errorf("invalid remote %q", remote)
	}
	out, err := g.run(ctx, "remote", "get-url", remote)
	if err != nil {
		return "", fmt.Errorf("no remote named %q", remote)
	}
	return strings.TrimSpace(string(out)), nil
}

// ConfigAll returns every value of a configuration key, from all scopes;
// none if it is not set.
func (g *Git) ConfigAll(ctx context.Context, key string) []string {
	out, err := g.run(ctx, "config", "--get-all", "--", key)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
}

// Head returns the SHA of the checked-out commit, or "" in a repository
// without commits.
func (g *Git) Head(ctx context.Context) string {
	out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// InHead reports whether the checked-out commit has a file at path, so
// that the file has a history to blame.
func (g *Git) InHead(ctx context.Context, path string) bool {
	_, err := g.run(ctx, "cat-file", "-e", "HEAD:"+path)
	return err == nil
}

// IsCleanTracked reports whether path is tracked and has no uncommitted
// changes, staged or not.
func (g *Git) IsCleanTracked(ctx context.Context, path string) bool {
	out, err := g.run(ctx, "status", "--porcelain=v1", "--untracked-files=all", "--", path)
	if err != nil || strings.TrimSpace(string(out)) != "" {
		return false
	}
	_, err = g.run(ctx, "ls-files", "--error-unmatch", "--", path)
	return err == nil
}

// IsShallowBoundary reports whether sha is a commit whose parents were cut
// off by a shallow clone, so the history before it is missing locally.
func (g *Git) IsShallowBoundary(ctx context.Context, sha string) (bool, error) {
	p, err := g.GitPath(ctx, "shallow")
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(p) //nolint:gosec // path comes from git itself
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	for _, line := range strings.Fields(string(data)) {
		if line == sha {
			return true, nil
		}
	}
	return false, nil
}

// GitPath returns the absolute path of a file in the repository's git
// directory, such as "index", wherever that directory is (worktrees,
// submodules).
func (g *Git) GitPath(ctx context.Context, name string) (string, error) {
	out, err := g.run(ctx, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(g.Root, p)
	}
	return p, nil
}

// IsAncestor reports whether commit a is an ancestor of commit b, or b
// itself.
func (g *Git) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	if !IsSHA(a) || !IsSHA(b) {
		return false, fmt.Errorf("invalid commits %q, %q", a, b)
	}
	out, err := g.run(ctx, "merge-base", a, b)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == a, nil
}

// SameChange reports whether commits a and b make the same change (equal
// patch IDs): one was cherry-picked or rebased from the other. False if
// either is not in the clone.
func (g *Git) SameChange(ctx context.Context, a, b string) bool {
	if !IsSHA(a) || !IsSHA(b) {
		return false
	}
	id := func(c string) string {
		patch, err := g.run(ctx, "diff-tree", "-p", "--no-color", "--no-renames", c)
		if err != nil || len(patch) == 0 {
			return ""
		}
		out, err := runGitInput(ctx, g.Root, patch, "patch-id", "--stable")
		if err != nil {
			return ""
		}
		f := strings.Fields(string(out))
		if len(f) == 0 {
			return ""
		}
		return f[0]
	}
	pa := id(a)
	return pa != "" && pa == id(b)
}

func (g *Git) run(ctx context.Context, args ...string) ([]byte, error) {
	return runGit(ctx, g.Root, args...)
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return runGitInput(ctx, dir, nil, args...)
}

func runGitInput(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	full := append([]string{"-C", dir, "-c", "core.quotePath=false", "-c", "color.ui=never"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...) //nolint:gosec // arguments are validated by callers; see IsSHA
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		msg = strings.TrimPrefix(msg, "fatal: ")
		return nil, &Error{Command: args[0], Message: msg}
	}
	return stdout.Bytes(), nil
}

// unquotePath reverses git's C-style quoting of unusual path names.
func unquotePath(p string) string {
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if s, err := strconv.Unquote(p); err == nil {
			return s
		}
	}
	return p
}
