# warum for VS Code

Shows why code looks the way it does, without leaving the editor:

- **Recorded reasons.** Code your team anchored a reason to (with
  [warum](https://github.com/Achneoder/warum), in `.warum/`) gets a faint hint. Hover over
  it to read the reason.
- **Warnings on edits.** As soon as an unsaved edit changes or removes such code, the hint
  turns into a warning that says what to do about it.
- **A line's story, on request.** Right-click any line and choose **warum: Why Is This
  Line Here?**: the commit that gave the line its meaning, its pull request, the review
  discussion about it, linked issues and tickets. This works in every repository, also
  one without a single recorded reason.
- **Recording reasons.** Select lines and choose **warum: Record Why These Lines Are
  Here**, or use the link at the top of a story: your words, or the quoted commit, are
  saved in `.warum/` for everyone who reads the code after you.

The extension is a thin client: it starts `warum lsp` and shows what that language server
answers. **It needs the `warum` program**, which the extension does not include: see
[Install](#install).

## Install

You need VS Code 1.91 or later, git 2.24 or later, and the `warum` program.

1. **Install `warum`.** Download the archive for your platform from the
   [latest release](https://github.com/Achneoder/warum/releases/latest), unpack it and put
   `warum` (`warum.exe` on Windows) on your `PATH`. Check with `warum --version`.
2. **Install the extension.** In VS Code, search the Extensions view for **warum** by
   codingoncatnip, or run

   ```sh
   code --install-extension codingoncatnip.warum
   ```

   It updates itself with each release. Each
   [release](https://github.com/Achneoder/warum/releases) also has it as
   `warum-<version>.vsix`, for `code --install-extension warum-<version>.vsix` or
   **Install from VSIX…** under **…** at the top of the Extensions view.

3. **Trust the workspace.** The extension runs git and the `warum` program, so it is off
   in [Restricted Mode](https://code.visualstudio.com/docs/editor/workspace-trust).

To check the downloads: every archive has a build attestation
(`gh attestation verify <archive> --repo Achneoder/warum`), and `SHA256SUMS` lists the
checksum of every file, the `.vsix` included (`sha256sum -c SHA256SUMS --ignore-missing`).

Use the extension with the `warum` of the same release. The story of a line needs a
`warum` v0.3.0 or later, recording a reason v0.4.0 or later; with an older one the
command asks you to update.

## Settings

| Setting      | Default | Meaning                                                                                                                                       |
| ------------ | ------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `warum.path` | `warum` | The program to start, if `warum` is not on the `PATH` VS Code sees. A user setting only: a workspace's `.vscode/settings.json` cannot set it. |

## Using it

### Hints and warnings

| You see                                          | It means                                                  | What to do                                                                                                     |
| ------------------------------------------------ | --------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| A hint (faint dots) on some lines                | A reason is recorded for them.                            | Hover to read it before you change the code.                                                                   |
| "This edits code with a recorded reason"         | Your unsaved edit changes those lines.                    | If the reason still holds, save and run `warum keep <id>`. If not, delete `.warum/<id>.md` in the same change. |
| "Edited since the reason was recorded"           | Someone changed the lines after the reason was confirmed. | Check the reason. Still true: `warum keep <id>`. No longer true: delete the record.                            |
| "Code with a recorded reason … was removed here" | The lines are gone, in the buffer or in a commit.         | Restore them, or delete the record in the same change.                                                         |

Reformatting, moving code and editing around it do not count as changes. Lines without a
recorded reason stay quiet. To record one, see
[Recording reasons](https://github.com/Achneoder/warum#recording-reasons).

### The story of a line

Put the cursor on a line, then right-click and choose **warum: Why Is This Line Here?**,
or run the same command from the Command Palette. A progress note appears while `warum`
reads the history and asks the code host; you can cancel it there. The story opens beside
the editor as a read-only text document, the same text `warum <path>:<line>` prints in a
terminal. Its links open with Ctrl+click (Cmd+click on macOS).

Good to know:

- The story is about the **saved** file. Lines you inserted above are taken into account,
  but a line you changed yourself and did not save has no history yet: save the file
  first, or ask about a line you did not change.
- At most two stories are told at a time, each for at most a minute.
- Hovers and warnings keep working while a story is told.

### Recording why lines are there

Select the lines, then right-click and choose **warum: Record Why These Lines Are Here**,
or run it from the Command Palette. A story offers the same for its line, with the link
**Record why this line is here…** at its top. Type the reason in the box that appears:

- **Your own words** are saved as the reason, with the commits that introduced the
  lines as sources.
- **Nothing** quotes the message of the commit that introduced the lines, as
  `warum confirm` does. Lines without history yet, such as a new file, need your words.
- **Escape** records nothing.

The record is written to `.warum/` and its hint appears on the lines at once. Choose
**Open** to read or edit it. It is not committed for you: commit it with the change, so
that everyone sees it and it is reviewed like code.

## Code host access

The story uses the same access as the command line: on GitHub `GH_TOKEN`, `GITHUB_TOKEN`
or your GitHub CLI login, on other hosts what the
[main README](https://github.com/Achneoder/warum#install) describes. Without access the
story is told from git history alone, with a note saying so.

VS Code started from the Dock, the Start menu or a desktop launcher does not see variables
set in your shell profile, such as `GH_TOKEN`. On GitHub and GitLab, log in with
`gh auth login` or `glab auth login` instead. On Gitea, Forgejo and Bitbucket, `warum`
reads tokens from environment variables only: start VS Code from a terminal where they are
set, with `code .`.

Hints, hovers and warnings never contact the network. Only the story of a line does, and
only the code host of the repository's `origin` remote; a token is only ever sent to the
host it belongs to. Responses are cached in your user cache directory (`warum/v1`).

## Troubleshooting

The extension logs to **View → Output**, channel **warum**.

| Message or symptom                                               | Cause and fix                                                                                                                         |
| ---------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| warum: could not start "warum lsp"                               | `warum` is not on the `PATH` VS Code sees. Set `warum.path` to its full path, then run **Developer: Reload Window**.                  |
| warum is not running                                             | The server did not start or stopped. See the output channel, fix the cause, then reload the window.                                   |
| This version of warum cannot …                                   | `warum` is older than the extension. Install the `warum` of the same release.                                                         |
| warum: open a file of the workspace and put the cursor on a line | The command was run without a file editor in front, or on an untitled buffer. Click into a saved file first.                          |
| These lines have unsaved changes                                 | Save the file first: a reason is anchored to the saved lines.                                                                         |
| The lines have no history yet                                    | There is no commit to quote yet. Type a reason, or commit the lines first.                                                            |
| The file changed meanwhile                                       | The file was edited while you typed the reason, or changed on disk while it was recorded. Select the lines again and record again.    |
| the file changed since its story was told                        | The file was edited after the story appeared. Ask for the story again, or select the lines and record from the editor.                |
| Already recording a reason                                       | Wait until the first one is saved.                                                                                                    |
| A reason anchors at most 200 lines                               | Select fewer lines, or record the reason in an ADR and link to it.                                                                    |
| This line has unsaved changes                                    | Save the file, or ask about a line you did not change.                                                                                |
| This file is too large for the editor                            | The open buffer is larger than 8 MiB. Run `warum <path>:<line>` in a terminal.                                                        |
| Already telling 2 stories                                        | Two stories are still being told. Wait for one, or cancel it from its progress note.                                                  |
| Telling the story took too long                                  | The code host answered too slowly (more than a minute). Try again, or run `warum <path>:<line>` in a terminal.                        |
| The file was saved while its story was told                      | Ask again.                                                                                                                            |
| … belongs to another git repository                              | The file is in a repository nested in the one you opened, such as a vendored clone. Open that repository as a folder to ask about it. |
| This file is not in a git repository of the workspace            | Open the repository's folder in VS Code, or add it to the workspace.                                                                  |
| warum cannot read this file                                      | The saved file is a symbolic link, larger than 8 MiB, or not readable.                                                                |
| No hints, no command, nothing in the output channel              | The workspace is not trusted (Restricted Mode).                                                                                       |

## Building it yourself

```sh
npm ci
npm test
npm run package
code --install-extension warum-*.vsix
```

`npm test` runs the extension against stand-ins for the VS Code API. All logic lives in
the language server, in Go; see
[ADR 0011](https://github.com/Achneoder/warum/blob/main/docs/adr/0011-show-reasons-in-the-editor-over-lsp.md),
[ADR 0020](https://github.com/Achneoder/warum/blob/main/docs/adr/0020-ask-for-a-line-s-story-in-the-editor.md)
and
[ADR 0021](https://github.com/Achneoder/warum/blob/main/docs/adr/0021-record-a-reason-from-the-editor.md).
