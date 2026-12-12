package forge

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"slices"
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

// gitLabTokenVars are where glab and GitLab's tools read a token from.
// They name no host; GITLAB_HOST does (gitlab.com if unset).
var gitLabTokenVars = []string{"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"}

// DiscoverGitLabToken finds a token for the GitLab instance at host: from
// GITLAB_TOKEN (or GITLAB_ACCESS_TOKEN, OAUTH_TOKEN) only if GITLAB_HOST
// names that host, else from the token glab stored for it. "" if none.
func DiscoverGitLabToken(ctx context.Context, host string) string {
	if envHost(os.Getenv("GITLAB_HOST")) == host {
		for _, name := range gitLabTokenVars {
			if v := strings.TrimSpace(os.Getenv(name)); v != "" {
				return v
			}
		}
	}
	glab, err := exec.LookPath("glab")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, glab, "config", "get", "token", "--host", host) //nolint:gosec // host is a validated DNS name; glab found on PATH
	// glab prefers these to what it stored, for any host: without them it
	// answers with the token stored for this one.
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "GITLAB_HOST" && !slices.Contains(gitLabTokenVars, name) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// envHost reads GITLAB_HOST, which may be a host or a URL, as a host;
// gitlab.com if unset, "" if unreadable.
func envHost(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return GitLabHost
	}
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// DiscoverBitbucketToken finds a token for Bitbucket Cloud:
// BITBUCKET_EMAIL with BITBUCKET_API_TOKEN (an Atlassian account's API
// token), else BITBUCKET_TOKEN (an access token). Either is meant for
// bitbucket.org, the only Bitbucket warum talks to. "" if none.
func DiscoverBitbucketToken() (email, token string) {
	email = strings.TrimSpace(os.Getenv("BITBUCKET_EMAIL"))
	if t := strings.TrimSpace(os.Getenv("BITBUCKET_API_TOKEN")); email != "" && t != "" {
		return email, t
	}
	return "", strings.TrimSpace(os.Getenv("BITBUCKET_TOKEN"))
}

// DiscoverGiteaToken finds a token for the Gitea or Forgejo instance at
// host: GITEA_TOKEN if GITEA_HOST names that host, or FORGEJO_TOKEN if
// FORGEJO_HOST does. "" if none. Neither variable has a default host: a
// token is never sent where the user did not say it belongs.
func DiscoverGiteaToken(host string) string {
	for _, prefix := range []string{"GITEA", "FORGEJO"} {
		if h := os.Getenv(prefix + "_HOST"); h != "" && envHost(h) == host {
			if v := strings.TrimSpace(os.Getenv(prefix + "_TOKEN")); v != "" {
				return v
			}
		}
	}
	return ""
}
