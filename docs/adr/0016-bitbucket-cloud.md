# 0016. Bitbucket Cloud

Status: accepted · Date: 2026-12-12

## Context

Bitbucket Cloud (bitbucket.org) has its own REST API (`api.bitbucket.org/2.0`), unlike
GitHub's in several ways that matter here:

- It lists every pull request that contains a commit, but only once it has indexed the
  repository; before that it answers `202` or an empty list.
- Pull request comments carry real reply links (`parent`), nested to any depth. Line
  comments give their lines (`inline.to` new side, `inline.from` old side) but, in the
  list, not the commit the lines refer to. That commit (`inline.src_rev`, a 12-character
  name) and whether the comment is outdated come only when one comment is asked for by
  itself, with `fields`. For a current comment it is the pull request's latest commit
  (Bitbucket moves the comment along); for an outdated one it is the commit it was
  written on.
- The diff shown with a comment (`inline.context_lines`, asked for with `fields`) is a
  window around the commented line, not a hunk ending with it.
- Atlassian retired the issue tracker (`/issues` answers `410`). Work items live in Jira.
- Mentions are stored as `@{account id}`; the API has no login names.
- Bitbucket Data Center (self-hosted) has a different API altogether.
- Auth: access tokens (of a repository, project or workspace) as `Bearer`, or an
  Atlassian account's API token with its email as `Basic`. App passwords are being
  retired.

## Decision

- Only `bitbucket.org` is Bitbucket. Its workspaces do not nest: remotes with more than
  workspace and repository are refused. Bitbucket Data Center is not supported; it would
  be its own provider.
- Tokens: `BITBUCKET_EMAIL` with `BITBUCKET_API_TOKEN`, else `BITBUCKET_TOKEN`. Both are
  for bitbucket.org only, the only Bitbucket host warum talks to (ADR 0007).
- Pull requests for a commit come from `/commit/{sha}/pullrequests`, paged, each then
  fetched and checked against the repository's web address. `202` means "not known yet" and is
  not an error; an empty answer is cached briefly, as on the other hosts. On "not found"
  the repository is asked, uncached, to tell an unknown commit from lost access.
- Discussions follow `parent` to the first comment of the thread. If that was deleted,
  the earliest surviving comment starts the discussion. Drafts (`pending`), deleted
  comments and comments not on lines are left out.
- For the first comment of each discussion on new lines, its file, lines, diff, commit
  and whether it is outdated are asked for in one request
  (`fields=inline.*,inline.src_rev`: naming `inline.context_lines` alone drops it), so
  that lines and commit agree even if a push moved the comment since the list was read.
  The short commit name is made full through the API, once per name and pull request,
  and cached long, as commits do not change; if the answer does not extend it, no
  commit is passed on. An outdated comment keeps only its original place, as on GitHub. Replies
  share their discussion's place.
- The diff window is cut down to end with the commented line, which is what `harvest`
  reads as the reviewed lines.
- References are to pull requests only: "pull request #12", "PR #12" and links to this
  repository's pull requests. A bare `#12` named an issue and names nothing now; Jira
  keys are left to a possible Jira integration.
- Merge commits of every strategy are written "Merged in branch (pull request #12)";
  that subject names the pull request. "Title (#12)" does not, as `#12` is an issue on
  Bitbucket.
- Mentions of people who wrote in the pull request are shown with their names. Names
  need not be unique, so whether a reply comes from someone other than the asker is
  decided by account id (`ReviewComment.AuthorID`).
- Error messages of the form `{"error": {"message": …}}` are read in the shared client.

## Consequences

- `warum`, its MCP tools and `harvest` work on Bitbucket Cloud. Tried on a public
  repository: discussions, outdated comments and their commits, bots (`app_user`) and
  the trace of reviewed lines to today's lines came out right.
- One request per discussion (and per distinct commit) is added to reading a pull
  request's comments; all are cached.
- Until Bitbucket has indexed a repository, a commit's pull request is found only from
  a merge commit's subject.
- Issues and Jira tickets are not shown.
