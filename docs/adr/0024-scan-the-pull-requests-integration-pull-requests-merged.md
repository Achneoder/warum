# 0024. Scan the pull requests that integration pull requests merged

Status: accepted, amended by
[ADR 0026](0026-recognize-pull-requests-merged-into-a-rebased-integration-branch.md) · Date:
2026-12-16

## Context

`warum harvest --scan` (ADR 0022) finds pull requests in the merge and squash commits of
the main line. A team that merges feature pull requests into an integration branch and
that branch into the main line as one pull request leaves only the integrating pull
request there. Its review is mostly an approval of the whole branch; the discussions
worth recording happened on the pull requests merged into the branch, which the scan did
not read. ADR 0023 already follows such pull requests for the story of one line.

## Decision

- On GitHub, after reading a merged pull request, the scan lists its commits. If they
  name other pull requests, it reads the review of each that was merged with one of the
  commits naming it, newest first, right after the integrating pull request, and lists
  its discussions under "Review discussions of #12 … (integrated by #200)". A commit that
  merely mentions a pull request (a follow-up) does not count. They are recorded as any
  other: `warum harvest 12 <number>`.
- The reviewed lines are followed to the pull request's merge commit on the integration
  branch, read through the API where the branch is gone, and on to the commit that
  merged the branch into the main line, from where this clone's history decides whether
  they are here unchanged. Found by their text alone, an untouched copy elsewhere in the
  file could pass for lines edited since. `warum harvest <pull request>` follows them the
  same way, so that it records what the scan offered: if the pull request's merge commit
  is not in the history of HEAD, it asks the host which merged pull request contains it
  and takes that one's merge commit if it is.
- Every pull request asked for counts against `--limit`, integrated ones too. Listing a
  pull request's commits is not counted: it costs one to three more requests for each
  pull request read (cached), and is skipped once the limit is used up. If the limit
  ends among the pull requests one integrated, the scan says how many were not read.
  A pull request is read once, whichever names it first; one asked for as a mere mention
  is not asked for again, and is listed if a later one turns out to have merged it.
- With paths, the main line's pull requests are those that changed them; of the pull
  requests they integrated, which were not found by the paths, only the discussions on
  them are listed.
- The pull requests found are those named by the integrating pull request's commits.
  An integrated pull request that was itself merged with a merge commit brings its
  commits along, so the ones it integrated are found and read too; one that was
  squashed does not, and they are not. If a pull
  request has as many commits as GitHub lists (250, the oldest), the scan says that the
  pull requests it integrated last are not read.
- A commit list the host fails to give counts among the failures in a row that stop the
  scan (ADR 0022).

## Consequences

- Teams with integration branches get their feature reviews into the scan without a
  flag; the price is a request or a few per pull request read, and a smaller share of
  the limit for the main line.
- Pull requests merged into the integration branch by rebase name no pull request in
  their commits and are not found.
- Other hosts scan as before.
