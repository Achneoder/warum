# 0027. Tell review discussions about the line's file

Status: accepted · Date: 2026-12-16

## Context

The story of a line shows review discussions of the pull request that gave the line its
meaning: threads on the line itself, then threads a few lines away. GitHub also lets
reviewers comment on a whole file. Such comments have no line, so the story never showed
them.

Reviewers use them for feedback from trying the change and for notes on style, but also
for questions about how the file is organized, and the answers to those explain the code
as it is. They are not found anywhere else.

## Decision

- On GitHub, a review comment on a whole file is read as such. In the story of a line,
  a thread on the line's file (as the pull request left it, or as it is now) is shown as
  "Review discussion about this file", after the threads on and near the line. The
  limit of three threads applies to all of them, so a file thread never pushes out one
  on the line.
- `warum harvest` does not offer them: a record is anchored to lines, and a reason about
  a whole file has none. The JSON output marks such comments with `on_file`.

## Consequences

- The story can explain how a file is organized when no thread is on the line asked
  about, at no extra request: the review comments are read anyway.
- A thread about the file may concern other lines than the one asked about. Its heading
  says so, and it comes last.
- Recording reasons for a whole file stays open until a record format for it is needed.
