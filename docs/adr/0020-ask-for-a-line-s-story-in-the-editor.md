# 0020. Ask for a line's story in the editor

Status: accepted · Date: 2026-12-13

## Context

The language server (ADR 0011) shows recorded reasons. In a repository that has none
yet, which is every repository that starts using `warum`, the editor stays quiet, and
the answer people want first, where a line came from and why, is only on the command
line. Switching to a terminal and typing a path and line number is enough friction that
it does not happen while reading code.

ADR 0011 kept the history story out of the hover on purpose: it takes a second or more
and may contact the code host, and it is wanted for a few lines, not on every movement
of the mouse. That still holds. What is missing is a way to ask for it.

## Decision

- The server answers a request of its own, `warum/story`, with the parameters of a
  hover (document and position). It tells the story of that line as
  `warum <path>:<line>` prints it, with the same tokens, cache, tracker links and
  recorded reasons, and returns it as text with the file and line it is about. Its
  capabilities say so (`experimental.warumStory`), so a client can tell an older server.
- The story is told for the saved file, where the history is. A line of an unsaved
  buffer is mapped to the saved file by the same line diff the diagnostics use; a line
  the unsaved changes added or edited has no history yet, and the request is refused
  with that reason instead of telling the story of whatever line has its number on disk.
  An open buffer always counts, even an emptied one; one too large to compare is
  refused. If the file is saved while its story is told, the line may have moved, and
  the client is asked to try again instead of getting the story of another line.
- Stories are told in the background, so hovers and diagnostics are answered meanwhile.
  At most two at a time, each for at most a minute; the client can cancel one
  (`$/cancelRequest`), and the shutdown request stops those still being told.
- Only files inside the workspace's repositories are served, as for hovers, and the
  story is told from the repository that serves the file: a file of a repository nested
  in it that is no workspace folder (a vendored clone, say) is refused, since nobody
  chose to contact that repository's remote.
  `warum lsp --offline` tells stories from git history only.
- The VS Code extension adds a command, **warum: Why Is This Line Here?**, to the
  editor's context menu and the command palette. It shows the story beside the editor
  as a read-only plain-text document: no Markdown, no HTML, so text from commits, pull
  requests and issues cannot form links or markup, while URLs written out in it stay
  clickable in plain sight. Other editors call the request in a few lines of
  configuration (see the README).
- It is a request of its own, not `workspace/executeCommand`: the VS Code language
  client turns every command a server announces into an editor command of the same
  name, without the arguments it needs.

## Consequences

- A team can try `warum` in the editor before it has recorded a single reason, and the
  story is one click from the code. Recording it is still a command line away
  (`warum confirm`); doing that from the editor is a possible next step.
- The editor's own environment decides which tokens `warum` finds: an editor started
  from the desktop may not see `GH_TOKEN` from a shell profile, while a `gh auth login`
  works everywhere.
- Editors other than VS Code need a small piece of configuration to show the story.
