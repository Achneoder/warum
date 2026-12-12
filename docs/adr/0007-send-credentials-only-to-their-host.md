# 0007. Send credentials only to the host they belong to

Status: accepted · Date: 2026-12-11

## Context

`warum` reads a GitHub token from `GH_TOKEN`, `GITHUB_TOKEN` or the GitHub CLI, so it
works without setup. The code host it talks to is derived from the repository's
`origin` remote, which is data inside a repository the user may have just cloned. If
the host were taken from the remote URL as-is, a repository with
`origin = https://github.com.evil.example/...` would receive the user's GitHub token.

## Decision

- The GitHub provider talks to `api.github.com` only, and only for remotes whose host
  is exactly `github.com`. Any other host gets no provider at all, and `warum` answers
  from git history alone, with a note saying so.
- Support for further hosts (GitHub Enterprise, GitLab, ...) will use credentials stored
  _for that host_ (e.g. `gh auth token --hostname <host>`), never a token meant for
  another one.
- Remote URLs are parsed strictly. Owner and name must be plain path segments, so they
  cannot alter the API path.
- Cached API responses can contain private repository content. The cache is private to
  the user (directories `0700`, files `0600`).

## Consequences

- Cloning and inspecting an untrusted repository cannot leak credentials through `warum`.
- Self-hosted instances are unsupported until host-specific credentials are implemented.
  (Since ADR 0014, self-hosted GitLab instances the user names are supported, with
  tokens stored for them.)
