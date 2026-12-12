# warum: Concept

Status: draft · Last updated: 2026-12-12 · Stages 1–5 implemented, stage 6 in part; v0.1.0

## 1. Problem

Reading unfamiliar code, you regularly hit lines that feel wrong: an odd null check, a
missing cache, a retry with a magic number. Usually there was a reason. Sometimes there
wasn't. You can't tell which, so you either leave it (and the codebase accretes cruft) or
remove it (and sometimes reintroduce a bug someone already fixed). This is
[Chesterton's fence](https://en.wikipedia.org/wiki/Wikipedia:Chesterton%27s_fence).

The reason often _does_ exist, spread across:

- pull request descriptions and review threads ("why not just X?" / "because …")
- issues and incident tickets
- commit message bodies
- tests that defend an invariant
- ADRs, wikis, chat

Existing tools cover parts of this. ADR tools record decisions but don't attach them to
code. Code-coupled documentation tools attach prose but need discipline to fill. AI
assistants reconstruct reasons on demand but store nothing and warn no one. None of them
connects reasons to code durably **and** warns before a fence is removed.

AI coding agents make this more urgent. They delete "unnecessary-looking" code with
confidence and none of the context.

## 2. Goals

1. **Answer "why?" for a given line or symbol**, fast, from what already exists.
2. **Keep confirmed answers with the code**, shared by everyone working on the repository.
3. **Survive change.** A reason stays attached to its code through edits, moves and
   renames, and is flagged when it may be outdated.
4. **Warn before a fence is torn down**, in the terminal, the editor, CI and for agents.
5. **Zero setup.** Useful in any Git repository the moment it is installed.

## 3. Non-goals

- **Not a documentation platform or wiki.** Reasons are short and anchored to code. Long
  form belongs in ADRs, which `warum` links to.
- **No hosted service, no mandatory server, no account.**
- **No documenting everything.** Most code needs no rationale. `warum` targets the small
  share of surprising code: workarounds, invariants, deliberate deviations, rejected
  alternatives.
- **No invented reasons.** Optional AI summarisation may condense sources. It never
  presents a guess as fact (see §6, certainty).

## 4. How knowledge flows in

No one should write documentation for every line. Knowledge enters at moments where it
already exists or is being produced:

| Moment           | What happens                                                                                                                                                        |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Someone asks** | `warum` digs up an answer. One command confirms it, and it's stored. The same "why" never has to be excavated twice. Knowledge grows exactly where questions arise. |
| **Code review**  | A "why?" question answered in review is offered as a rationale for the lines discussed. (Later stage, via forge integration.)                                       |
| **Bug fix**      | A commit that fixes an issue is a fence by definition. `warum` can suggest recording it as an invariant. (Later stage, via hook.)                                   |
| **Explicit**     | `warum add` for when you know something future readers need.                                                                                                        |

## 5. Architecture

### 5.1 Shape

A single binary, `warum`, with three faces over one core:

```text
          ┌──────────┐  ┌──────────────┐  ┌──────────────┐
          │   CLI    │  │ MCP server   │  │ LSP server   │
          │ (humans) │  │ (AI agents)  │  │ (editors)    │
          └────┬─────┘  └──────┬───────┘  └──────┬───────┘
               └───────────────┼─────────────────┘
                        ┌──────┴──────┐
                        │    core     │
                        └──────┬──────┘
     ┌───────────────┬─────────┼──────────────┬────────────────┐
┌────┴─────┐  ┌──────┴──────┐  ┌┴───────────┐  ┌┴─────────────┐
│ history  │  │ forge       │  │ knowledge  │  │ cache        │
│ (git CLI)│  │ (GitHub, …) │  │ (.warum/)  │  │ (~/.cache)   │
└──────────┘  └─────────────┘  └────────────┘  └──────────────┘
```

- **history**: wraps the `git` CLI (see [ADR 0005](adr/0005-use-the-git-cli.md)).
- **forge**: maps commits to pull requests, review comments and issues. GitHub,
  GitLab (ADR 0014), Gitea and Forgejo (ADR 0015) and Bitbucket Cloud (ADR 0016), behind
  one interface. Auth reuses what is already there (`gh auth token`, `GITHUB_TOKEN`,
  `glab`, `GITLAB_TOKEN`, `BITBUCKET_TOKEN`). Without a token or network, `warum` degrades to
  git-only answers instead of failing.
- **knowledge**: reads and writes confirmed rationale in `.warum/`
  ([ADR 0004](adr/0004-store-knowledge-as-files-in-the-repository.md)).
- **cache**: per-user, derived only, safe to delete. Immutable facts (commit → PR) are
  cached forever.

### 5.2 Stage 1: archaeology (no stored knowledge needed)

`warum <path>:<line>` (later also `<path>#<symbol>`):

1. **Blame with intent.** Run `git blame --porcelain -w -C -C -C` for the line, honouring
   `.git-blame-ignore-revs` when present.
2. **Walk past noise.** If the blamed commit only reformatted, re-indented or moved the
   line, find the line's previous version in that commit's diff and blame it in the
   parent. Repeat until a commit that changed the line's _meaning_, or a depth limit.
   This is the step people rarely do by hand
   ([ADR 0006](adr/0006-walk-past-cosmetic-commits-by-explicit-hops.md)).
3. **Commit → pull request.** Use the forge API (commit → associated PRs), falling back
   to parsing merge and squash subjects (`Merge pull request #123`, `… (#123)`).
4. **Pull request → discussion.** Collect the PR description, review comments on or near
   the line (by `path` and `original_line`) and linked issues (closing keywords, references).
5. **Present.** A short chronological story of the line plus the most relevant excerpts,
   each with its source link. `--json` for machines.

Exit criterion for stage 1: on real repositories, `warum` answers a meaningful share of
"feels wrong" lines faster than doing the archaeology by hand. If it doesn't, the idea
needs rethinking before anything else is built.

### 5.3 Knowledge model

One file per rationale in `.warum/`, Markdown with YAML front matter. Humans can read it
in a pull request, and it merges without conflicts:

```markdown
---
id: 01JF3K7Q2M
status: confirmed # confirmed | derived | stale
anchors:
  - path: src/billing/invoice.ts
    symbol: InvoiceService.finalize # when resolvable
    fingerprint: 9c1e… # hash of normalised snippet + context
    lines: 140-145 # hint only
sources:
  - https://github.com/acme/shop/pull/412
  - https://github.com/acme/shop/issues/398
confirmed: 2026-12-11
---

Totals are rounded per line item, not per invoice, because the tax authority's reference
implementation does so. Rounding once at the end produced 1-cent mismatches that failed
audits (#398).
```

Records are written and read as described in
[ADR 0008](adr/0008-record-format-and-anchoring.md). Whether an anchor is current, changed
or lost is computed on every run, not stored.

### 5.4 Anchoring (stage 2+, the hard part)

Line numbers alone break on the first edit. An anchor therefore combines several signals,
resolved in order of robustness:

1. **Symbol path** (e.g. `InvoiceService.finalize`), via a syntax parser. Survives moves
   within a file and most edits.
2. **Content fingerprint** of the normalised snippet and its surroundings. Survives moves
   across files.
3. **Line hint, followed through history**: `git log -L` style tracking.
4. **Optional marker comment** (`// warum: 01JF3K7Q2M`) for spots that must never be lost.

Resolution reports a confidence. When the anchored code has changed substantially, or a
source issue has been closed as fixed upstream, the rationale is marked **stale** instead
of silently lying. Stale rationale is an opportunity: "this workaround exists for a bug
that has since been fixed. Remove it?"

## 6. Certainty

Every answer carries its provenance:

- **found**: quoted from a source (PR, issue, commit), linked.
- **derived**: condensed or inferred (e.g. by an optional LLM). Always labelled.
- **confirmed**: a human agreed. Only confirmed rationale is stored in `.warum/` and
  only confirmed rationale triggers warnings.
- **stale**: was confirmed, anchor or source has since changed.

If `warum` ever presents a guess as fact, teams will learn to ignore it, and then it is
worthless. This rule beats every convenience feature.

## 7. Roadmap

| Stage              | Scope                                                                                             | Done when                                                 |
| ------------------ | ------------------------------------------------------------------------------------------------- | --------------------------------------------------------- |
| **1. Archaeology** | CLI `warum <path>:<line>`, blame walk, GitHub PR/issue lookup, cache, `--json`                    | Exit criterion in §5.2 holds on real repos                |
| **2. Remember**    | `.warum/` format, `warum confirm` / `add` / `list`, first anchoring (fingerprint + line tracking) | Confirmed rationale survives typical refactors in tests   |
| **3. Agents**      | MCP server: `why(path, line)`, `check(diff)`                                                      | An agent consults `warum` before deleting anchored code   |
| **4. Guard**       | `warum check` for diffs; git hook and one-line CI step                                            | Removing anchored code without acknowledgement is flagged |
| **5. Editor**      | LSP: hover rationale, diagnostics on stale rationale                                              | Hover works in at least VS Code and Neovim                |
| **6. Breadth**     | Review-thread capture, more forges, symbol anchors via syntax parsing (LLM condensing: ADR 0013)  | —                                                         |

## 8. Open questions

- **Symbol extraction across languages.** Tree-sitter is the obvious choice but needs cgo
  in Go. Options: wasm-compiled grammars on a pure-Go runtime, cgo builds per platform,
  or a smaller set of hand-picked languages first.
- **Stale detection thresholds.** How much change before rationale is considered stale?
- ~~**Review capture UX.** Bot comment, forge app, or local command over the PR?~~ A
  local command: [ADR 0012](adr/0012-harvest-reasons-from-review-discussions.md).
- **Squash-merge histories** lose intermediate commits. How far do PR-level answers go?
- **Monorepos and submodules.** One `.warum/` per repository, or per package?
