# 0023. Follow integration pull requests to the pull requests they integrated

Status: accepted, amended by
[ADR 0026](0026-recognize-pull-requests-merged-into-a-rebased-integration-branch.md) · Date:
2026-12-14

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
  compares lines (whitespace aside). A commit that removes as many such lines as it
  adds reformatted or moved the line and is looked past; one that removes more removed
  a copy, which an older commit may have added, so the search stops there. The line is found by its text, so it must be the
  only line of the file that reads so, as the origin commit left it; else a pull request
  that added the same text elsewhere could be taken for this line's, and the story says
  why it keeps the integrating pull request. Lines shorter than four characters are not
  looked for.
- That commit's pull request is the one its message names, if the host says it was
  merged with that commit, else the merged one the host lists for the commit, apart
  from the integrating one: a message may name an earlier pull request it follows up on.
  The story is then told from it, with its review discussion and issues, and names the
  integrating pull request below it ("Integrated by #200"), whose review discussion,
  issues and tickets are kept too. Its review is matched to the line by text only: the
  line's position is the integrating pull request's. A line committed on the
  integration branch itself stays with the integrating pull request.
- Only on GitHub, the one supported host that lists a pull request's commits and a
  commit's changes in a way the story can use today. Other hosts tell the integrating
  pull request, as before.
- Bounded: the commits of a pull request are listed once, and the changes of at most
  the 50 newest are read. A commit does not change, so its changes are cached for long.
- Where the answer could be wrong, it is not given: a pull request with as many commits
  as GitHub lists (250, the oldest) or a commit whose change to the file GitHub leaves
  out (too many files, too large a diff) keeps the integrating pull request, with a note
  why. So do a line not found in the 50 newest commits and a host that fails.

## Consequences

- Every story with a pull request on GitHub costs one more request (cached), to list
  its commits. Only pull requests that integrated others cost more.
- A line that was changed again on the integration branch after the inner pull request
  was merged is told from the commit that changed it last: from the inner pull request
  if it was one, else from the integrating one.
- The scan of `warum harvest --scan` (ADR 0022) follows integration pull requests in
  ADR 0024.
