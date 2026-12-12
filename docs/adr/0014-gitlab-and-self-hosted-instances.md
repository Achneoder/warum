# 0014. GitLab, and self-hosted instances the user names

Status: accepted · Date: 2026-12-12

## Context

Many teams host their code on GitLab, on gitlab.com or on their own instance. `warum`
answered from git history alone there. A provider for GitLab is straightforward; the
hard part is self-hosted instances. A remote URL does not say which software a host
runs, and ADR 0007 forbids sending a token to a host taken from a remote URL unless the
token was stored for exactly that host.

GitLab also differs from GitHub in ways the rest of `warum` sees: projects sit in nested
groups (`group/sub/project`), merge requests are written `!12` and issues `#12` with
separate numbers, merge commits name their merge request in the message body ("See
merge request group/project!12"), and review comments come without a diff hunk.

## Decision

- `gitlab.com` is a GitLab instance. Any other host is one only if the user names it in
  their **global** git configuration: `git config --global --add warum.gitlab <host>`.
  A repository's own `.git/config` is not read for this: it can come with a copied
  repository, and must not be able to point a token anywhere.
- Tokens are those stored for that host: `GITLAB_TOKEN` (or `GITLAB_ACCESS_TOKEN`,
  `OAUTH_TOKEN`) only if `GITLAB_HOST` names the host (unset means gitlab.com), else the
  token `glab` stored for it (`glab config get token --host <host>`, run without those
  variables so that glab cannot answer with them). The API is
  `https://<host>/api/v4`, without following redirects.
- Every object the API returns is checked against the project's web address
  (`https://<host>/<group>/<project>/-/merge_requests/<n>`, `.../-/issues/<n>`), so a
  merge request from a fork listed for a commit is not shown as this project's.
- The provider interface carries the host's syntax: `Refs` reads references (`#12`,
  `!12`, `group/project#12`, links to this project on this host), `PullNumberFromCommit`
  recognises the host's merge commits, `CommitURL` links a commit. A reference says
  whether it is an issue, a pull request, or either (GitHub, where they share numbers).
  Pull requests and issues carry `Ref`, the number as the host writes it, and the
  output says "Merge request !12" on GitLab.
- GitLab places a review comment in the commit it was written on and shows no hunk. The
  provider reports that position as both the current and the original one, and makes
  the hunk itself: the commented lines and three above, from the file in that commit,
  read through the API (once per file and commit, cached for long, at most 50 files per
  merge request). The instance keeps every merge request's commits, so this works after
  a squash merge too. Story matching and `warum harvest` then work as on GitHub, and
  history tells whether the lines changed later.
- `PullRequestsForCommit` pages through all merge requests that contain a commit, so
  the one that merged it is found among many.
- The hint for an unknown host names the configuration command only for a plain host
  name, and remote hosts are parsed as host names only.

## Consequences

- GitLab works like GitHub for the story of a line, the MCP tools and `harvest`.
- Self-hosted GitLab needs one line of configuration per instance, by intention.
- Discussions on GitLab are not marked outdated by the provider; `harvest` lists them by
  default and reports lines changed since the review as edited.
- GitHub Enterprise, Gitea/Forgejo and Bitbucket can follow the same pattern: a provider
  with its own syntax, and hosts the user names.
