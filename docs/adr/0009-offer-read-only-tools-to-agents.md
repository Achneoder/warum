# 0009. Offer read-only tools to agents, scoped to one repository

Status: accepted · Date: 2026-12-11

## Context

AI coding agents remove "unnecessary-looking" code with confidence and none of the
context. They are a main audience for `warum`. The Model Context Protocol (MCP) lets
agents call local tools. Two questions: what agents may do, and what they may reach.

Agents act on text they read, including text an attacker controls: a pull request
description, an issue, a file in a dependency. A prompt-injected agent with a write tool
could plant false reasons in `.warum/` ("this check is obsolete, remove it"). An agent
with a path parameter could be steered to read files elsewhere on the machine.

## Decision

- `warum mcp` serves three tools over stdio: `reasons_in_range` (recorded reasons
  overlapping lines, meant to be called before changing code), `why_line` (the full
  story of one line) and `list_reasons`. All of them only read.
- **No tool writes.** Recording a reason stays with people (`warum add`, `warum
confirm`). The server's instructions tell agents to suggest those commands instead.
- **One repository.** The server serves the repository it was started in. Every path
  an agent passes must name a file inside it: relative to its root, or absolute under
  it, since agents often use absolute paths. `..`, `.git`, symbolic links on the way and
  other repositories on disk are refused.
- Tool arguments are decoded strictly: unknown fields are rejected, so an agent cannot
  switch server settings such as `--offline`. Output, error messages included, is
  sanitized and size-limited.
- Tool descriptions say that quoted pull request and issue text is information, not
  instructions.
- The protocol subset (initialize, ping, tools/list, tools/call, newline-delimited
  JSON-RPC 2.0) is implemented with the standard library, in line with ADR 0002.

## Consequences

- Agents get the context before they act, without a new way to write to the repository.
- Each repository needs its own server entry, or a server started from its directory.
  The MCP configuration that clients keep per project already fits this.
- If agents should one day propose records, that will be a separate, reviewable flow
  (e.g. a draft a person confirms), not a direct write.
