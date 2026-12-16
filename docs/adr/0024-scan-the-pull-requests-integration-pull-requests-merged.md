# 0024. Scan the pull requests that integration pull requests merged

Status: accepted · Date: 2026-12-16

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
- Every pull request asked for counts against `--limit`, integrated ones too, so a scan
  costs no more requests than before for the same limit; listing a pull request's
  commits is one request more for each (cached). A pull request is read once, whichever
  pull request names it first; one asked for as a mere mention is not asked for again.
- One level: a pull request integrated by an integrated one is not read. If a pull
  request has as many commits as GitHub lists (250, the oldest), the scan says that the
  pull requests it integrated last are not read.
- A commit list the host fails to give counts among the failures in a row that stop the
  scan (ADR 0022).

## Consequences

- Teams with integration branches get their feature reviews into the scan without a
  flag; the price is one request per pull request read, and a smaller share of the limit
  for the main line.
- Other hosts scan as before.
