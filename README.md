# warum

> _warum_ (German): **why**

`warum` answers the question every codebase leaves open: **why does this code look the way it does?**

`git blame` tells you _who_ changed a line and _when_. The reason usually exists somewhere: a
review thread, an issue, an incident, a commit body. But it is scattered, and it is not
attached to the code. So teams (and AI agents) keep tearing down fences whose purpose
nobody remembers, and old bugs come back.

```console
$ warum src/billing/invoice.ts:142
```

`warum` digs through history for you. It skips formatting commits and follows moved code,
then goes from commit to pull request to review discussion to linked issue. The result is
a short story of that line. Reasons worth keeping can be confirmed and are stored **in the
repository**, so every colleague and every agent sees the same answer next time.

## Status

**Concept phase.** No code yet. Start with:

- [Concept](docs/concept.md): problem, goals, non-goals, architecture, roadmap
- [Architecture decisions](docs/adr/)

## Principles

- **One binary, zero setup.** Install once and it works in any Git repository right away,
  even one with no stored knowledge.
- **Knowledge travels with the code.** Confirmed reasons live as plain files in the
  repository: reviewable, versioned, identical for everyone.
- **Harvest, don't demand.** Reasons are collected where they already exist, and when
  someone asks. Nobody documents on stock.
- **Honest about certainty.** A reason derived automatically is labelled as such. Only a
  human confirms.

## License

[MIT](LICENSE)
