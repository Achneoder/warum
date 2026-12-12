# 0017. Follow reviewed lines through the fix

Status: accepted · Date: 2026-12-12

## Context

`warum harvest` (ADR 0012) listed a discussion only if it asked something and its lines
were still those of the pull request's final state. That leaves out much of what review
explains:

- Many reviewers do not ask. They remark ("this could leak the token", "nit: …") and the
  author answers, often by changing the lines. The remark and the answer are the reason
  just as much as a question and its answer are.
- A remark answered with a change leaves the comment outdated. Its lines are those the
  reviewer saw, which the pull request then rewrote; with squash merges, the commit they
  were written on is not in the clone either. So the discussion was lost, although the
  lines that answer it are in the working tree.
- The commit a code host names for an outdated comment is not the pull request's end.
  GitHub names the last commit on which the comment still fit.

## Decision

- An answered discussion is offered by default if a person started it and its lines are
  found in the working tree. Whether it asks something no longer matters. Discussions
  started by bots, and those whose lines are not found, are listed only with `--all`.
- A discussion whose comment is outdated, or was written on a commit that is not where
  the pull request ended (GitLab marks no comment outdated), is followed through the
  fix: its lines are
  read as the reviewer saw them (from the clone, or else through the code host API,
  read-only), checked against the comment's diff hunk, and compared with the same file
  where the pull request ended. That end is the merge commit if the host names one for
  a merged pull request (never the test merge of an open one), else the pull request's
  last commit, else the commit the comment names. The first of these that can be read
  decides: if the lines were deleted there, or became more than an anchor may hold, the
  discussion is lost. It is not looked for by its old text, which a later copy elsewhere
  may still match.
- Untouched lines are followed to where they moved. Rewritten lines are followed to the
  lines of every change that overlaps them. From there, history follows them into the
  working tree as for any anchor (ADR 0008). The listing says the pull request changed
  them, and recording still needs them unchanged since.
- Files are read only by full commit name and by a path inside the repository: no
  absolute paths, no `.` or `..` segments, nothing that could alter the request URL.
  What a symbolic link points to is not read in its place. Each file is read at most
  once per run and at most 1 MiB; larger answers are neither read on nor cached.

## Consequences

- Most answered discussions by people are now offered, including remarks answered with
  a change, which point to the lines that answer them.
- A discussion can be anchored to lines the reviewer never saw. They are the lines the
  pull request made of what was reviewed, shown as such, and confirmed by the person
  recording it.
- Following needs one or two file reads per outdated discussion, from the clone when it
  has the commits. Squash merges cost API requests.
- Bitbucket names commits by 12 characters and its pull requests do not say which
  commit merged them, so there only the comment's own commit is tried.
- Lines a formatter rewrapped into many more lines are still lost.
