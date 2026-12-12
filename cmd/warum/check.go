package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/guard"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

func runCheck(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	staged := fs.Bool("staged", false, "check the staged changes only (for a pre-commit hook)")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage: warum check [--staged] [<base>]

Reports recorded reasons whose code a change edits or removes, unless the
change also updates or deletes the record. Without <base>, checks the
uncommitted changes (or only the staged ones); with <base>, checks the
commits since HEAD left <base>, e.g. 'warum check origin/main' in CI.
Exits with 1 if a reason needs a look.

`)
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) > 1 || len(positional) == 1 && *staged {
		fs.Usage()
		return 2
	}
	g, _, err := locateDir(ctx, ".")
	if err != nil {
		printErr(stderr, "warum check:", err)
		return 2
	}
	head := g.Head(ctx)
	if head == "" {
		return 0 // no commits, so no records to break
	}
	base, target := head, guard.Target{Root: g.Root}
	switch {
	case len(positional) == 1:
		rev, err := g.ResolveCommit(ctx, positional[0])
		if err != nil {
			printErr(stderr, "warum check:", err)
			return 2
		}
		if base, err = g.MergeBase(ctx, rev, head); err != nil {
			printErr(stderr, "warum check:", err)
			return 2
		}
		target.Rev = head
	case *staged:
		target.Rev = history.Index
	}
	res, err := guard.Check(ctx, g, base, target)
	if err != nil {
		printErr(stderr, "warum check:", err)
		return 2
	}
	for _, inv := range res.Invalid {
		_, _ = fmt.Fprintln(stderr, render.Sanitize(fmt.Sprintf("warum check: ignored %s: %v", inv.File, inv.Err)))
	}
	if res.Unresolved > 0 {
		_, _ = fmt.Fprintf(stderr, "warum check: %d anchored range(s) could not be found before this change; 'warum list' shows them\n", res.Unresolved)
	}
	if *asJSON {
		writeCheckJSON(stdout, res)
	} else {
		writeCheckText(stdout, res)
	}
	if len(res.Open()) > 0 {
		return 1
	}
	return 0
}

func writeCheckText(w io.Writer, res *guard.Result) {
	open := res.Open()
	if len(res.Findings) == 0 {
		_, _ = fmt.Fprintln(w, "warum check: no recorded reasons affected")
		return
	}
	if len(open) > 0 {
		_, _ = fmt.Fprintln(w, "warum check: this change edits or removes code that has a recorded reason.")
	} else {
		_, _ = fmt.Fprintln(w, "warum check: recorded reasons affected, all updated in this change.")
	}
	_, _ = fmt.Fprintln(w)
	for _, f := range res.Findings {
		line := fmt.Sprintf("  %s  %-7s %s:%s", f.Record.ID, f.Effect, f.Before.Path, lineSpan(f.Before.Start, f.Before.End))
		if f.Acknowledged {
			line += "  (record updated)"
		}
		_, _ = fmt.Fprintln(w, render.Sanitize(line))
		_, _ = fmt.Fprintln(w, render.Sanitize("            "+truncate(guard.Summary(f.Record), 80)))
	}
	if len(open) == 0 {
		return
	}
	id := "<id>"
	if len(open) == 1 {
		id = open[0].Record.ID
	}
	_, _ = fmt.Fprint(w, render.SanitizeText(fmt.Sprintf(`
Read the reason in %s. Then, in the same change:
  - if it still holds:  warum keep %s   (anchors it to the code as it is now)
  - if it no longer holds: delete %s
Reviewers then see the reason next to the code.
`, knowledge.File(id), id, knowledge.File(id))))
}

type checkJSON struct {
	Base     string        `json:"base"`
	Findings []findingJSON `json:"findings"`
	Invalid  []invalidJSON `json:"invalid"`
	Missing  int           `json:"unresolved"`
}

type findingJSON struct {
	ID           string `json:"id"`
	File         string `json:"file"`
	Effect       string `json:"effect"`
	Path         string `json:"path"`
	Start        int    `json:"start"`
	End          int    `json:"end"`
	Reason       string `json:"reason"`
	Acknowledged bool   `json:"acknowledged"`
}

type invalidJSON struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

func writeCheckJSON(w io.Writer, res *guard.Result) {
	out := checkJSON{Base: res.Base, Findings: []findingJSON{}, Invalid: []invalidJSON{}, Missing: res.Unresolved}
	for _, f := range res.Findings {
		out.Findings = append(out.Findings, findingJSON{
			ID: f.Record.ID, File: knowledge.File(f.Record.ID), Effect: string(f.Effect),
			Path: f.Before.Path, Start: f.Before.Start, End: f.Before.End,
			Reason: f.Record.Body, Acknowledged: f.Acknowledged,
		})
	}
	for _, inv := range res.Invalid {
		out.Invalid = append(out.Invalid, invalidJSON{File: inv.File, Error: inv.Err.Error()})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

func runKeep(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum keep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reason := fs.String("m", "", "replace the reason ('-' reads it from standard input)")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage: warum keep <id> [<path>:<line>[-<end>]] [-m <reason>]

Confirms that a recorded reason still holds after its code changed and
anchors it to the code as it is now, or to the given lines.

`)
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) < 1 || len(positional) > 2 {
		fs.Usage()
		return 2
	}
	g, _, err := locateDir(ctx, ".")
	if err != nil {
		printErr(stderr, "warum keep:", err)
		return 1
	}
	store := &knowledge.Store{Root: g.Root, Git: g}
	records, _, err := store.Load()
	if err != nil {
		printErr(stderr, "warum keep:", err)
		return 1
	}
	var r *knowledge.Record
	for _, rec := range records {
		if rec.ID == positional[0] {
			r = rec
		}
	}
	if r == nil {
		_, _ = fmt.Fprintln(stderr, render.Sanitize(fmt.Sprintf("warum keep: no valid record %q in %s", positional[0], knowledge.Dir)))
		return 1
	}

	var anchors []knowledge.Anchor
	if len(positional) == 2 {
		a, err := anchorAt(ctx, g.Root, positional[1])
		if err != nil {
			printErr(stderr, "warum keep:", err)
			return 2
		}
		anchors = []knowledge.Anchor{a}
	} else {
		for _, a := range r.Anchors {
			loc := knowledge.Resolve(ctx, a, store)
			if loc.State == knowledge.Lost {
				_, _ = fmt.Fprintf(stderr, "warum keep: the lines of %s cannot be found any more; name them: warum keep %s <path>:<line>[-<end>]\n", r.ID, r.ID)
				return 1
			}
			na, err := newAnchor(ctx, store, loc.Path, loc.Start, loc.End)
			if err != nil {
				printErr(stderr, "warum keep:", err)
				return 1
			}
			anchors = append(anchors, na)
		}
	}
	if *reason != "" {
		text, err := readReason(*reason, stdinReader)
		if err != nil || strings.TrimSpace(text) == "" {
			_, _ = fmt.Fprintln(stderr, "warum keep: the reason must not be empty")
			return 2
		}
		r.Body = text
	}
	r.Anchors = anchors
	r.Confirmed = time.Now().UTC()
	file, err := store.Update(r)
	if err != nil {
		printErr(stderr, "warum keep:", err)
		return 1
	}
	var at []string
	for _, a := range anchors {
		at = append(at, a.Path+":"+lineSpan(a.Start, a.End))
	}
	_, _ = fmt.Fprintln(stdout, render.Sanitize(fmt.Sprintf("Kept %s for %s. Commit it with your change.", file, strings.Join(at, ", "))))
	return 0
}

// anchorAt anchors to a "<path>:<line>[-<end>]" given on the command line,
// which must be in the record's repository, rooted at root.
func anchorAt(ctx context.Context, root, target string) (knowledge.Anchor, error) {
	path, start, end, err := parseRange(target)
	if err != nil {
		return knowledge.Anchor{}, err
	}
	g, rel, err := locate(ctx, path)
	if err != nil {
		return knowledge.Anchor{}, err
	}
	if !sameDir(g.Root, root) {
		return knowledge.Anchor{}, fmt.Errorf("%s is not in this repository (%s)", path, root)
	}
	return newAnchor(ctx, &knowledge.Store{Root: g.Root, Git: g}, rel, start, end)
}

// printErr prints an error that may quote repository content (paths from
// records, git messages) without its control characters.
func printErr(w io.Writer, prefix string, err error) {
	_, _ = fmt.Fprintln(w, prefix, render.Sanitize(err.Error()))
}
