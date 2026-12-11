# 0005. Use the git CLI instead of a Go git library

Status: accepted · Date: 2026-12-11

## Context

Stage 1 depends on precise blame: ignoring whitespace (`-w`), following moved and copied
code (`-C -C -C`), honouring `.git-blame-ignore-revs`, and line tracking (`git log -L`).
Pure-Go git libraries do not offer this feature set and accuracy. Every machine that has a
repository to ask about also has `git`.

## Decision

Call the `git` executable for history operations and parse its machine-readable output
(`--porcelain`, `-z`). Encapsulate this behind an interface in the history component.

## Consequences

- Exactly the same results as running git by hand, including users' git configuration.
- Process spawning costs a few milliseconds per call. The cache absorbs repeated questions.
- A minimum git version must be documented and checked at startup.
