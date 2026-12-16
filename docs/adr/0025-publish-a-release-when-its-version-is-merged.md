# 0025. Publish a release when its version is merged

Status: accepted · Date: 2026-12-16 · Supersedes the release trigger of
[ADR 0018](0018-release-binaries-with-provenance.md)

## Context

Under ADR 0018 a release is published by pushing a tag `vX.Y.Z`, after a pull request
that sets the version in the changelog and the VS Code extension. That takes two steps
from someone with a git client and push access: merging the release pull request, then
tagging its merge commit. The second step cannot be done from a phone or the GitHub web
interface without creating the release there first, which would publish it before the
workflow built and attested it. It was also once done before the pull request was
merged; the workflow refused, but only because the changelog did not match yet.

The release pull request already states the decision: it names the version and its
notes, is reviewed and passes the same checks as any other change. The tag adds no
information beyond the commit it points to.

## Decision

- Merging a version into `main` publishes it. On every push to `main`, the `Release`
  workflow compares the version of the VS Code extension before and after the push. If
  the push changed it and no tag `vX.Y.Z` exists for it, the workflow tests, builds and
  attests the release as before, then creates the tag on the pushed commit and publishes
  the release. Otherwise it does nothing.
- Only the push that changes the version releases it. Runs are not grouped, because
  GitHub replaces a waiting run in a group with a later one, which would hand the
  release to a later commit or skip it. A release run that failed or never ran is
  re-run; a later push does not pick it up.
- A version without a tag that is older than the newest release tag stops the workflow
  with an error instead of publishing.
- The build tags the commit in its own clone before building, because Go writes the
  version from a tag on the commit into the binary. A rebuild from the release tag
  therefore gives the same bytes as before.
- Only the publishing job, which runs no project code, may create the tag and the
  release. It creates the tag after the tests passed and the archives were attested. An
  existing tag on another commit stops it; a tag on the same commit is one an earlier
  attempt created, so re-running the failed job continues.
- Pushing a tag no longer publishes anything.

## Consequences

- A release is one step: merging the release pull request. It can be done anywhere a
  pull request can be merged.
- Merging a release pull request is publishing. A pull request that changes the
  extension's version is a release pull request and is merged only when the release is
  wanted.
- Every push to `main` runs a short job that compares the version with the tags; the
  build runs only for a new version.
- Provenance now names the branch `main` and the merge commit as the source of a
  release, not the tag. `gh attestation verify` still checks that the workflow of this
  repository built each asset.
