// Package guard finds recorded reasons whose code a change edits or removes
// (see docs/adr/0010-guard-anchored-code-in-changes.md).
package guard

import (
	"context"
	"fmt"
	"strings"

	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

// Target is the state a change leads to.
type Target struct {
	// Rev is a commit SHA, history.Index for the staging area, or "" for
	// the working tree.
	Rev string
	// Root is the repository root, used for the working tree.
	Root string
}

// Effect is what a change does to anchored lines.
type Effect string

const (
	// Edited means some of the lines were changed.
	Edited Effect = "edited"
	// Removed means the lines are gone.
	Removed Effect = "removed"
)

// Finding is a record whose code a change edits or removes.
type Finding struct {
	Record *knowledge.Record
	// Before is where the anchored lines were at the base.
	Before knowledge.Location
	Effect Effect
	// After is where the lines are after the change, if they are still
	// there in edited form.
	After knowledge.Location
	// Acknowledged is true if the change also updates or deletes the
	// record, i.e. someone looked at the reason.
	Acknowledged bool
}

// Result of a check.
type Result struct {
	Base     string
	Findings []Finding
	// Invalid record files at the base, reported but not trusted.
	Invalid []knowledge.Invalid
	// Unresolved counts anchors that could not be found at the base
	// already, so the change cannot affect them knowingly.
	Unresolved int
}

// Open returns the findings that are not acknowledged.
func (r *Result) Open() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if !f.Acknowledged {
			out = append(out, f)
		}
	}
	return out
}

// Check compares the records at base, a commit SHA, with the change from
// base to target. Records added by the change are not checked: they
// describe the code after it.
func Check(ctx context.Context, g *history.Git, base string, target Target) (*Result, error) {
	if !history.IsSHA(base) {
		return nil, fmt.Errorf("invalid base %q", base)
	}
	records, invalid, err := knowledge.LoadAt(ctx, g, base)
	if err != nil {
		return nil, err
	}
	res := &Result{Base: base, Invalid: invalid}
	if len(records) == 0 {
		return res, nil
	}

	var diffs []history.FileDiff
	switch target.Rev {
	case "":
		diffs, err = g.DiffToWorktree(ctx, base)
	case history.Index:
		diffs, err = g.DiffToIndex(ctx, base)
	default:
		diffs, err = g.Diff(ctx, base, target.Rev)
	}
	if err != nil {
		return nil, err
	}
	touched := map[string]bool{}
	for _, d := range diffs {
		if d.OldPath != "" {
			touched[d.OldPath] = true
		}
	}

	before := &knowledge.RevSource{Git: g, Rev: base}
	after := &fixedChanges{diffs: diffs}
	if target.Rev == "" {
		after.lines = (&knowledge.Store{Root: target.Root, Git: g}).Lines
	} else {
		after.lines = (&knowledge.RevSource{Git: g, Rev: target.Rev}).Lines
	}

	for _, r := range records {
		for _, a := range r.Anchors {
			was := knowledge.Resolve(ctx, a, before)
			if was.State == knowledge.Lost {
				res.Unresolved++
				continue
			}
			lines, ok := before.Lines(was.Path)
			if !ok || was.End > len(lines) {
				res.Unresolved++
				continue
			}
			if !overlaps(diffs, was) {
				continue // moved or renamed at most
			}
			// Follow the lines as they are at the base, edited since the
			// record or not: only this change matters here.
			n := was.End - was.Start + 1
			at := knowledge.Anchor{
				Path: was.Path, Start: was.Start, End: was.End,
				Fingerprint: knowledge.Fingerprint(lines[was.Start-1 : was.End]),
				Commit:      base,
			}
			now := knowledge.Resolve(ctx, at, after)
			if now.State == knowledge.Current {
				// Found again, reformatted or moved. Unless it was found as
				// another copy that was there before: then one went away.
				nowLines, _ := after.Lines(now.Path)
				if knowledge.Count(nowLines, n, at.Fingerprint) >= knowledge.Count(lines, n, at.Fingerprint) {
					continue
				}
				now = knowledge.Location{State: knowledge.Lost}
			}
			f := Finding{Record: r, Before: was, After: now, Effect: Edited,
				Acknowledged: touched[knowledge.File(r.ID)]}
			if now.State == knowledge.Lost {
				f.Effect = Removed
			}
			res.Findings = append(res.Findings, f)
		}
	}
	return res, nil
}

// overlaps reports whether the diff deletes, replaces or inserts lines
// within loc.
func overlaps(diffs []history.FileDiff, loc knowledge.Location) bool {
	for _, d := range diffs {
		if d.OldPath != loc.Path {
			continue
		}
		if d.NewPath == "" {
			return true // file deleted
		}
		for _, h := range d.Hunks {
			if h.OldLines == 0 {
				// inserted after line OldStart: inside if between two
				// anchored lines
				if h.OldStart >= loc.Start && h.OldStart < loc.End {
					return true
				}
				continue
			}
			if h.OldStart <= loc.End && h.OldStart+h.OldLines-1 >= loc.Start {
				return true
			}
		}
	}
	return false
}

// fixedChanges is a Source for the target of a change: the diff from the
// base is known, whatever commit is asked for.
type fixedChanges struct {
	lines func(string) ([]string, bool)
	diffs []history.FileDiff
}

func (s *fixedChanges) Lines(p string) ([]string, bool) { return s.lines(p) }

func (s *fixedChanges) Changes(context.Context, string) ([]history.FileDiff, error) {
	return s.diffs, nil
}

// Summary is the first line of a record's reason, for listings.
func Summary(r *knowledge.Record) string {
	for _, l := range strings.Split(r.Body, "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(l, "#>*- ")); l != "" {
			return l
		}
	}
	return ""
}
