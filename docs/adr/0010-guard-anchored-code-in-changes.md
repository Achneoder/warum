# 0010. Guard anchored code in changes

Status: accepted · Date: 2026-12-11

## Context

A recorded reason helps only if someone sees it before the code goes. People do not
run `warum` on every line they delete, and reviewers see the diff, not the `.warum/`
directory. The point where a reason must surface is the change itself: in a pre-commit
hook, in CI on a pull request, and for agents before they finish.

The check has to be precise in both directions. A guard that fires on reformatting,
moved code or edits next to a reason gets switched off. One that misses a deleted line
because an identical line exists elsewhere gives false confidence.

## Decision

- `warum check` compares a base commit with a target: the working tree (default), the
  staging area (`--staged`, for hooks), or `HEAD` since its merge base with a given
  revision (`warum check origin/main`, for CI).
- The records are read **as they were at the base**, from git objects, with the same
  checks as from disk (regular files only, size limits, strict parsing). Records that the
  change adds describe the new code and are not checked.
- Each anchor is first resolved at the base. Then its lines, as they are there, are
  followed through the change:
  - No hunk touches them: they pass. A rename or a move counts as untouched.
  - Touched, but found again with the same fingerprint and no fewer copies than
    before: they pass. This covers reformatting and moves within a file.
  - Otherwise the anchor is reported as `edited` (lines still mapped) or `removed`.
- A finding counts as **acknowledged** when the same change modifies or deletes the
  record file. `warum keep <id> [<lines>]` re-anchors a reason that still holds.
  Deleting the file retires one that does not. Either way the reason shows up in the
  diff, where reviewers look. There is no separate "ignore" marker: such markers
  are added once and then hide every later change.
- Exit codes: 0 when nothing open is left, 1 when there are open findings, 2 on usage or
  repository errors. CI needs the full history (`fetch-depth: 0`) to find the merge base.
- Agents get the same check as the read-only MCP tool `check_changes` (ADR 0009).

## Consequences

- Removing code with a recorded reason takes one extra, visible step. That is the
  purpose.
- Fingerprints ignore whitespace outside string literals and keep it inside them (ADR
  0006), so `"a b"` becoming `"ab"` is reported. Strings are recognised by a heuristic,
  not a tokenizer per language; where it misreads code, a reformatting may be reported,
  never a change passed. Exact tokens belong to syntax-aware anchors (roadmap stage 6).
  Re-wrapping is recognised the same way: a change counts as cosmetic when the touched lines hold the
  same normalised text before and after.
- Where the base location of an anchor is uncertain (no usable commit, and the lines
  are not where they were recorded), a change to any copy of the same lines is checked.
- Files git shows only as "binary" (binary content, or `-diff` in `.gitattributes`)
  count as touched; the fingerprint then decides.
- Anchors that were already lost at the base cannot be checked; `check` reports their
  number and `warum list` shows them.
- Changing a record file for any other reason in the same change also acknowledges
  its findings. Reviewers see that change; making it more formal is not worth the
  ceremony.
