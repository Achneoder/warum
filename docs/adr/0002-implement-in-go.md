# 0002. Implement in Go

Status: accepted · Date: 2026-12-11

## Context

`warum` must ship as one globally installable binary that starts instantly. It runs on
editor hover, in git hooks and per agent tool call, so startup time matters. Candidates:

- **TypeScript**, compiled to a binary with Bun or Deno. Most familiar to many potential
  contributors. But binaries are large (tens of MB, embedded runtime), startup is slower,
  and the result is less conventional to package as a CLI.
- **Rust**: best performance and first-class tree-sitter bindings. Slower iteration,
  and a steep learning curve for contributors coming from TypeScript.
- **Go**: small static binaries, fast startup, trivial cross-compilation, readable for
  developers from TypeScript and other C-family languages, mature tooling for CLIs, LSP
  and MCP.

## Decision

Implement `warum` in Go. Build and release with GoReleaser for Linux, macOS and Windows.
Keep the default build free of cgo.

## Consequences

- Simple distribution: single binary, Homebrew/Scoop/`go install`.
- Tree-sitter, needed for symbol anchors (stage 6), requires cgo in Go. This is an open
  risk, see concept §8. Stages 1–5 do not depend on it.
