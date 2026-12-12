# 0013. No built-in LLM condensing

Status: accepted · Date: 2026-12-12

## Context

The concept's stage 6 lists "optional LLM condensing": summarising a long pull request,
review discussion and issues into a short reason. It would make `warum <path>:<line>`
shorter to read and `warum confirm` quicker to word.

Since then, `warum mcp` (ADR 0009) gives AI agents the same sources. An agent asked
"why is this line here?" already condenses them, with the user's model, credentials and
data policy, and can suggest `warum add -m` with its summary for a person to confirm.

## Decision

`warum` does not call a language model itself. Condensing happens in the agent that
uses `warum mcp`, or in a person's head.

## Consequences

- No API keys, model choice, cost or data leaving the machine to configure in `warum`.
- What `warum` prints is always quoted, never generated, so the certainty rule (§6:
  never present a guess as fact) holds by construction.
- People without an AI agent read the full sources. `--full` and the excerpts stay as
  they are.
