# 0015. Gitea and Forgejo

Status: accepted · Date: 2026-12-12

## Context

Gitea and its fork Forgejo (which runs Codeberg) are common for self-hosted and
community code. They share one REST API (`/api/v1`), close to GitHub's: pull requests
and issues share numbers, references are written `#12` and `owner/name#12`, and review
comments come with a diff hunk. Three things differ: the API names only the one pull
request that merged a commit, review comments belong to reviews and carry no reply
links, and there is no common command-line login that stores tokens per host.

## Decision

- `codeberg.org` and `gitea.com` are Gitea instances. Any other host is one only if the
  user names it in their global git configuration: `git config --global --add
warum.gitea <host>` (for Forgejo too), as for GitLab in ADR 0014.
- Tokens: `GITEA_TOKEN` only if `GITEA_HOST` names the host, or `FORGEJO_TOKEN` only if
  `FORGEJO_HOST` does. Neither has a default host, so a token is never sent where the
  user did not say it belongs. Sent as `Authorization: token …`, without following
  redirects.
- The merged pull request comes from `/commits/{sha}/pull`. When that answers "not
  found", the repository itself is asked, so "pushed directly" and "no access" are told
  apart.
- Review comments are read review by review (only reviews that have comments). Like
  Gitea's own page, comments on the same line of the same file, on the same side, form
  one discussion, started by the earliest; the others become its replies. A comment's
  line numbers refer to the head its review saw (the review's `commit_id`); the
  comment's own `commit_id` is the line's blame commit and is not used.
- Reviews are paged until `X-Total-Count` is reached or a page is empty: Gitea hides
  other users' pending reviews after paging, so a short page does not mean the end.
- Whether a commit has no pull request or the repository cannot be seen is asked
  afresh each time, never from the cache, so lost access is not mistaken for "none".
- Objects are checked against the repository's web address, as for GitLab. Merge
  commits ("Merge pull request 'Title' (#12) from …") and squash commits ("Title (#12)")
  name their pull request in the subject.
- GitLab and Gitea share one small API client (cache, token, no redirects, messages).

## Consequences

- `warum`, its MCP tools and `harvest` work on Gitea and Forgejo as on GitHub.
- Two separate discussions started on the same line are shown as one.
- Users of `tea` set `GITEA_TOKEN` and `GITEA_HOST`; reading tea's stored logins can
  follow if wanted.
