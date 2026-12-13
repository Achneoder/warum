# 0021. Record a reason from the editor

Status: accepted · Date: 2026-12-13

## Context

Since ADR 0020 the editor tells a line's story on request. Reading it is often the
moment someone understands why the code is there, and the moment to keep that
understanding. Recording it meant switching to a terminal and typing
`warum confirm <path>:<start>-<end>`, with line numbers copied from the editor. Few
people do that while reading code, so the reasons that would help the next reader are
not recorded.

## Decision

- The server answers a request of its own, `warum/record`, with a document, a range and
  a reason. It records the reason for the lines of the range as `warum confirm` does:
  an empty reason quotes the commit that introduced the lines, otherwise the person's
  words are saved, with the commits as sources. Lines that have no history yet, such as
  a new file, are recorded with the person's words alone, and with a note saying so;
  quoting is refused there, since there is nothing to quote. Its capabilities say so
  (`experimental.warumRecord`).
- A range that ends at the start of a line leaves that line out, as a selection of whole
  lines does. At most 200 lines, as on the command line, and a reason of at most 64 KiB.
- The lines are those of the saved file, mapped from the buffer as for a story. Every
  line of the range must be unchanged in the buffer and the lines must stay together in
  the saved file: a reason is anchored to code everyone will see once it is committed,
  not to an unsaved edit. If the file changes on disk before the record is written, it
  is refused instead of anchored to lines nobody looked at; the file is read again
  right before the record is written, and a cancelled request writes nothing.
- The record is written to `.warum/` and nothing else: no commit, no staging. It joins
  the change like any other file, and goes through review with it.
- The request runs in the background like a story, one at a time and cancellable. Once
  the record is saved, the server shows its hint before it answers, so the editor shows
  the result at once.
- The VS Code extension adds a command, **warum: Record Why These Lines Are Here**, to
  the context menu and the command palette. It asks for the reason in an input box;
  leaving it empty quotes the commit, Escape records nothing. A story offers the same
  for the line it is about, in a link at its top. The answer names the file written and
  offers to open it. The lines are numbered as the editor showed them, so if the file
  is edited while the reason is typed, or since the story was told, nothing is recorded
  and the person is asked to select the lines again.

## Consequences

- Reading a story and recording it are one click apart, and the record is reviewed with
  the change, as one written on the command line.
- Recording stays with people: the MCP server (ADR 0013) still only reads.
- The record still has to be committed; the editor says so, and `warum check` in CI
  notices records that point at lines nobody kept.
