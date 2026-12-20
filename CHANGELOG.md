# Changelog

All notable changes to `warum` are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). Until 1.0, the record format in `.warum/` and
the JSON output may still change in minor versions; such changes are listed here.

## [Unreleased]

## [0.7.2] - 2026-12-20

### Added

- The VS Code extension is published to the
  [Visual Studio Marketplace](https://marketplace.visualstudio.com/items?itemName=codingoncatnip.warum)
  with each release, so it installs by name and updates itself
  ([ADR 0029](docs/adr/0029-publish-the-vs-code-extension-to-the-marketplace.md)). It
  has an icon now.

### Changed

- The extension's identifier is now `codingoncatnip.warum`. If you installed an earlier
  `warum-<version>.vsix`, uninstall that extension (`achneoder.warum`) after installing
  the new one.

## [0.7.1] - 2026-12-17

### Changed

- For a line from an integration branch on GitHub, the story now shows the commit that
  added it to the branch, with its message, instead of the start of the squashed
  branch's message, which lists everything the branch brought (`--full` still shows
  it). `warum confirm` quotes that commit. In the JSON output it is `branch_commit`
  ([ADR 0028](docs/adr/0028-tell-the-commit-that-added-the-line-to-the-integration-branch.md)).
- A line from an integration branch that reads the same as other lines of its file is now
  told apart by its neighbours, so its inner pull request is found where they differ.

### Fixed

- On GitHub, a line from an integration branch is no longer told from a feature branch's
  pull request because that feature branch merged the integration branch in. Only a
  merge of a pull request into the integration branch counts as adding a line.

## [0.7.0] - 2026-12-17

### Added

- On GitHub, the story of a line also shows review discussions about the line's whole
  file, after those on and near the line ("Review discussion about this file"). In the
  JSON output such comments carry `on_file`
  ([ADR 0027](docs/adr/0027-tell-review-discussions-about-the-lines-file.md)).

## [0.6.1] - 2026-12-16

### Fixed

- On GitHub, pull requests merged into an integration branch that was rebased before it
  was merged are now recognized: by the scan, which lists their review discussions, and
  in the story of a line they brought. Before, the rewritten commits made them look like
  mere mentions
  ([ADR 0026](docs/adr/0026-recognize-pull-requests-merged-into-a-rebased-integration-branch.md)).

## [0.6.0] - 2026-12-16

### Added

- On GitHub, `warum harvest --scan` also reads the pull requests that an integration
  pull request merged into its branch, and lists their review discussions under it
  ("integrated by #200"); they count against `--limit`
  ([ADR 0024](docs/adr/0024-scan-the-pull-requests-integration-pull-requests-merged.md)).

## [0.5.0] - 2026-12-16

### Added

- On GitHub, a line brought in by a pull request that integrated others (a feature or
  integration branch merged as one, often squashed) is told from the inner pull request
  that added it, with its review discussion; the story names the integrating pull
  request below it, and `--json` has it as `integrated_by`
  ([ADR 0023](docs/adr/0023-follow-integration-pull-requests-to-the-inner-ones.md)).

## [0.4.0] - 2026-12-13

### Added

- Record why lines are there from the editor: the language server answers
  `warum/record`, and the VS Code extension adds **warum: Record Why These Lines Are
  Here** to the context menu and a link at the top of each story. An empty reason quotes
  the commit, as `warum confirm` does; lines without history yet take your own words
  ([ADR 0021](docs/adr/0021-record-a-reason-from-the-editor.md)).
- `warum harvest --scan [<path>...]` lists the review discussions worth recording of
  the pull requests merged last, found in the history of HEAD (`--limit`, default 30)
  ([ADR 0022](docs/adr/0022-scan-merged-pull-requests-for-reasons.md)).
- `warum harvest` marks discussions that are already recorded and does not record them
  twice.

### Changed

- `warum confirm` on a file that is not in the last commit says the lines have no
  history yet, instead of passing on git's error.
- `warum confirm -m` on a range with uncommitted lines records your words, with the
  history of the committed lines as sources and a note naming the others. Quoting such a
  range is still refused.

### Fixed

- Everything after `--` is taken as a path or target, also when there are several
  (`warum harvest --scan -- -a.go -b.go`); before, only the first was.

## [0.3.0] - 2026-12-13

### Added

- The story of a line in the editor: in VS Code, **warum: Why Is This Line Here?** in
  the context menu shows it beside the code, as `warum <path>:<line>` prints it, also
  in repositories without recorded reasons. Other editors ask the language server for
  it with the request `warum/story` (see the README). `warum lsp --offline` tells it
  from git history only.

## [0.2.0] - 2026-12-12

### Added

- Tracker links: references to items in Jira, ClickUp, Linear and other trackers
  outside the code host are listed as **Tickets** with their links, by patterns a team
  keeps in `.warum/links` or a person sets with `git config warum.link`. Nothing is
  fetched.

### Changed

- A line's story is told from the pull request its commit was reviewed in: the one the
  commit names ("(#12)") if the host confirms the commit belongs to it, or if it is a
  copy of the commit that pull request was merged with (cherry-picked onto a release
  branch); else the first one merged with it. No longer a later release or integration
  pull request that also contains it.

## [0.1.0] - 2026-12-12

The first release.

### Added

- `warum <path>:<line>` tells the story of a line: the commit that gave it its meaning,
  past commits that only reformatted, rewrapped or moved it, the pull request that merged
  it, the review discussion on that line and the issues it names. `--json` for tools.
- Reasons confirmed by people, stored as Markdown files in `.warum/` and anchored to
  lines that are followed through reformatting, insertions and renames: `warum add`,
  `warum confirm`, `warum list`, `warum keep`.
- `warum check` reports changes to code that has a recorded reason, for hooks and CI.
- `warum lsp` shows recorded reasons in editors and warns before an edit changes such
  code; a minimal VS Code extension is attached to the release.
- `warum mcp` offers read-only tools to AI agents over the Model Context Protocol.
- `warum harvest` keeps answers given in review discussions as reasons, following lines
  the pull request changed in answer to what it made of them.
- Code hosts: GitHub, GitLab (also self-hosted), Gitea and Forgejo (also self-hosted)
  and Bitbucket Cloud. Credentials are sent only to their own host.

[Unreleased]: https://github.com/Achneoder/warum/compare/v0.7.2...HEAD
[0.7.2]: https://github.com/Achneoder/warum/releases/tag/v0.7.2
[0.7.1]: https://github.com/Achneoder/warum/releases/tag/v0.7.1
[0.7.0]: https://github.com/Achneoder/warum/releases/tag/v0.7.0
[0.6.1]: https://github.com/Achneoder/warum/releases/tag/v0.6.1
[0.6.0]: https://github.com/Achneoder/warum/releases/tag/v0.6.0
[0.5.0]: https://github.com/Achneoder/warum/releases/tag/v0.5.0
[0.4.0]: https://github.com/Achneoder/warum/releases/tag/v0.4.0
[0.3.0]: https://github.com/Achneoder/warum/releases/tag/v0.3.0
[0.2.0]: https://github.com/Achneoder/warum/releases/tag/v0.2.0
[0.1.0]: https://github.com/Achneoder/warum/releases/tag/v0.1.0
