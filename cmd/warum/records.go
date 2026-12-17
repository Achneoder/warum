package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
	"github.com/Achneoder/warum/internal/story"
	"github.com/Achneoder/warum/internal/trace"
)

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ", ") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func runAdd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reason := fs.String("m", "", "the reason, in Markdown (required; '-' reads it from standard input)")
	var sources stringList
	fs.Var(&sources, "source", "a link to where the reason comes from (repeatable)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum add <path>:<line>[-<end>] -m <reason> [--source <url>]...")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) != 1 {
		fs.Usage()
		return 2
	}
	text, err := readReason(*reason, stdinReader)
	if err != nil {
		printErr(stderr, "warum add:", err)
		return 2
	}
	if strings.TrimSpace(text) == "" {
		_, _ = fmt.Fprintln(stderr, "warum add: a reason is required (-m)")
		return 2
	}
	return record(ctx, positional[0], text, sources, stdout, stderr)
}

// usageError is an error in what the user asked for (exit code 2), as
// opposed to one in what was found (exit code 1).
type usageError struct{ error }

func exitCode(err error) int {
	var u usageError
	if errors.As(err, &u) {
		return 2
	}
	return 1
}

// errNoHistory is returned by confirmation for lines the history says
// nothing about yet.
var errNoHistory = errors.New("the lines have no history yet; commit them first, or use 'warum add'")

func runConfirm(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum confirm", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reason := fs.String("m", "", "your summary of the reason (default: quote the origin commit's message)")
	offline := fs.Bool("offline", false, "use git history only; do not contact the code host")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum confirm <path>:<line>[-<end>] [-m <reason>]")
		_, _ = fmt.Fprintln(stderr, "\nRecords what the history says about the lines: the origin commit,")
		_, _ = fmt.Fprintln(stderr, "its pull request and the issues it resolves, as a confirmed reason.")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) != 1 {
		fs.Usage()
		return 2
	}
	path, start, end, err := parseRange(positional[0])
	if err != nil {
		printErr(stderr, "warum confirm:", err)
		return 2
	}
	text, err := readReason(*reason, stdinReader)
	if err != nil {
		printErr(stderr, "warum confirm:", err)
		return 2
	}
	text, sources, notes, err := confirmation(ctx, path, start, end, text, *offline)
	for _, n := range notes {
		_, _ = fmt.Fprintln(stderr, n)
	}
	if err != nil {
		printErr(stderr, "warum confirm:", err)
		return exitCode(err)
	}
	return record(ctx, positional[0], text, sources, stdout, stderr)
}

// confirmation works out what confirm records for lines start..end of
// path: the reason given, or else the origin commit's message quoted, and
// the sources the history names. notes say what a person should know.
func confirmation(ctx context.Context, path string, start, end int, reason string, offline bool) (text string, sources, notes []string, err error) {
	g, rel, err := locate(ctx, path)
	if err != nil {
		return "", nil, nil, err
	}
	if !g.InHead(ctx, rel) {
		return "", nil, nil, errNoHistory
	}
	// Own words can stand for lines without history; a quote cannot.
	own := strings.TrimSpace(reason) != ""
	line, others, uncommitted, err := originLine(ctx, path, start, end, own)
	if err != nil {
		return "", nil, nil, err
	}
	if len(uncommitted) > 0 {
		notes = append(notes, fmt.Sprintf("Line %s has uncommitted changes, so only the history of the other lines is among the sources.", joinInts(uncommitted)))
	}
	st, sess, err := explain(ctx, path, line, options{offline: offline, maxDepth: trace.DefaultMaxDepth})
	if err != nil {
		return "", nil, nil, err
	}
	if st.Origin == nil {
		return "", nil, nil, errNoHistory
	}
	switch {
	case start == end:
	case own:
		notes = append(notes, fmt.Sprintf("Taking the sources from the oldest origin among the lines, from line %d, and the later ones.", line))
	default:
		notes = append(notes, fmt.Sprintf("Quoting the oldest origin among the lines, from line %d.", line))
	}
	text = reason
	if strings.TrimSpace(text) == "" {
		if st.Incomplete {
			return "", nil, notes, errors.New("the history ends before the line's origin (shallow clone or too many cosmetic commits), so the quoted commit may be the wrong one; fetch more history, or give the reason with -m")
		}
		text = quoteCommit(st)
	}
	sources = sourcesOf(st, sess)
	for _, sha := range others {
		sources = append(sources, commitSource(sess, sha))
	}
	return text, sources, notes, nil
}

