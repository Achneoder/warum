# 0004. Store knowledge as files in the repository

Status: accepted · Date: 2026-12-11

## Context

The tool is installed globally, but its knowledge must be shared. Rationale that lives on
one machine is a private note. The value comes from every colleague, CI and agent seeing
the same answer. Options:

1. **Files in the repository** (`.warum/`): visible and reviewable in pull requests,
   versioned with the code, no extra setup.
2. **Dedicated git refs** (`refs/warum/*`, like `git notes`): invisible in the working
   tree, but not fetched or pushed by default, easily lost on rewrites and invisible in
   forge UIs.
3. **External service**: contradicts the zero-setup, no-server goal.

## Decision

Store confirmed rationale as one Markdown file with YAML front matter per entry in
`.warum/` at the repository root. One file per entry avoids merge conflicts.

## Consequences

- Rationale changes are reviewed like code. That fits, since they are claims about code.
- A visible directory in the repository. Teams opt in simply by having one.
- Derived data (caches, indexes) never goes there, only into the per-user cache.
