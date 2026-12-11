# 0001. Record architecture decisions

Status: accepted · Date: 2026-12-11

## Context

`warum` exists because reasons behind code get lost. A project about preserving rationale
must preserve its own. Contributors (including AI agents without memory between sessions)
need to see why the project looks the way it does.

## Decision

Significant decisions are recorded as ADRs in `docs/adr/`, numbered, in the format
Context / Decision / Consequences. ADRs are immutable once accepted. A changed decision
gets a new ADR that supersedes the old one.

Once `warum` can store rationale, the project uses it on itself and links code to these ADRs.

## Consequences

- A small writing cost for each significant decision.
- The project becomes its own first test case.
