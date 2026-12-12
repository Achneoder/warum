package forge

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// DiscoverGitHubToken finds a token for github.com without asking the user:
// GH_TOKEN, then GITHUB_TOKEN, then the GitHub CLI's stored login. It returns
// "" when there is none. The token is meant for github.com only; never use it
// for a host taken from a remote URL.
func DiscoverGitHubToken(ctx context.Context) string {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	gh, err := exec.LookPath("gh")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, gh, "auth", "token", "--hostname", GitHubHost).Output() //nolint:gosec // fixed arguments; gh found on PATH
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
