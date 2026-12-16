package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/harvest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

const (
	// maxHarvestComments bounds the comments quoted from one thread.
	maxHarvestComments = 6
	// maxHarvestLines bounds the lines quoted from one comment.
	maxHarvestLines = 20
	// maxHarvestBytes bounds the text quoted from one comment, so that a
	// quote stays far below a record's size limit.
	maxHarvestBytes = 4 << 10
	// excerptWidth bounds one comment in the listing.
	excerptWidth = 160
)

func runHarvest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum harvest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool("all", false, "list every answered discussion, also those started by a bot or on lines not found")
	reason := fs.String("m", "", "your summary of the reason, instead of quoting the discussion (one discussion only)")
	noCache := fs.Bool("no-cache", false, "do not read or write cached code host responses")
	scan := fs.Bool("scan", false, "list the discussions worth recording of the latest merged pull requests, optionally of those that changed the given paths")
	limit := fs.Int("limit", defaultScanLimit, fmt.Sprintf("with --scan, how many pull requests to read (at most %d)", maxScanLimit))
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum harvest [--all] <pull request>")
		_, _ = fmt.Fprintln(stderr, "       warum harvest <pull request> <discussion>... [-m <reason>]")
		_, _ = fmt.Fprintln(stderr, "       warum harvest --scan [--limit <n>] [<path>...]")
		_, _ = fmt.Fprintln(stderr, "\nLists review discussions of a pull request that a person started on")
		_, _ = fmt.Fprintln(stderr, "lines and someone else answered, with where those lines are now, also")
		_, _ = fmt.Fprintln(stderr, "when the pull request changed them in answer. Given discussion numbers,")
		_, _ = fmt.Fprintln(stderr, "records each as the reason for those lines, quoting it unless -m gives")
		_, _ = fmt.Fprintln(stderr, "your own words. --scan lists them for the pull requests merged last,")
		_, _ = fmt.Fprintln(stderr, "found in the history of HEAD.")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if *scan {
		switch {
		case *all || *reason != "":
			_, _ = fmt.Fprintln(stderr, "warum harvest: --scan lists; it takes neither --all nor -m")
			return 2
		case *limit < 1 || *limit > maxScanLimit:
			_, _ = fmt.Fprintf(stderr, "warum harvest: --limit is between 1 and %d\n", maxScanLimit)
			return 2
		}
		return runScan(ctx, positional, *limit, *noCache, stdout, stderr)
	}
	if len(positional) == 0 {
		fs.Usage()
		return 2
	}
	pr, err := parsePullNumber(positional[0])
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 2
	}
	var take []int
	for _, arg := range positional[1:] {
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 {
			_, _ = fmt.Fprintf(stderr, "warum harvest: %q is not a discussion number\n", render.Sanitize(arg))
			return 2
		}
		take = append(take, n)
	}
	if *reason != "" && len(take) != 1 {
		_, _ = fmt.Fprintln(stderr, "warum harvest: -m words the reason for exactly one discussion")
		return 2
	}

	g, err := openHere(ctx)
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 1
	}
	provider, notes := harvestProvider(ctx, g, *noCache)
	if provider == nil {
		_, _ = fmt.Fprintln(stderr, "warum harvest: needs the code host:", render.Sanitize(strings.Join(notes, " ")))
		return 1
	}
	p, err := provider.PullRequest(ctx, pr)
	if err != nil {
		printErr(stderr, fmt.Sprintf("warum harvest: #%d:", pr), err)
		return 1
	}
	comments, err := provider.ReviewComments(ctx, pr)
	if err != nil {
		printErr(stderr, fmt.Sprintf("warum harvest: review comments of #%d:", pr), err)
		return 1
	}
	store := &knowledge.Store{Root: g.Root, Git: g}
	src := harvest.Memo(store)
	fix := &harvest.Fix{Ends: []string{p.MergeCommit, p.Head}, Read: revisions(g, provider),
		Then: mergedOnto(ctx, g, provider, p, nil)}
	threads := harvest.Threads(comments)
	answered := harvest.Answered(threads)
	recorded := recordedDiscussions(store)

	if len(take) == 0 {
		cands := harvest.Candidates(ctx, threads, src, fix, *all)
		listCandidates(stdout, p, cands, *all, recorded)
		if more := len(answered) - len(cands); more > 0 {
			_, _ = fmt.Fprintf(stdout, "\n%d more answered discussion(s) started by a bot or on lines not found in the working tree: warum harvest %d --all\n", more, pr)
		}
		return 0
	}
	// Recording. The reason comes first: reading it may wait on a person,
	// and the lines are checked after that, against the snapshot the
	// anchor is made from.
	text, err := readReason(*reason, stdinReader)
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 2
	}
	byN := map[int]harvest.Candidate{}
	for _, c := range answered {
		byN[c.N] = c
	}
	// Every given discussion, as found with --all, must be on lines that
	// are here unchanged; nothing is written unless all are.
	type pending struct {
		c      harvest.Candidate
		anchor knowledge.Anchor
	}
	var todo []pending
	given := map[int]bool{}
	for _, n := range take {
		if given[n] {
			continue // named twice: recorded once
		}
		given[n] = true
		c, ok := byN[n]
		if !ok {
			_, _ = fmt.Fprintf(stderr, "warum harvest: %s has no answered discussion %d on lines of the new code\n", refOf(p), n)
			return 1
		}
		if id, ok := recorded[c.Root().URL]; ok {
			_, _ = fmt.Fprintf(stderr, "warum harvest: discussion %d is already recorded as %s\n", n, id)
			return 1
		}
		c = harvest.Locate(ctx, c, src, fix)
		if c.Location.State != knowledge.Current {
			_, _ = fmt.Fprintf(stderr, "warum harvest: the lines of discussion %d %s; record a reason with 'warum add' instead\n", n, stateText(c.Location.State))
			return 1
		}
		anchor, err := reviewedAnchor(ctx, store, c)
		if err != nil {
			printErr(stderr, fmt.Sprintf("warum harvest: discussion %d:", n), err)
			return 1
		}
		todo = append(todo, pending{c, anchor})
	}
	for _, t := range todo {
		body := text
		if strings.TrimSpace(body) == "" {
			body = quoteThread(t.c.Thread, refOf(p))
		}
		sources := []string{t.c.Root().URL}
		if p.URL != "" {
			sources = append(sources, p.URL)
		}
		if code := saveRecord(store, t.anchor, body, sources, stdout, stderr); code != 0 {
			return code
		}
	}
	return 0
}

