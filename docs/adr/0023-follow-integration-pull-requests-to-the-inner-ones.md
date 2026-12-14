# 0023. Follow integration pull requests to the pull requests they integrated

Status: accepted · Date: 2026-12-14

## Context

Some teams merge feature pull requests into an integration or feature branch and then
merge that branch into the main line as one pull request, often squashed. The history
of the main line then has a single commit for many reviewed changes, and the story of a
line names the integrating pull request: a title such as "Integrate the billing branch"
and a review that approved the whole branch, not the line. The review that explains the
line happened on the inner pull request, which the main line's history no longer names.

## Decision

- When the story's pull request has commits that name other pull requests (merges or
  squashes of pull requests into its branch), `warum` looks among its commits, newest
  first, for the one whose change adds this line to this file, compared as the story
  compares lines (whitespace aside). Lines shorter than four characters are not looked
  for: too many commits add a `}`.
- That commit's pull request is the one its message names, if the host says it is
  merged, else the one the host lists for the commit, apart from the integrating one.
  The story is then told from it, with its review discussion and issues, and names the
  integrating pull request below it ("Integrated by #200"). Its review discussion and
  issues are kept too. A line committed on the integration branch itself stays with the
  integrating pull request.
- Only on GitHub, the one supported host that lists a pull request's commits and a
  commit's changes in a way the story can use today. Other hosts tell the integrating
  pull request, as before.
- Bounded: the commits of a pull request are listed once (at most 250, which is what
  GitHub lists), and the changes of at most the 50 newest are read. A commit does not
  change, so its changes are cached for long. If the line is not found in those 50, the
  story says so; if the host fails, the story says so and tells the integrating pull
  request.

## Consequences

- Every story with a pull request on GitHub costs one more request (cached), to list
  its commits. Only pull requests that integrated others cost more.
- A line that was changed again on the integration branch after the inner pull request
  was merged is told from the commit that changed it last: from the inner pull request
  if it was one, else from the integrating one.
- The scan of `warum harvest --scan` (ADR 0022) does not follow integration pull
  requests yet: it reads the pull requests the main line names.
