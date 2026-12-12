# 0012. Harvest reasons from review discussions

Status: accepted, amended by [ADR 0017](0017-follow-reviewed-lines-through-the-fix.md) ·
Date: 2026-12-12

## Context

Code review is where many reasons are spoken out loud: a reviewer asks "why not round the
total once?", the author answers, the pull request is merged, and the answer is never
read again. The concept (§4) names review as one of the moments knowledge enters
`warum`, and left open how: a bot comment, a code host app, or a local command.

A bot or an app needs a service, an installation per repository and write access to
pull requests. `warum` has no service (§3). The person who knows whether an answer
still holds is the one looking at the code now.

## Decision

- `warum harvest <pull request>` is a local command. It reads the pull request's review
  comments through the code host API, with the same token and cache as the history
  story, and writes nothing to the host.
- It groups comments into threads and lists those worth recording: the first comment
  asks something (a question mark, or why/warum/wieso/weshalb/reason), it is not from a
  bot, someone other than the asker answered, and the lines are still those of the pull
  request's final state (not outdated). `--all` lists every answered thread, marked
  with why it was left out. Comments on removed lines are never listed: there is no
  code left to anchor to.
- Threads are numbered by when they were started, among all threads, so a number means
  the same discussion with and without `--all`.
- The discussed lines are found in the working tree like an anchor (ADR 0008): their
  text comes from the comment's diff hunk, their position and commit from the comment,
  and history follows them from there, before any look at the old position, so an
  equal line that moved into that place cannot stand in for an edited one. Only a
  clone without that commit (squash merges) looks for them by content; any other
  failure to follow history leaves them not found.
- `warum harvest <pull request> <number>...` records each given discussion as a
  confirmed reason for those lines, but only if they are there unchanged; edited or
  missing lines are refused with a pointer to `warum add`. The reason is read first;
  then the lines are read once, through the repository's store (no links, nothing
  outside it), and the anchor is made from that read only if it still shows the
  reviewed lines (or the same tokens wrapped differently). The record quotes the thread
  (at most six comments of twenty lines and 4 KiB each,
  always including the answer that made it a candidate, cleaned of control characters)
  unless `-m` gives the person's own words, and links the thread and the pull request
  as sources.
- Text from the code host is untrusted: it is cleaned before it is printed or stored,
  and the comment's path must be a valid path inside the repository.

## Consequences

- A reason given in review can be kept with one command, by the person who decides it
  is worth keeping, and is reviewed again as a `.warum/` file in their change.
- Only GitHub is supported until other code hosts get a provider.
- In repositories where reviews are mostly automated findings answered with fixes,
  the default listing is often empty. `--all` shows those threads, but the comment sits
  on the lines that had the problem, not on the fix, so `-m` and the right lines may
  serve better there.
