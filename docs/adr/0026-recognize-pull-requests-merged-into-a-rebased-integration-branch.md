# 0026. Recognize pull requests merged into a rebased integration branch

Status: accepted · Date: 2026-12-16 · Amends
[ADR 0023](0023-follow-integration-pull-requests-to-the-inner-ones.md) and
[ADR 0024](0024-scan-the-pull-requests-integration-pull-requests-merged.md)

## Context

ADR 0023 and ADR 0024 take a pull request named by a commit of an integrating pull
request for one it integrated only if the code host says it was merged with that commit.
That tells the commit that brought it into the branch from a later commit that merely
mentions it.

Teams rebase integration branches onto the main line before merging them, often with
conflicts to resolve. A rebase gives every commit on the branch a new name. The commit
that names a pull request is then a copy of the one it was merged with, and the check
fails. Its message may even be reworded. On such a branch most of the pull requests
merged into it are passed over as mere mentions, in the scan and in the story of a line,
and each one passed over still counts against `--limit`.

## Decision

- A pull request named by a commit of an integrating one also counts as integrated by it
  if it was merged into the branch the integrating pull request was opened from, and
  not after the integrating pull request was merged. The code host says which branch a
  pull request was opened from and which it was opened against.
- This holds for the scan (ADR 0024) and for the story of a line (ADR 0023) alike.
- The branch counts only if it is in the same repository as the integrating pull
  request. A fork's branch may share its name with one here, and says nothing about
  where a pull request went.
- Merged with one of the commits naming it remains enough, for branches that were not
  rebased. A commit that names a pull request that went to another branch, or that was
  never merged, is still a mention.
- Lines are followed as before: from the pull request's own merge commit, read through
  the API where it is not in this clone, to the merge of the integration branch.

## Consequences

- Pull requests merged into rebased integration branches are found, read and told,
  with no further requests: the pull requests are read anyway.
- A branch name reused later for another integration branch could make a pull request
  merged into the earlier one count for the later one, if a commit of the later one
  names it. Requiring the merge to come before the integrating pull request's merge
  keeps such cases rare.
- `warum harvest <pull request>` given such a pull request alone does not learn which
  pull request integrated it: the host lists none for its merge commit, which is no
  longer on the rebased branch. It finds the reviewed lines by their text, as before
  ADR 0024, where the scan follows them through the merge of the branch. They differ
  only where an untouched copy of the lines stands elsewhere in the file.
