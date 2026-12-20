# warum

> _warum_ (German): **why**

`warum` answers the question every codebase leaves open: **why does this code look the way it does?**

`git blame` tells you _who_ changed a line and _when_. The reason usually exists somewhere: a
review thread, an issue, an incident, a commit body. But it is scattered, and it is not
attached to the code. So teams (and AI agents) keep tearing down fences whose purpose
nobody remembers, and old bugs come back.

```console
$ warum src/auth/password-reset.service.ts:31
src/auth/password-reset.service.ts:31
    void this.sendResetEmail(email);

Introduced in 3f9a2c1e07 as src/auth/auth.controller.ts:88 · 2026-03-02 · Jane Doe
    fix(auth): prevent account enumeration on forgot-password

    Account lookup and email dispatch now run off the request path
    (fire-and-forget), so the response time is the same whether or not
    the account exists.

Looked past 1 cosmetic commit
    9b1d44a0c2  refactor: move password flows into a service (moved and adapted)

Pull request #214 · merged · @janedoe
    Prevent account enumeration on auth endpoints
    https://github.com/acme/shop/pull/214
```

_(Illustrative output.)_ The line looks odd: a promise nobody awaits. `blame` points at a
refactoring. `warum` sees that the refactoring only moved the line into a new file,
follows it back and finds the actual reason. Ignoring the promise on purpose keeps the
response time constant, so attackers cannot tell which accounts exist.

## What it does

1. Blames the line, ignoring whitespace and following code moved or copied between files.
2. Looks past commits that only **reformatted**, **re-wrapped** or **moved** the line, even
   when the move adapted it slightly. Every skipped commit is listed.
3. Finds the pull request that merged the origin commit, the **review discussion about
   that line** (on GitHub also one about its whole file), and the issues it resolves or
   mentions. On GitHub, if that pull request
   integrated others (a feature branch merged as one), it finds the inner pull request
   that added the line and the commit that brought it to the branch
   ([ADR 0023](docs/adr/0023-follow-integration-pull-requests-to-the-inner-ones.md),
   [ADR 0028](docs/adr/0028-tell-the-commit-that-added-the-line-to-the-integration-branch.md)).
4. Prints a short story with links to every source, or `--json` for tools and agents.

It works in any git repository, with no setup. Without network access or a token it
answers from git history alone.

## Install