// reviewedAnchor anchors the lines a candidate found Current, reading them
// once through store (which refuses links and files outside the
// repository) and checking that this read still shows the reviewed lines.
func reviewedAnchor(ctx context.Context, store *knowledge.Store, c harvest.Candidate) (knowledge.Anchor, error) {
	loc := c.Location
	lines, ok := store.Lines(loc.Path)
	if !ok {
		return knowledge.Anchor{}, unreadable(loc.Path)
	}
	a, err := anchorFrom(ctx, store, loc.Path, lines, loc.Start, loc.End)
	if err != nil {
		return knowledge.Anchor{}, err
	}
	// The lines read as in the review, or are the same tokens wrapped
	// differently (a formatter), as Trace accepts.
	if a.Fingerprint != c.Reviewed.Fingerprint &&
		history.Normalize(strings.Join(lines[loc.Start-1:loc.End], "")) != history.Normalize(strings.Join(c.ReviewedLines, "")) {
		return knowledge.Anchor{}, fmt.Errorf("%s:%s no longer reads as in the review; record a reason with 'warum add' instead", loc.Path, lineSpan(loc.Start, loc.End))
	}
	return a, nil
}

// refOf is how the host writes a pull request's number.
func refOf(p *forge.PullRequest) string {
	if p.Ref != "" {
		return render.Sanitize(p.Ref)
	}
	return fmt.Sprintf("#%d", p.Number)
}

// parsePullNumber accepts 412, #412 and GitLab's !412.
func parsePullNumber(s string) (int, error) {
	if s != "" && (s[0] == '#' || s[0] == '!') {
		s = s[1:]
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%q is not a pull request number", s)
	}
	return n, nil
}

