# 0018. Release binaries with provenance

Status: accepted, its release trigger superseded by
[ADR 0025](0025-publish-a-release-when-its-version-is-merged.md) · Date: 2026-12-12

## Context

Until now `warum` was installed with `go install`, which needs a Go toolchain. Teams that
want to try it on their repositories, in a hook or in CI, need a binary they can download
and trust. `warum` reads private code and is given tokens for code hosts, so where the
binary came from matters as much as that it runs.

Tools such as GoReleaser build and publish Go releases, but bring a large dependency and
configuration of their own into the one step that holds write access to the repository.
The build of `warum` is small: one `go build` per platform, without cgo.

## Decision

- A tag `vMAJOR.MINOR.PATCH` publishes a release. `scripts/release.sh` builds it, and
  the `Release` workflow runs it. Pull requests that touch the release build run the
  same build without publishing.
- Binaries for Linux, macOS and Windows on amd64 and arm64, built without cgo, with
  `-trimpath` and the version set from the tag. They come as `.tar.gz` (`.zip` for
  Windows) with the license, README and changelog. Archives are reproducible: every file
  gets the commit's time, and the same tagged commit and Go version give the same bytes.
  (Go writes the module version from the tag into the binary, so a rebuild needs the
  tag in the clone.)
- Release binaries are built with the newest stable Go, for its security fixes; `go.mod`
  keeps the oldest Go that builds `warum`. Tests run before the build.
- `SHA256SUMS` lists every asset. The workflow attests the build provenance of each asset
  with GitHub's artifact attestations, so `gh attestation verify` shows which workflow
  built it from which commit.
- Building and publishing are separate jobs: the build runs with read access only; only
  the publishing job, which runs no project code, may write releases and attestations.
  Actions are pinned to commits.
- The VS Code extension is attached as a `.vsix`, not published to a marketplace.
- The tag must match the version of the VS Code extension and a section of
  `CHANGELOG.md`, which becomes the release notes.
- Until 1.0, minor versions may change the record format and the JSON output; the
  changelog says so when they do.

## Consequences

- `warum` can be installed by downloading one file, and verified without trusting the
  download location alone.
- A release is cut by pushing a tag. The changelog and the extension's version have to be
  updated first, in a pull request, or the build fails.
- No package managers (Homebrew, Scoop, distribution packages) yet. They can be added on
  top of the release assets when someone needs them.
