# 0028. Tell the commit that added the line to the integration branch

Status: accepted · Date: 2026-12-17

## Context

When an integration branch is squashed into the main line, the commit in the history is
the squash of everything the branch brought. Its message lists the messages of all the
branch's commits, often hundreds of lines. The story showed the start of it, which is
rarely about the line asked about. To find the inner pull request
([ADR 0023](0023-follow-integration-pull-requests-to-the-inner-ones.md)), warum already
finds the commit on the branch that added the line: mostly the squash of that pull
request, whose message is about it alone.

ADR 0023 also gives up when the line reads the same as another line of the file, as a
plain call or a closing statement often does: a pull request that added the other copy
could be taken for this one's. The copies mostly differ in the lines around them.

A merge commit shows, compared with its first parent, every line its other side brought.
When a feature branch takes in the integration branch to stay current, such a merge
seems to add lines that other pull requests wrote, and the code host lists it as the
feature branch's. ADR 0023 took that pull request for the one that added the line.

## Decision

- If the inner pull request is found, the story tells the commit that added the line to
  the integration branch: its message, author and date, after the origin commit, and in
  the JSON output as `branch_commit`. A merge commit is not told: its message only names
  the pull request, whose description is shown anyway.
- For a line from an integration branch, the text output leaves out the squash's message
  and says so; `--full` shows it. `warum confirm` quotes the commit on the branch and
  lists it among the sources.
- A line that reads like others in the file is told apart by its neighbours: the closest
  lines before and after it that are not blank. If no other copy has the same
  neighbours, a commit counts as adding the line only if it adds a copy with them, judged
  by the lines in the same hunk of its change. A removed copy still counts, whatever its
  neighbours, since it may have been this line before they changed.
- A merge commit that adds the line counts only if a pull request named in its message was
  merged with it: a merge of a pull request into the integration branch. Any other merge
  passed the line on, and the look goes on to older commits.

## Consequences

- The story of a line from an integration branch shows the message written for the
  change that added it rather than the start of a list of everything.
- A line that came to a feature branch through a merge of the integration branch is no
  longer taken for that feature's.
- A line from an integration branch that reads like others is attributed when its
  neighbours differ. If its neighbours changed after it was added, its commit is not
  recognized and an older commit adding a copy with those neighbours could be taken
  instead; this is rare, as such a commit would have added the same line with the same
  neighbours.
- The commit on the branch is the squash of the inner pull request, which may itself list
  several commits. Finding the commit inside the pull request that wrote the line costs
  a request per commit and is left open.
