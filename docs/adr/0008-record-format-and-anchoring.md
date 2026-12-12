# 0008. Record format and anchoring

Status: accepted · Date: 2026-12-11

## Context

ADR 0004 put confirmed reasons into `.warum/` as Markdown files with YAML front matter.
Implementing it raised three questions: how much YAML to support without a dependency,
how a record stays attached to code that keeps changing, and how far to trust records
in a repository someone else wrote.

## Decision

**Format.** One file per record, `.warum/<id>.md`, ids are 8 random base32 characters.
The front matter holds `id`, `status` (`confirmed`), `confirmed` (date), `anchors` and
`sources`; the body is the reason in Markdown. `warum` reads exactly the YAML subset it
writes, plus comments, quoting and CRLF line endings, and rejects anything else instead of
guessing. Unknown top-level keys are ignored, so later versions can add fields.

**Anchors.** An anchor is a path, a line range (at most 200 lines), a fingerprint and,
when the file had no uncommitted changes, the commit the lines were taken from. The
fingerprint hashes the lines after the same normalisation used for cosmetic commits
(ADR 0006), so a formatter run does not detach a record. Resolution, in order:

1. the fingerprint matches at the recorded lines: **current**;
2. otherwise the lines are followed through the diff from the recorded commit to the
   working tree (insertions above shift them, renames move them); if the fingerprint
   matches exactly there, or in lines the same diff added elsewhere in the file (the
   block was moved), or the hunks touching the lines keep the same tokens (a formatter
   wrapped them over more or fewer lines): **current**. History comes before a search by content because a line
   can occur more than once, and the record is about the copy history leads to: an
   untouched copy elsewhere never hides that the anchored lines were edited or deleted;
3. if the lines still exist but were edited: **changed**. The record is still shown,
   with a warning that the code changed since it was confirmed;
4. if the file or all lines were deleted, and were not moved: **lost**.

Without a usable commit (none recorded, or not in this clone after a squash merge), the
fingerprint is searched in the recorded file, nearest the recorded lines.

`current`, `changed` and `lost` are computed on every run, never stored. The stored
`status` stays `confirmed`, so a record does not need rewriting when code moves.

**Trust.** Records are repository content and may come from anyone. Anchor paths must
be clean relative paths inside the repository. Neither anchored files nor record files
are read through symbolic links. Record files are size-limited, their file name must
match their id, and invalid records are reported, never used. All terminal output is
stripped of control characters and bidirectional overrides.

**Confirming a range.** `warum confirm` traces every line of the range, ignoring lines
too short to say anything (`}`), quotes the message of the _oldest_ origin (where the
block's logic was introduced) and keeps the other origins as sources.

## Consequences

- Records survive formatting, insertions, moves within a file and file renames. Moves
  across files are found only through renames for now. Symbol anchors (roadmap stage 6)
  will improve this.
- "Changed" makes stale reasons visible instead of silently wrong or silently gone.
- Line numbers in a record go stale as code moves. They are hints, and `warum list`
  shows where a record points now.
