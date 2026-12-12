# 0011. Show reasons in the editor over the Language Server Protocol

Status: accepted · Date: 2026-12-12

## Context

The guard (ADR 0010) speaks up when a change is about to be committed. By then the work
is done, and the reason arrives as an obstacle. The better moment is while reading and
editing: hovering over odd-looking code should show why it is there, and editing it
should say so at once, before the commit.

Editors differ, but most of them speak the Language Server Protocol (LSP): Neovim,
Helix, Zed, Emacs, Sublime Text and the JetBrains IDEs out of the box or with a plugin,
VS Code through a small extension. One server reaches all of them.

What an editor shows is not what is on disk. The buffer has unsaved edits, and those are
the edits that matter: deleting an anchored line must show up before saving, and an
anchored range must not jump around while lines are inserted above it.

## Decision

- `warum lsp` is a language server over stdio. It serves the git repositories of the
  editor's workspace folders, and only files inside them; of nested repositories
  (submodules), the innermost owns a file. Files elsewhere get nothing, and the server
  never runs git outside those repositories.
- **Hover** on a line with a recorded reason shows the reason, its id, whether the code
  was edited since it was recorded, and a link to the record file. Lines without a
  recorded reason get no hover from `warum`: the editor's language servers already fill
  the hover, and an empty "no reason recorded" on every line would be noise.
- **Diagnostics** mark anchored code:
  - a _hint_ on every anchored range, so that people notice there is something to read;
  - a _warning_ where the buffer edits or deletes anchored lines, or where they were
    edited since the reason was recorded, with what to do: `warum keep <id>` if the
    reason still holds, delete `.warum/<id>.md` if not. A deletion stays marked where
    the lines were after it is saved and committed, until the record goes too.
- The history story (`warum <path>:<line>`) is not part of the hover. It takes a second
  or more, may contact the code host, and is wanted for a few lines, not every hover.
  It stays a command away; a code action may come later.
- Anchors are resolved against the files on disk as in the CLI (ADR 0008). The unsaved
  buffer is then compared with the saved file line by line (Myers' diff, in memory), and
  each anchor is followed through those hunks by the same rules as through history:
  untouched lines keep their place; edited ones are found again only where the hunks
  put them, among lines the edit added (a move), or as the same tokens wrapped
  differently; an untouched copy elsewhere cannot hide an edit. What is not found is
  reported as edited or, if its lines are gone, removed.
- The server re-resolves when the inputs change: a save, a change in `.warum/`, the
  index, `HEAD` or the branch it names (commits, checkouts), or a changed file under an
  anchor. It notices those by the files' sizes and times, without starting git, so
  typing stays cheap.
- Record text comes from the repository and may not be trusted. Hovers escape it as
  Markdown text, so it cannot form links, images, HTML, headings, lists or code blocks;
  the only link is the one to the record file that the server builds. Editors may still
  make a URL written out in the text clickable, with the URL in plain sight. Control
  characters are removed as in the CLI.
- The protocol subset (lifecycle, full document sync, hover, diagnostics) is implemented
  with the standard library, as the MCP server is (ADR 0009).
- A minimal VS Code extension in `editors/vscode` starts the server. The path of the
  `warum` executable is a machine-scoped setting and the extension does not run in
  untrusted workspaces, so a cloned repository cannot make VS Code start a program of
  its choice.

## Consequences

- Reasons show up while reading and editing, in any editor with an LSP client, and in
  the same words as `warum check` later.
- The warning appears as soon as an edit changes the meaning of anchored lines, while
  typing. Reformatting them does not count: the fingerprint finds them again, as in the
  guard.
- Changes made outside the editor (a `git checkout`, `warum keep` in a terminal) are
  picked up at the next event in the editor, not instantly.
- The VS Code extension has to be published to its marketplaces separately. Other
  editors need a few lines of configuration, shown in the README.
