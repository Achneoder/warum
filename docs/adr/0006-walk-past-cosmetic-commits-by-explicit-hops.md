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
- a run of whole added lines around it reads exactly like a run of whole removed lines
  (**re-wrapped**); runs are matched from both ends of the hunk, so dropping a word
  (`await x()` becoming `x()`) is never cosmetic, or
- another hunk of the commit removed an identical, distinctive line (**moved**), or, for a
  line that was only added, one that is at least 80 % similar (**moved and adapted**).

Single and double quotes are unified; backticks are not, because template literals and raw
strings mean something else. Whitespace inside string literals is kept, because formatters
never change it and `"a b"` and `"ab"` are different values. Strings are recognised
without a parser per language: a quote that closes on the same line, where `'` only opens
one when no letter or digit comes right before it (`don't`). Where this misreads code (a
Rust lifetime such as `&'a str`), the comparison only becomes stricter: a reformatting may
be reported as a change, never the other way round. When several old lines were joined into one, each is blamed
and the walk continues from the one changed last, so a later fix to part of a statement is
not hidden behind the line the statement started on.

A line that matches more than one removed line elsewhere (exactly, or equally well when
adapted) is ambiguous: large refactorings remove lines such as `accountId: string,` many
times, and following an arbitrary copy would invent an origin. The walk stops there.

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
