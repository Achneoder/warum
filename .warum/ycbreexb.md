---
id: ycbreexb
status: confirmed
confirmed: 2026-12-11
anchors:
  - path: internal/forge/github.go
    lines: 61-63
    fingerprint: d9cf33e23c86a156
    commit: f04aaa51c4d7d2853385299d33acbea0170f26bf
sources:
  - docs/adr/0007-send-credentials-only-to-their-host.md
---

Only github.com remotes get a GitHub provider. The host comes from the repository's origin remote, which an untrusted repository controls; without this check, a remote such as github.com.evil.example would receive the user's GitHub token.
