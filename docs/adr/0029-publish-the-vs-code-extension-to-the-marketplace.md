# 0029. Publish the VS Code extension to the Marketplace

Status: accepted · Date: 2026-12-20

## Context

The VS Code extension shipped only as a `.vsix` file attached to each release
([ADR 0018](0018-release-binaries-with-provenance.md)). Installing it took a download and a
command, and every release had to be installed again by hand. The Visual Studio
Marketplace installs an extension by name and updates it on its own.

Publishing to the Marketplace used to need a Personal Access Token from Azure DevOps,
stored as a repository secret. Such tokens are long-lived, and global ones are being
retired. The Marketplace now also trusts a GitHub Actions workflow by its identity
(Trusted Publishing): the workflow exchanges its OpenID Connect token for a Marketplace
credential that lasts minutes.

## Decision

- The extension is published to the Visual Studio Marketplace as `codingoncatnip.warum`,
  under the maintainer's publisher.
- The release workflow publishes it in a job of its own, after the GitHub release, with
  `vsce publish --oidc`. The Marketplace's Trusted Publishing policy names this
  repository and `release.yml`; no token is stored.
- The job publishes the `.vsix` attached to the release, built and checksummed in the
  build job, rather than packaging the extension again. `--skip-duplicate` makes a re-run
  of the job succeed if the version is already there.
- The `.vsix` stays attached to each release, for installing without the Marketplace and
  for checking it against `SHA256SUMS` and its attestation.

## Consequences

- The extension installs by name and updates itself. It still needs the `warum` program,
  which the Marketplace does not deliver; its description says so first.
- The extension's identifier changes from `achneoder.warum` to `codingoncatnip.warum`. A
  copy installed from an earlier `.vsix` is another extension to VS Code and has to be
  uninstalled.
- If the Marketplace fails, the GitHub release is out and only the Marketplace job has to
  be run again.
- Whoever can change `release.yml` on `main` can publish the extension. That holds for the
  release itself already.
- Open VSX, which VSCodium and other editors use, is not covered; it needs its own
  publisher and token.
