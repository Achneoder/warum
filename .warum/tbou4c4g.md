---
id: tbou4c4g
status: confirmed
confirmed: 2026-12-12
anchors:
  - path: internal/knowledge/record.go
    lines: 52-64
    fingerprint: 4c2e629e48a0781f
    commit: d5ccb9080b2fa1a9bc5430ec67efca0e02d90c22
sources:
  - docs/adr/0008-record-format-and-anchoring.md
---

Anchor paths come from .warum files, which anyone who can commit to the repository (or publish a repository someone clones) can write. Rejecting absolute, parent-relative and drive-letter paths keeps warum from reading files outside the repository.