Download the archive for your platform from the
[latest release](https://github.com/Achneoder/warum/releases/latest), unpack it and put
`warum` (`warum.exe` on Windows) on your `PATH`. To check that it was built by this
repository's release workflow from a tagged commit:

```sh
gh attestation verify warum_0.7.1_linux_amd64.tar.gz --repo Achneoder/warum
```

`SHA256SUMS` in the release lists the checksum of every file
([ADR 0018](docs/adr/0018-release-binaries-with-provenance.md)). With Go 1.24 or newer
you can also build it yourself:

```sh
go install github.com/Achneoder/warum/cmd/warum@latest
```

Requires git 2.24 or newer. For pull requests and issues on GitHub, `warum` uses
`GH_TOKEN`, `GITHUB_TOKEN` or your GitHub CLI login (`gh auth login`), in that order.
Public repositories work without a token at a low rate limit.

On GitLab, `warum` reads merge requests, their discussions and issues. For gitlab.com it
uses `GITLAB_TOKEN` or your `glab` login. A self-hosted instance has to be named once,
so that no token goes to a host merely because a remote points there:

```sh
git config --global --add warum.gitlab git.example.com
glab auth login --hostname git.example.com
```

`warum` then uses the token `glab` stored for that host, or `GITLAB_TOKEN` if
`GITLAB_HOST` names it ([ADR 0014](docs/adr/0014-gitlab-and-self-hosted-instances.md)).

On Gitea and Forgejo (codeberg.org and gitea.com out of the box, others named with
`git config --global --add warum.gitea <host>`), `warum` uses `GITEA_TOKEN` if
`GITEA_HOST` names the host, or `FORGEJO_TOKEN` with `FORGEJO_HOST`
([ADR 0015](docs/adr/0015-gitea-and-forgejo.md)).

On Bitbucket Cloud, `warum` uses an access token in `BITBUCKET_TOKEN`, or an API token
in `BITBUCKET_API_TOKEN` with your account's `BITBUCKET_EMAIL`. Bitbucket Cloud has no
issues, so links lead to pull requests only; Bitbucket Data Center is not supported
([ADR 0016](docs/adr/0016-bitbucket-cloud.md)).

## Usage

```text
warum [flags] <path>:<line>                 why is this line here?
warum add <path>:<line>[-<end>] -m <reason>  record a reason for lines
warum confirm <path>:<line>[-<end>]          record what the history says about them
warum list [<path>]                         show all records and whether their code is still there
warum check [--staged] [<base>]             report changes to code that has a recorded reason
warum keep <id> [<path>:<line>[-<end>]]     the reason still holds: anchor it to the code as it is now
warum harvest <pull request> [<n>...]       keep what review discussions explained
warum harvest --scan [<path>...]            find such discussions in the pull requests merged last
warum lsp [--offline]                       show reasons and stories in editors (Language Server Protocol, stdio)
warum mcp                                   serve read-only tools to AI agents (MCP, stdio)
```

Flags for the first form:

```text
  --json         print the answer as JSON
  --full         print descriptions and comments completely instead of excerpts
  --offline      use git history only; do not contact the code host
  --rev REV      ask about the file as of this revision instead of the working tree
  --max-depth N  look past at most N cosmetic commits (default 20)
  --no-cache     do not read or write cached code host responses
```

API responses are cached in your user cache directory (`warum/v1`). Deleting it is
always safe.

### Tickets in other trackers

If your team tracks work in Jira, ClickUp, Linear or another tracker outside the code
host, tell `warum` how to recognise and link its keys in `.warum/links`, committed with
the code:

```text
# Jira
\b(?:PAY|SHOP)-\d+\b   https://acme.atlassian.net/browse/{id}
# ClickUp: the link takes the part after CU-
CU-([0-9a-z]+)        https://app.clickup.com/t/{id}
```

The keys found in the origin commit and its pull request are then listed as **Tickets**
with their links. Nothing is fetched, so no tracker token is needed. To try a pattern
without committing it: `git config --add warum.link '<pattern> <url>'`
([ADR 0019](docs/adr/0019-link-tracker-items-by-pattern.md)).

### Recording reasons

Once you know why code is the way it is, keep the answer with the code:

```console
$ warum confirm src/auth/password-reset.service.ts:30-32
$ git add .warum && git commit -m "docs: record why password reset is fire-and-forget"
```

`confirm` quotes the commit that introduced the lines and links it with its pull request
and resolved issues. `add -m "…"` records your own words instead. Each record is a small
Markdown file in `.warum/`, reviewed like any other change. From then on, `warum` shows
the reason first for everyone, and follows the lines through reformatting, insertions
and file renames. If the code is edited later, the reason is still shown, with a
warning that it may no longer hold.

### Keeping what reviews explained

When a review discussed some lines and got an answer, `warum harvest` keeps it:

```console
$ warum harvest 412
Review discussions of #412 "Round per line item":

  [3] src/billing/total.ts:42
      reviewer: Why per line and not once for the total?
      dev: The tax authority rounds every line; rounding the sum fails audits (#398).
      https://github.com/acme/shop/pull/412#discussion_r1234

$ warum harvest 412 3
```

The second command records the discussion as the reason for those lines, quoting it (or
your own words with `-m`), if the lines are still there unchanged. When the pull request
changed the lines in answer, the discussion is followed to what it made of them
([ADR 0017](docs/adr/0017-follow-reviewed-lines-through-the-fix.md)). `--all` also lists
discussions started by a bot and those whose lines are not found.

To find such discussions without knowing the pull requests, scan the ones merged last:

```console
$ warum harvest --scan src/billing
```

It reads the latest 30 pull requests found in the history of HEAD (`--limit` for more),
only those that changed the given paths, and lists the discussions you could record,
leaving out those already recorded. On GitHub it also reads the pull requests that an
integration pull request merged into its branch, listed under it with their discussions
on the given paths; they count against the limit ([ADR 0024](docs/adr/0024-scan-the-pull-requests-integration-pull-requests-merged.md)).
It records nothing itself: record the ones worth keeping with
`warum harvest <pull request> <number>`
([ADR 0022](docs/adr/0022-scan-merged-pull-requests-for-reasons.md)).

On GitLab, give the merge request as `!412`.

### Guarding changes

`warum check` reports when a change edits or removes code that has a recorded reason,
and exits with 1:

```console
$ warum check
warum check: this change edits or removes code that has a recorded reason.

  k3xq7mfa  edited  src/billing/total.ts:42
            Rounded per line item because the tax authority does.

Read the reason in .warum/k3xq7mfa.md. Then, in the same change:
  - if it still holds:  warum keep k3xq7mfa   (anchors it to the code as it is now)
  - if it no longer holds: delete .warum/k3xq7mfa.md
Reviewers then see the reason next to the code.
```

Reformatting, moving code and editing the lines around it do not count. Once the record
is kept or deleted in the same change, the check passes, and the reason shows up in the
diff for reviewers.

As a pre-commit hook (`.git/hooks/pre-commit`, or your hook manager's equivalent), so
colleagues without `warum` are not blocked:

```sh
#!/bin/sh
if command -v warum >/dev/null 2>&1; then exec warum check --staged; fi
```

In CI on pull requests (GitHub Actions; the full history is needed to find the merge base):

```yaml
- uses: actions/checkout@v5
  with:
    fetch-depth: 0
- uses: actions/setup-go@v6
  with:
    go-version: stable
- run: go run github.com/Achneoder/warum/cmd/warum@latest check "origin/$BASE"
  env:
    BASE: ${{ github.base_ref }}
```

### Shallow clones

`warum` reads the line's story from the git history, so it can only go back as far as the
clone does. CI checkouts often fetch a single commit, and `git clone --depth` cuts the
history too. When a line's origin lies beyond the cut, `warum` shows the oldest commit it
has and adds the note "The history is shallow, so the line may be older than shown".
`warum confirm` then does not quote that commit as the reason unless you give one with
`-m`, and `warum check` stops with "no common history" if the merge base is missing.
Fetching more history fixes all three:

```sh
git fetch --deepen=1000   # or: git fetch --unshallow
```

In CI, check out with `fetch-depth: 0`, as in the example above.

### In the editor

`warum lsp` is a language server. Editors that speak the Language Server Protocol show
the recorded reason when you hover over anchored code, mark that code with a hint, and
warn as soon as an unsaved edit changes or removes it, with what to do about it. Lines
without a recorded reason stay quiet. On request, the server also tells the story of the
line under the cursor, as `warum <path>:<line>` does, without leaving the editor
([ADR 0020](docs/adr/0020-ask-for-a-line-s-story-in-the-editor.md)), and records why
selected lines are there, as `warum confirm` does
([ADR 0021](docs/adr/0021-record-a-reason-from-the-editor.md)).

**VS Code:** install **warum** from the
[Visual Studio Marketplace](https://marketplace.visualstudio.com/items?itemName=codingoncatnip.warum)
(`code --install-extension codingoncatnip.warum`), or `warum-<version>.vsix` from the
[release](https://github.com/Achneoder/warum/releases/latest) with
`code --install-extension warum-0.7.1.vsix`, or build it from
[`editors/vscode`](editors/vscode). It starts `warum lsp` and does not run in untrusted
workspaces. Right-click a line and choose **warum: Why Is This Line Here?** to see its
story beside the code. To keep a reason, select the lines and choose **warum: Record Why
These Lines Are Here**, or use the link at the top of a story.

**Neovim** (0.11 or later), in your configuration:

```lua
vim.lsp.config('warum', { cmd = { 'warum', 'lsp' }, root_markers = { '.git' } })
vim.lsp.enable('warum')

-- :Warum shows the story of the line under the cursor in a split.
vim.api.nvim_create_user_command('Warum', function()
  local client = vim.lsp.get_clients({ bufnr = 0, name = 'warum' })[1]
  if not client then return vim.notify('warum is not running', vim.log.levels.WARN) end
  local params = vim.lsp.util.make_position_params(0, client.offset_encoding)
  client:request('warum/story', params, function(err, story)
    if err then return vim.notify('warum: ' .. err.message, vim.log.levels.WARN) end
    vim.cmd('vnew')
    vim.api.nvim_buf_set_lines(0, 0, -1, false, vim.split(story.text, '\n'))
    vim.bo.buftype, vim.bo.bufhidden, vim.bo.modifiable = 'nofile', 'wipe', false
  end, 0)
end, { desc = 'Why is this line here?' })
```

**Helix**, in `languages.toml`, then add `warum` to the `language-servers` of each
language you want it for, next to the servers already listed there:

```toml
[language-server.warum]
command = "warum"
args = ["lsp"]
```

Other editors with a generic LSP client need the same command, `warum lsp`, for all
file types. To show a line's story, send the request `warum/story` with the parameters
of a hover (`textDocument`, `position`); the answer is `{ "path", "line", "text" }`. To
record a reason, send `warum/record` with `textDocument`, `range` and `reason` (empty to
quote the commit); the answer is `{ "id", "file", "uri", "notes" }`.

### With AI agents

Agents are quick to remove code that looks unnecessary. `warum mcp` gives them the
context first: a `reasons_in_range` tool to call before changing lines, `why_line` for
the story of a line, `list_reasons`, and `check_changes`, which runs `warum check` on
the uncommitted changes before the agent finishes. The tools only read, and only inside the
repository the server was started in. Recording reasons stays with people.

For Claude Code, from the repository:

```sh
claude mcp add warum -- warum mcp
```

Other MCP clients take the same command in their configuration:

```json
{ "mcpServers": { "warum": { "command": "warum", "args": ["mcp"] } } }
```

## Status

**[v0.7.1](CHANGELOG.md)**: archaeology, through integration pull requests on GitHub,
confirmed reasons stored in the repository, read-only tools for AI agents, a check for
hooks and CI, reasons and line stories in the editor, recording reasons from it, reasons
harvested from review discussions, also across the pull requests merged last and those
they integrated, and links to tickets in trackers outside the code host, on GitHub,
GitLab, Gitea, Forgejo and Bitbucket Cloud. Until 1.0, the record format and the JSON output may still change; the
[changelog](CHANGELOG.md) says when.

- [Concept](docs/concept.md): problem, goals, non-goals, architecture, roadmap
- [Architecture decisions](docs/adr/)

## Principles

- **One binary, zero setup.** Install once and it works in any Git repository right away,
  even one with no stored knowledge.
- **Knowledge travels with the code.** Confirmed reasons live as plain files in the
  repository: reviewable, versioned, identical for everyone.
- **Harvest, don't demand.** Reasons are collected where they already exist, and when
  someone asks. Nobody documents on stock.
- **Honest about certainty.** A reason derived automatically is labelled as such. Only a
  human confirms.
- **Safe on untrusted repositories.** Credentials only ever go to the host they belong to.

## License

[MIT](LICENSE)
