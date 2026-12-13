# 0022. Scan merged pull requests for reasons

Status: accepted · Date: 2026-12-13

## Context

`warum harvest <pull request>` (ADR 0012, ADR 0017) offers the answered review
discussions of one pull request as reasons. A team starting with `warum` has hundreds of
reviewed pull requests and no idea which of them hold explanations worth keeping, so
`.warum/` starts empty and the hints in the editor stay rare. Going through pull
requests one number at a time does not happen.

## Decision

- `warum harvest --scan [--limit <n>] [<path>...]` reads the pull requests merged last
  and lists, grouped by pull request, the discussions that `warum harvest <pull request>`
  would offer: answered, started by a person, on lines that are here unchanged.
- The pull requests are found in the history of HEAD, on its first-parent line, from
  the merge and squash commits the code host writes, as the story finds them. That
  costs no request, works the same on every supported host, and with paths reads only
  the pull requests that changed them. Pull requests merged by rebase are not found;
  `warum harvest <pull request>` still takes them. A commit may also name a pull request that
  was never merged (a revert, say): only those the host says are merged are read.
- At most 30 pull requests by default (`--limit`, at most 200), newest first: each costs
  a few requests to the code host, and responses are cached. A pull request the host
  does not know is skipped with a note; after three failures in a row the scan stops,
  since the host is down or its rate limit is reached.
- Discussions already recorded are left out: a discussion's link among the sources of a
  record counts as recorded. `warum harvest <pull request>` marks them, and refuses to
  record one twice.
- The scan records nothing. Each discussion is recorded with
  `warum harvest <pull request> <number>...`, after someone read it: a quote kept
  without reading is noise in `.warum/` that everyone reads after.

## Consequences

- A team can seed `.warum/` in an afternoon from what its reviews already explained.
- The limit keeps a scan within anonymous rate limits for small values and within a
  token's limits for the default.
- A squash commit that names a number in another form than the host's is not found.
