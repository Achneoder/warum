package forge

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Repo identifies a repository on a code host. On GitLab, Owner is the
// whole namespace, which may hold subgroups ("group/sub").
type Repo struct {
	Host  string
	Owner string
	Name  string
}

// maxNamespaceDepth bounds the subgroups of a GitLab namespace (GitLab
// allows 20 levels).
const maxNamespaceDepth = 20

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Same reports whether owner/name refer to this repository (host names and
// repository names are case-insensitive on the supported hosts).
func (r Repo) Same(owner, name string) bool {
	return strings.EqualFold(r.Owner, owner) && strings.EqualFold(r.Name, name)
}

var (
	segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// hostChars are the characters of a host name; anything else (an scp
	// remote takes any text before the colon) is not one.
	hostChars = regexp.MustCompile(`^[a-z0-9.-]+$`)
)

// ParseRemote extracts host, owner and name from a git remote URL in URL form
// (https://host/owner/name.git, ssh://git@host/owner/name) or scp form
// (git@host:owner/name.git). Hosts other than github.com and bitbucket.org
// may nest the owner
// (host/group/sub/name). Anything else is rejected rather than guessed,
// because the result is used to build API requests.
func ParseRemote(raw string) (Repo, error) {
	s := strings.TrimSpace(raw)
	var host, path string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			return Repo{}, fmt.Errorf("unrecognised remote URL %q", raw)
		}
		host, path = u.Hostname(), u.Path
	} else {
		hostPart, p, ok := strings.Cut(s, ":")
		if !ok || strings.Contains(hostPart, "/") {
			return Repo{}, fmt.Errorf("unrecognised remote URL %q", raw)
		}
		if i := strings.LastIndex(hostPart, "@"); i >= 0 {
			hostPart = hostPart[i+1:]
		}
		host, path = hostPart, p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	host = strings.ToLower(host)
	maxParts := 1 + maxNamespaceDepth
	if host == GitHubHost || host == BitbucketHost {
		maxParts = 2
	}
	if !hostChars.MatchString(host) || len(parts) < 2 || len(parts) > maxParts {
		return Repo{}, fmt.Errorf("unrecognised remote URL %q", raw)
	}
	for _, p := range parts {
		if !segmentPattern.MatchString(p) || p == "." || p == ".." {
			return Repo{}, fmt.Errorf("unrecognised remote URL %q", raw)
		}
	}
	last := len(parts) - 1
	return Repo{Host: host, Owner: strings.Join(parts[:last], "/"), Name: parts[last]}, nil
}
