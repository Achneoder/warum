# Working on warum

`warum` answers why a line of code looks the way it does. Read `docs/concept.md` for goals
and roadmap, and `docs/adr/` for the decisions behind the current design. Do not re-decide
an accepted ADR silently: propose a new ADR that supersedes it.

## Conventions

- Go, standard library only unless an ADR says otherwise. `go 1.24` minimum.
- Commits follow [Conventional Commits](https://www.conventionalcommits.org/).
- Before committing: `gofmt -l .` prints nothing, `go vet ./...`, `golangci-lint run ./...`
  and `go test -race ./...` pass.
- Work on a branch and open a pull request against `main`.
- Record significant decisions as a new ADR (`docs/adr/NNNN-title.md`) and add it to
  `docs/adr/README.md`.
- List user-visible changes under `[Unreleased]` in `CHANGELOG.md`. A release is a pull
  request that turns `[Unreleased]` into a version and sets the VS Code extension to it;
  merging it publishes the release, creates the tag `vX.Y.Z` and publishes the extension
  to the Visual Studio Marketplace (ADR 0018, ADR 0025, ADR 0029).
  Change the extension's version only in such a pull request.

## Invariants (each has tests; keep it that way)

- Only full SHAs reach git as revisions; user revisions go through `ResolveCommit`.
  Paths are passed after `--`.
- Credentials go only to the host they belong to (ADR 0007).
- A code host provider is scoped to one repository; references into other repositories
  are never fetched.
- Nothing inferred is presented as fact. Every part of an answer names its source.
- A commit that changed a line's meaning is never skipped. When unsure, stop.
- Repository content (records, PR text) is untrusted: paths stay inside the repository,
  symlinks are not followed, terminal output is sanitized.
- Agent tools only read, and only inside the server's repository (ADR 0009).
- `check` reads records as they were at the base, from git objects, with the same checks
  as from disk; it must not miss a removed line because an identical one exists (ADR 0010).

## Layout

- `cmd/warum`: CLI entry point
- `internal/history`: git CLI wrapper (blame, diff, commit) and cosmetic-change detection
- `internal/trace`: walks a line back to its meaningful origin
- `internal/forge`: code host access (GitHub, GitLab, Gitea and Forgejo, Bitbucket Cloud),
  remote parsing, issue references
- `internal/knowledge`: records in `.warum/`: format, storage, anchoring
- `internal/guard`: `warum check`, records at a base against a change
- `internal/mcp`: minimal MCP server (stdio JSON-RPC) for agent tools
- `internal/story`: assembles the answer
- `internal/tracker`: links references to items in trackers outside the code host
- `internal/render`: text and JSON output
- `internal/cache`: per-user cache of API responses
- `internal/gittest`: helpers that build throwaway repositories in tests
- `scripts/release.sh`: builds the release archives (run by `.github/workflows/release.yml`)
