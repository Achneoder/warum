---
id: tbou4c4g
status: confirmed
confirmed: 2026-12-11
anchors:
  - path: internal/knowledge/record.go
    lines: 51-55
    fingerprint: ae0adcbf652adc18
    commit: f04aaa51c4d7d2853385299d33acbea0170f26bf
sources:
  - docs/adr/0008-record-format-and-anchoring.md
---

Anchor paths come from .warum files, which anyone who can commit to the repository (or publish a repository someone clones) can write. Rejecting absolute, parent-relative and drive-letter paths keeps warum from reading files outside the repository.
