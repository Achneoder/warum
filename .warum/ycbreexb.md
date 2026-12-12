---
id: ycbreexb
status: confirmed
confirmed: 2026-12-12
anchors:
  - path: internal/forge/github.go
    lines: 61-63
    fingerprint: dc0bc10deeb58f4f
    commit: d4b822bdc98d83eee45d474b1a789295bbfbeea3
sources:
  - docs/adr/0007-send-credentials-only-to-their-host.md
---

Only github.com remotes get a GitHub provider. The host comes from the repository's origin remote, which an untrusted repository controls; without this check, a remote such as github.com.evil.example would receive the user's GitHub token.
