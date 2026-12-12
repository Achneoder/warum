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
	all := fs.Bool("all", false, "list every answered discussion, not only answered questions on code that landed")
	reason := fs.String("m", "", "your summary of the reason, instead of quoting the discussion (one discussion only)")
	noCache := fs.Bool("no-cache", false, "do not read or write cached code host responses")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum harvest [--all] <pull request>")
		_, _ = fmt.Fprintln(stderr, "       warum harvest <pull request> <discussion>... [-m <reason>]")
		_, _ = fmt.Fprintln(stderr, "\nLists review discussions of a pull request in which a question about")
		_, _ = fmt.Fprintln(stderr, "lines was answered. Given discussion numbers, records each as the")
		_, _ = fmt.Fprintln(stderr, "reason for those lines, quoting it unless -m gives your own words.")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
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
	answered := harvest.Answered(harvest.Threads(comments))

	if len(take) == 0 {
		var cands []harvest.Candidate
		for _, c := range answered {
			if *all || c.Wanted() {
				cands = append(cands, harvest.Locate(ctx, c, src))
			}
		}
		listCandidates(stdout, p, cands, *all)
		if more := len(answered) - len(cands); more > 0 {
			_, _ = fmt.Fprintf(stdout, "\n%d more answered discussion(s) started by a bot, asking nothing, or about lines changed later: warum harvest %d --all\n", more, pr)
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
	for _, n := range take {
		c, ok := byN[n]
		if !ok {
			_, _ = fmt.Fprintf(stderr, "warum harvest: %s has no answered discussion %d on lines of the new code\n", refOf(p), n)
			return 1
		}
		c = harvest.Locate(ctx, c, src)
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

func listCandidates(w io.Writer, p *forge.PullRequest, cands []harvest.Candidate, all bool) {
	title := render.Sanitize(p.Title)
	if len(cands) == 0 {
		what := "answered questions about code that landed"
		if all {
			what = "answered discussions"
		}
		_, _ = fmt.Fprintf(w, "%s %q has no %s.\n", refOf(p), title, what)
		return
	}
	_, _ = fmt.Fprintf(w, "Review discussions of %s %q:\n", refOf(p), title)
	takeable := 0
	for _, c := range cands {
		where := "(not found in the working tree)"
		if c.Location.State != knowledge.Lost {
			where = fmt.Sprintf("%s:%s", render.Sanitize(c.Location.Path), lineSpan(c.Location.Start, c.Location.End))
			if c.Location.State == knowledge.Changed {
				where += "  (edited since the review)"
			} else {
				takeable++
			}
		}
		var flags []string
		if c.Outdated {
			flags = append(flags, "the pull request changed these lines afterwards")
		}
		switch {
		case c.Root().AuthorIsBot:
			flags = append(flags, "started by a bot")
		case !c.Asks:
			flags = append(flags, "no question")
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
	}
	if takeable > 0 {
		_, _ = fmt.Fprintf(w, "\nRecord one as the lines' reason: warum harvest %d <number>\n", p.Number)
		_, _ = fmt.Fprintln(w, "It quotes the discussion; add -m to word the reason yourself.")
	}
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