// originLine picks the line of start..end whose origin is oldest: in a
// block, that is where its logic was introduced; later origins are edits.
// Lines too short to say anything ("}") are not considered. It also returns
// the other origins found, newest first, to be kept as sources. Lines with
// uncommitted changes are refused: their reason is not in the history.
// With skip, they are left out instead and returned, unless no line is
// committed.
func originLine(ctx context.Context, path string, start, end int, skip bool) (int, []string, []int, error) {
	if start == end {
		return start, nil, nil, nil
	}
	if end-start >= knowledge.MaxAnchorLines {
		return 0, nil, nil, fmt.Errorf("anchor at most %d lines; link to an ADR for larger reasons", knowledge.MaxAnchorLines)
	}
	g, rel, err := locate(ctx, path)
	if err != nil {
		return 0, nil, nil, err
	}
	// One blame for the whole range; the walk past cosmetic commits then
	// starts from it, sharing what it reads between lines.
	blamed, err := g.BlameRange(ctx, rel, start, end, trace.BlameOptionsFor(g, ""))
	if err != nil {
		return 0, nil, nil, err
	}
	var uncommitted []int
	first := 0 // the first committed line
	for i, b := range blamed {
		switch {
		case !b.Uncommitted():
			if first == 0 {
				first = start + i
			}
		case !skip:
			return 0, nil, nil, fmt.Errorf("line %d has uncommitted changes, so its history does not explain it; commit it first, or give the reason in your own words", start+i)
		default:
			uncommitted = append(uncommitted, start+i)
		}
	}
	if first == 0 {
		return 0, nil, nil, errNoHistory
	}
	type found struct {
		line int
		when time.Time
		sha  string
	}
	var origins []found
	seen := map[string]bool{}
	memo := &trace.Memo{}
	for i := range blamed {
		if blamed[i].Uncommitted() || len(history.Normalize(blamed[i].Content)) < 4 {
			continue
		}
		tr, err := trace.Run(ctx, g, rel, start+i, trace.Options{First: &blamed[i], Memo: memo})
		if err != nil {
			return 0, nil, nil, err
		}
		if seen[tr.Commit.SHA] {
			continue
		}
		seen[tr.Commit.SHA] = true
		origins = append(origins, found{start + i, tr.Commit.AuthorTime, tr.Commit.SHA})
	}
	if len(origins) == 0 {
		return first, nil, uncommitted, nil
	}
	sort.SliceStable(origins, func(i, j int) bool { return origins[i].when.Before(origins[j].when) })
	var others []string
	for i := len(origins) - 1; i > 0; i-- {
		others = append(others, origins[i].sha)
	}
	return origins[0].line, others, uncommitted, nil
}

