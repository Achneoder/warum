# 0006. Walk past cosmetic commits by explicit hops

Status: accepted · Date: 2026-12-11

## Context

`git blame` names the last commit that touched a line, which is often a formatter run, a
rename or a refactoring that moved code between files. The commit that gave the line its
meaning lies further back. Two ways to look past such commits:

1. **Git's `--ignore-rev`**: blame again, telling git to ignore the cosmetic commit. Git
   maps lines across that commit with its own heuristics. In practice this only works
   within one file. A line moved to another file stays attributed to the ignored commit.
2. **Explicit hops**: decide whether the commit only reformatted, re-wrapped or moved the
   line, find the line's previous version in the commit's diff, and blame _that_ line
   in the commit's parent.

Trying both on a real repository: a line that a refactoring moved from a controller into
a new service, adapting it on the way (`dto.email` became `email`), could only be followed
with explicit hops. The reason was in the commit that introduced the line in the
controller: a constant-time response that prevents account enumeration.

## Decision

Walk by explicit hops. A commit is cosmetic for a line when, after normalising whitespace,
quote style and trailing punctuation:

- the same hunk removed an identical line (**reformatted**), or
- the line is part of the hunk's removed lines joined together (**re-wrapped**), or
- another hunk of the commit removed an identical, distinctive line (**moved**), or one
  that is at least 80 % similar (**moved and adapted**).

Lines edited in place are never matched by similarity: `round(x)` becoming `floor(x)` is
very similar text with a different meaning. Short lines (`}`) are never matched. Every
skipped commit is shown to the user with the reason it was skipped.

Commits listed in `.git-blame-ignore-revs` are still passed to git and skipped by it.

## Consequences

- Moves across files, the most common way reasons get lost in refactorings, are followed.
- `warum` owns the heuristic. It is tested directly and can improve without depending on
  git's internals.
- Some false positives in "moved and adapted" are possible. Showing skipped commits keeps
  them visible instead of silent.