func stateText(s knowledge.State) string {
	if s == knowledge.Changed {
		return "were edited since the review"
	}
	return "cannot be found in the working tree"
}

func listCandidates(w io.Writer, p *forge.PullRequest, cands []harvest.Candidate, all bool, recorded map[string]string) {
	title := render.Sanitize(p.Title)
	if len(cands) == 0 {
		what := "answered discussions on code that landed"
		if all {
			what = "answered discussions"
		}
		_, _ = fmt.Fprintf(w, "%s %q has no %s.\n", refOf(p), title, what)
		return
	}
	_, _ = fmt.Fprintf(w, "Review discussions of %s %q:\n", refOf(p), title)
	takeable := 0
	for _, c := range cands {
		if printCandidate(w, c, recorded[c.Root().URL]) {
			takeable++
		}
	}
	if takeable > 0 {
		_, _ = fmt.Fprintf(w, "\nRecord one as the lines' reason: warum harvest %d <number>\n", p.Number)
		_, _ = fmt.Fprintln(w, "It quotes the discussion; add -m to word the reason yourself.")
	}
}

// printCandidate shows one discussion and where its lines are now, and
// tells whether it can be recorded: its lines are here unchanged, and it
// is not recorded yet (as recordedAs).
func printCandidate(w io.Writer, c harvest.Candidate, recordedAs string) bool {
	where := "(not found in the working tree)"
	if c.Location.State != knowledge.Lost {
		where = fmt.Sprintf("%s:%s", render.Sanitize(c.Location.Path), lineSpan(c.Location.Start, c.Location.End))
		if c.Location.State == knowledge.Changed {
			where += "  (edited since the review)"
		}
	}
	if recordedAs != "" {
		where += "  (already recorded as " + recordedAs + ")"
	}
	takeable := c.Location.State == knowledge.Current && recordedAs == ""
	var flags []string
	switch {
	case c.Followed:
		flags = append(flags, "the pull request changed these lines after the review; shown as it left them")
	case c.Outdated:
		flags = append(flags, "the pull request changed these lines afterwards")
	}
	if c.Root().AuthorIsBot {
		flags = append(flags, "started by a bot")
	}
	_, _ = fmt.Fprintf(w, "\n  [%d] %s\n", c.N, where)
	if len(flags) > 0 {
		_, _ = fmt.Fprintf(w, "      (%s)\n", strings.Join(flags, "; "))
	}
	for i, cm := range c.Comments {
		if i == maxHarvestComments {
			_, _ = fmt.Fprintf(w, "      … %d more\n", len(c.Comments)-i)
			break
		}
		_, _ = fmt.Fprintf(w, "      %s: %s\n", render.Sanitize(cm.Author), excerptLine(cm.Body, excerptWidth))
	}
	_, _ = fmt.Fprintf(w, "      %s\n", render.Sanitize(c.Root().URL))
	return takeable
}

// recordedDiscussions maps the sources of the records here to the id of a
// record that names them, so that a discussion is not recorded twice.
// Records that cannot be read are left out: they name nothing for sure.
func recordedDiscussions(store *knowledge.Store) map[string]string {
	recs, _, _ := store.Load()
	out := map[string]string{}
	for _, r := range recs {
		for _, src := range r.Sources {
			if _, ok := out[src]; !ok {
				out[src] = r.ID
			}
		}
	}
	return out
}

// excerptLine shortens a comment to one line.
func excerptLine(body string, width int) string {
	s := strings.Join(strings.Fields(render.Sanitize(body)), " ")
	if r := []rune(s); len(r) > width {
		s = string(r[:width-1]) + "…"
	}
	return s
}