// joinInts lists line numbers as "3, 5 and 8".
func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	if len(s) == 1 {
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// record anchors a new record to target, saves it and shows it.
func record(ctx context.Context, target, reason string, sources []string, stdout, stderr io.Writer) int {
	path, start, end, err := parseRange(target)
	if err != nil {
		printErr(stderr, "warum:", err)
		return 2
	}
	r, file, err := newRecord(ctx, path, start, end, nil, reason, sources)
	if err != nil {
		printErr(stderr, "warum:", err)
		return exitCode(err)
	}
	showRecord(stdout, r, file)
	return 0
}

// saveRecord saves a confirmed record of an anchor in store and shows it.
func saveRecord(store *knowledge.Store, anchor knowledge.Anchor, reason string, sources []string, stdout, stderr io.Writer) int {
	r := confirmedRecord(anchor, reason, sources)
	file, err := store.Save(r)
	if err != nil {
		printErr(stderr, "warum:", err)
		return 1
	}
	showRecord(stdout, r, file)
	return 0
}

func confirmedRecord(anchor knowledge.Anchor, reason string, sources []string) *knowledge.Record {
	return &knowledge.Record{
		ID:        knowledge.NewID(),
		Status:    knowledge.StatusConfirmed,
		Confirmed: time.Now().UTC(),
		Anchors:   []knowledge.Anchor{anchor},
		Sources:   sources,
		Body:      reason,
	}
}

func showRecord(w io.Writer, r *knowledge.Record, file string) {
	_, _ = fmt.Fprintln(w, render.Sanitize(fmt.Sprintf("Recorded %s for %s:%s. Commit it so everyone sees it.", file, r.Anchors[0].Path, lineSpan(r.Anchors[0].Start, r.Anchors[0].End))))
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprint(w, render.SanitizeText(string(knowledge.Format(r))))
}

// newRecord anchors a confirmed record to lines start..end of path and
// saves it. If expect is set, the file must still have those lines, as the
// person saw them when they asked; otherwise nothing is saved.
func newRecord(ctx context.Context, path string, start, end int, expect []string, reason string, sources []string) (*knowledge.Record, string, error) {
	g, rel, err := locate(ctx, path)
	if err != nil {
		return nil, "", err
	}
	store := &knowledge.Store{Root: g.Root, Git: g}
	lines, ok := store.Lines(rel)
	if !ok {
		return nil, "", usageError{unreadable(rel)}
	}
	if expect != nil && !slices.Equal(lines, expect) {
		return nil, "", errFileChanged
	}
	anchor, err := anchorFrom(ctx, store, rel, lines, start, end)
	if err != nil {
		return nil, "", usageError{err}
	}
	// A cancelled git command reads as a dirty file, and the file may have
	// been saved while git ran: check both before anything is written.
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if now, ok := store.Lines(rel); !ok || !slices.Equal(now, lines) {
		return nil, "", errFileChanged
	}
	r := confirmedRecord(anchor, reason, sources)
	file, err := store.Save(r)
	if err != nil {
		return nil, "", err
	}
	return r, file, nil
}

// errFileChanged is returned when a file changed between asking for a
// record and making it.
var errFileChanged = errors.New("the file changed meanwhile; look at the lines again and ask again")

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the records as JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum list [<path prefix>]")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) > 1 {
		fs.Usage()
		return 2
	}
	dir := "."
	if len(positional) == 1 {
		dir = positional[0]
	}
	g, prefix, err := locateDir(ctx, dir)
	if err != nil {
		printErr(stderr, "warum list:", err)
		return 1
	}
	store := &knowledge.Store{Root: g.Root, Git: g}
	records, invalid, err := store.Load()
	if err != nil {
		printErr(stderr, "warum list:", err)
		return 1
	}
	var rows []listRow
	for _, m := range knowledge.ResolveAll(ctx, records, store) {
		p := m.Location.Path
		if m.Location.State == knowledge.Lost {
			p = m.Anchor.Path
		}
		if prefix != "" && p != prefix && !strings.HasPrefix(p, prefix+"/") {
			continue
		}
		row := listRow{ID: m.Record.ID, State: m.Location.State, Path: p, Start: m.Location.Start, End: m.Location.End, Reason: firstLine(m.Record.Body)}
		if m.Location.State == knowledge.Lost {
			row.Start, row.End = m.Anchor.Start, m.Anchor.End
		}
		rows = append(rows, row)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if rows == nil {
			rows = []listRow{}
		}
		_ = enc.Encode(rows)
	} else {
		for _, r := range rows {
			_, _ = fmt.Fprintln(stdout, render.Sanitize(fmt.Sprintf("%s  %-8s %s:%s  %s", r.ID, r.State, r.Path, lineSpan(r.Start, r.End), truncate(r.Reason, 72))))
		}
		if len(rows) == 0 {
			_, _ = fmt.Fprintln(stdout, "No records yet. Add one with 'warum add' or 'warum confirm'.")
		}
	}
	for _, inv := range invalid {
		_, _ = fmt.Fprintln(stderr, render.Sanitize(fmt.Sprintf("warum list: ignored %s: %v", inv.File, inv.Err)))
	}
	return 0
}

type listRow struct {
	ID     string          `json:"id"`
	State  knowledge.State `json:"state"`
	Path   string          `json:"path"`
	Start  int             `json:"start"`
	End    int             `json:"end"`
	Reason string          `json:"reason"`
}

// newAnchor anchors to lines start..end of rel as they are in the working
// tree.
func newAnchor(ctx context.Context, store *knowledge.Store, rel string, start, end int) (knowledge.Anchor, error) {
	lines, ok := store.Lines(rel)
	if !ok {
		return knowledge.Anchor{}, unreadable(rel)
	}
	return anchorFrom(ctx, store, rel, lines, start, end)
}

func unreadable(rel string) error {
	return fmt.Errorf("cannot read %s (records anchor to regular files inside the repository)", rel)
}

