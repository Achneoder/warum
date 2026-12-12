# 0019. Link tracker items by pattern

Status: accepted · Date: 2026-12-13

## Context

Many teams keep their work items outside the code host: in Jira, ClickUp, Linear or
YouTrack. Commits and pull requests name them by key (`PAY-12`, `CU-86c1abc`), and that
item is often where the reason for a change is written down. `warum` followed only the
code host's own issues, so these keys were plain text in the story.

Each tracker has its own API, its own credentials and often its own instance per team.
Fetching items would mean a token per tracker and per instance, sent to hosts that the
repository or the user names. A link is enough to follow the reason.

Keys are not recognisable without help: `PAY-12` is a Jira key in one team and a part
number in the next, and the base URL differs per instance.

## Decision

- A team names its trackers in `.warum/links`, committed next to the records, one link
  per line: a regular expression and an `https` URL in which `{id}` stands for the
  reference (the expression's group if it has one, else the whole match). A person can
  add their own with `git config warum.link`, in any scope.
- `warum` lists the references the links recognise in the origin commit and its pull
  request as **Tickets**, with their URLs, in the text and JSON output and for agents.
  Nothing is fetched, so this also works offline and needs no credentials.
- Since a repository's own files and configuration may name links, they are held to
  what cannot lead elsewhere than the link's author meant:
  - The URL must be `https://host/…`, without user information, and `{id}` must come
    after the host: text in a commit never chooses where a link leads.
  - A reference is linked only if it, and the part put into the URL, is a plain key
    (letters, digits, `_`, `.`, `-`, starting with a letter or digit, at most 64
    characters).
  - Expressions are RE2 (no catastrophic backtracking), at most 200 characters, may not
    match empty text and have at most one group; a group that did not take part in a
    match links nothing. At most 20 links from all sources together (the person's
    first), and 10 references, read from at most 1000 matches per link.
  - `.warum/links` is read like a record: only as a regular file inside the
    repository, without following symbolic links, at most 64 KiB. Lines that are not
    links are named in a note and skipped.

## Consequences

- Teams that track work outside the code host see where a change was asked for, with
  one committed file and no tokens.
- Only the key and the link are shown, not the item's title or state. Fetching them
  would need tracker credentials, which `warum` does not want to hold.
- A wrong pattern can link text that is not a key. The links file is reviewed like code,
  and the output says the tickets were recognised by the team's tracker links.