// quoteThread quotes a discussion as a record body: its first comments
// and, if the limit would cut it off, the answer that made it a candidate.
func quoteThread(t harvest.Thread, ref string) string {
	keep := make([]int, 0, maxHarvestComments)
	for i := range t.Comments {
		if i < maxHarvestComments {
			keep = append(keep, i)
		}
	}
	if ans := harvest.Answer(t); ans >= maxHarvestComments {
		keep[len(keep)-1] = ans
	}
	var b strings.Builder
	prev := -1
	for k, i := range keep {
		if k > 0 {
			b.WriteString(">\n")
		}
		if i != prev+1 {
			b.WriteString("> …\n>\n")
		}
		prev = i
		c := t.Comments[i]
		lines := strings.Split(clipBytes(strings.TrimSpace(render.SanitizeText(c.Body)), maxHarvestBytes), "\n")
		if len(lines) > maxHarvestLines {
			lines = append(lines[:maxHarvestLines], "…")
		}
		lines[0] = render.Sanitize(c.Author) + ": " + lines[0]
		for _, l := range lines {
			b.WriteString(strings.TrimRight("> "+l, " "))
			b.WriteString("\n")
		}
	}
	if prev < len(t.Comments)-1 {
		b.WriteString(">\n> …\n")
	}
	fmt.Fprintf(&b, "\nQuoted from the review of %s.", ref)
	return b.String()
}

// clipBytes shortens s to at most n bytes, on a character boundary, marking
// the cut with "…".
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// openHere opens the repository of the working directory.
func openHere(ctx context.Context) (*history.Git, error) {
	g, err := history.Open(ctx, ".")
	if err != nil {
		return nil, errors.New("run it inside a git repository")
	}
	return g, nil
}

// harvestProvider connects to the code host; tests replace it.
var harvestProvider = newProvider

// revisions reads files as they were in a commit: from this clone, else
// from the code host if it can (a squash merge leaves a pull request's
// commits out of the clone). Each file is read once.
func revisions(g *history.Git, p forge.Provider) harvest.Revisions {
	type key struct{ commit, path string }
	seen := map[key][]string{}
	return func(ctx context.Context, commit, path string) ([]string, bool) {
		if !knowledge.ValidPath(path) {
			return nil, false
		}
		k := key{commit, path}
		if lines, ok := seen[k]; ok {
			return lines, lines != nil
		}
		seen[k] = nil
		data, err := g.ReadFile(ctx, commit, path, maxRevisionSize)
		if err != nil && !errors.Is(err, history.ErrTooLarge) {
			if fr, ok := p.(forge.FileReader); ok {
				data, err = fr.FileAt(ctx, commit, path)
			}
		}
		if err != nil || len(data) > maxRevisionSize {
			return nil, false
		}
		lines := knowledge.SplitLines(string(data))
		seen[k] = lines
		return lines, true
	}
}

// mergedOnto is where the lines of pull request p went on to if it was
// merged into an integration branch whose commits are not in the history
// of HEAD (a squashed one): the merge commit of the pull request that
// merged the branch, by if known, else the one the host lists for p's
// merge commit that is in that history. Nil if p's merge commit is in it,
// where its history decides, or no such pull request is found. The scan
// and harvest of one pull request follow the lines alike through it, so
// that what the scan offers is recorded.
func mergedOnto(ctx context.Context, g *history.Git, provider forge.Provider, p, by *forge.PullRequest) []string {
	head := g.Head(ctx)
	if !history.IsSHA(p.MergeCommit) || head == "" {
		return nil
	}
	if in, err := g.IsAncestor(ctx, p.MergeCommit, head); err == nil && in {
		return nil
	}
	if by != nil {
		return []string{by.MergeCommit}
	}
	prs, err := provider.PullRequestsForCommit(ctx, p.MergeCommit)
	if err != nil {
		return nil
	}
	for _, q := range prs {
		// Only a merge into HEAD counts: p itself, whose merge commit is
		// not in it, and open pull requests (their merge commit is a test
		// merge) are left out by that.
		if !history.IsSHA(q.MergeCommit) {
			continue
		}
		if in, err := g.IsAncestor(ctx, q.MergeCommit, head); err == nil && in {
			return []string{q.MergeCommit}
		}
	}
	return nil
}

// maxRevisionSize bounds the files compared to follow reviewed lines.
const maxRevisionSize = forge.MaxFileSize