// anchorFrom anchors lines start..end of rel as lines, read from store,
// show them.
func anchorFrom(ctx context.Context, store *knowledge.Store, rel string, lines []string, start, end int) (knowledge.Anchor, error) {
	switch {
	case end > len(lines):
		return knowledge.Anchor{}, fmt.Errorf("%s has only %d lines", rel, len(lines))
	case end-start >= knowledge.MaxAnchorLines:
		return knowledge.Anchor{}, fmt.Errorf("anchor at most %d lines; link to an ADR for larger reasons", knowledge.MaxAnchorLines)
	}
	a := knowledge.Anchor{Path: rel, Start: start, End: end, Fingerprint: knowledge.Fingerprint(lines[start-1 : end])}
	if store.Git.IsCleanTracked(ctx, rel) {
		a.Commit = store.Git.Head(ctx)
	}
	return a, nil
}

// sourcesOf lists where the story's information came from, as links where
// the code host is known.
func sourcesOf(st *story.Story, sess *session) []string {
	out := []string{commitSource(sess, st.Origin.Commit)}
	if st.BranchCommit != nil {
		out = append(out, commitSource(sess, st.BranchCommit.Commit))
	}
	if st.PullRequest != nil && st.PullRequest.URL != "" {
		out = append(out, st.PullRequest.URL)
	}
	if st.IntegratedBy != nil && st.IntegratedBy.URL != "" {
		out = append(out, st.IntegratedBy.URL)
	}
	for _, is := range st.Issues {
		if is.Closes && is.URL != "" {
			out = append(out, is.URL)
		}
	}
	return out
}

func commitSource(sess *session, sha string) string {
	if sess.provider != nil {
		return sess.provider.CommitURL(sha)
	}
	return "commit " + sha
}

// maxQuoteLines bounds the commit message quoted by confirm.
const maxQuoteLines = 20

// quoteCommit is the default reason for confirm: the origin commit's
// message, quoted and attributed rather than paraphrased; for a line from
// an integration branch, that of the commit that added it there.
func quoteCommit(st *story.Story) string {
	sha, subject, body, author := st.Origin.Commit, st.Origin.Subject, st.Origin.Body, st.Origin.Author
	if b := st.BranchCommit; b != nil {
		sha, subject, body, author = b.Commit, b.Subject, b.Body, b.Author
	}
	msg := subject
	if body := history.StripTrailers(body); body != "" {
		msg += "\n\n" + body
	}
	lines := strings.Split(msg, "\n")
	shortened := len(lines) > maxQuoteLines
	if shortened {
		lines = lines[:maxQuoteLines]
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(strings.TrimRight("> "+l, " "))
		b.WriteString("\n")
	}
	if shortened {
		b.WriteString("> …\n")
	}
	if author == "" {
		fmt.Fprintf(&b, "\nQuoted from commit %s.", sha[:10])
	} else {
		fmt.Fprintf(&b, "\nQuoted from commit %s by %s.", sha[:10], author)
	}
	return b.String()
}

// stdinReader is standard input, set in main; nil in tests unless set.
var stdinReader io.Reader

func readReason(flagValue string, stdin io.Reader) (string, error) {
	if flagValue != "-" {
		return flagValue, nil
	}
	if stdin == nil {
		return "", errors.New("no standard input")
	}
	b, err := io.ReadAll(io.LimitReader(stdin, maxReasonBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxReasonBytes {
		return "", fmt.Errorf("the reason is longer than %d KiB; link to a document instead", maxReasonBytes>>10)
	}
	return string(b), nil
}

// maxReasonBytes bounds a reason read from standard input.
const maxReasonBytes = 64 << 10

// parseRange splits "<path>:<line>" or "<path>:<start>-<end>".
func parseRange(s string) (string, int, int, error) {
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return "", 0, 0, fmt.Errorf("expected <path>:<line> or <path>:<start>-<end>, got %q", s)
	}
	startStr, endStr, isRange := strings.Cut(s[i+1:], "-")
	start, err1 := strconv.Atoi(startStr)
	end, err2 := start, error(nil)
	if isRange {
		end, err2 = strconv.Atoi(endStr)
	}
	if err1 != nil || err2 != nil || start < 1 || end < start {
		return "", 0, 0, fmt.Errorf("expected a line or a range like 12-15 after ':' in %q", s)
	}
	return s[:i], start, end, nil
}

func usageExit(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	return 2
}

func lineSpan(start, end int) string {
	if start == end {
		return strconv.Itoa(start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), ">#")); l != "" {
			return l
		}
	}
	return ""
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
