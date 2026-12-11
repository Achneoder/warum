# 0003. Name the tool `warum`

Status: accepted · Date: 2026-12-11

## Context

`why` is the natural name but is too generic: it collides with shell aliases, existing
tools and package names. The name is typed constantly, so it should be short, ASCII-only
and free of conflicts.

## Decision

Name the tool and command `warum`, German for "why". At the time of the decision there
was no notable project or common command with that name.

## Consequences

- Five letters, no special characters, easy to type.
- Non-German speakers need one sentence of explanation. The README provides it.
- Users who want `why` can alias it themselves.
