package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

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
	threads := harvest.Threads(comments)

	if len(take) == 0 {
		cands := harvest.Candidates(ctx, threads, store, *all)
		listCandidates(stdout, p, cands, *all)
		if !*all {
			if more := len(harvest.Candidates(ctx, threads, store, true)) - len(cands); more > 0 {
				_, _ = fmt.Fprintf(stdout, "\n%d more answered discussion(s) started by a bot, asking nothing, or about lines changed later: warum harvest %d --all\n", more, pr)
			}
		}
		return 0
	}
	// Recording: every given discussion, as found with --all, must be on
	// lines that are here unchanged.
	byN := map[int]harvest.Candidate{}
	for _, c := range harvest.Candidates(ctx, threads, store, true) {
		byN[c.N] = c
	}
	for _, n := range take {
		c, ok := byN[n]
		switch {
		case !ok:
			_, _ = fmt.Fprintf(stderr, "warum harvest: #%d has no answered discussion %d on lines of the new code\n", pr, n)
			return 1
		case c.Location.State != knowledge.Current:
			_, _ = fmt.Fprintf(stderr, "warum harvest: the lines of discussion %d %s; record a reason with 'warum add' instead\n", n, stateText(c.Location.State))
			return 1
		}
	}
	text, err := readReason(*reason, stdinReader)
	if err != nil {
		printErr(stderr, "warum harvest:", err)
		return 2
	}
	for _, n := range take {
		c := byN[n]
		body := text
		if strings.TrimSpace(body) == "" {
			body = quoteThread(c.Thread, pr)
		}
		target := fmt.Sprintf("%s:%s", c.Location.Path, lineSpan(c.Location.Start, c.Location.End))
		sources := []string{c.Root().URL}
		if p.URL != "" {
			sources = append(sources, p.URL)
		}
		if code := record(ctx, rootPath(g, target), body, sources, stdout, stderr); code != 0 {
			return code
		}
	}
	return 0
}

// parsePullNumber accepts 412 and #412.
func parsePullNumber(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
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
		_, _ = fmt.Fprintf(w, "#%d %q has no %s.\n", p.Number, title, what)
		return
	}
	_, _ = fmt.Fprintf(w, "Review discussions of #%d %q:\n", p.Number, title)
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

// quoteThread quotes a discussion as a record body.
func quoteThread(t harvest.Thread, pr int) string {
	var b strings.Builder
	for i, c := range t.Comments {
		if i == maxHarvestComments {
			b.WriteString(">\n> …\n")
			break
		}
		if i > 0 {
			b.WriteString(">\n")
		}
		lines := strings.Split(strings.TrimSpace(render.SanitizeText(c.Body)), "\n")
		if len(lines) > maxHarvestLines {
			lines = append(lines[:maxHarvestLines], "…")
		}
		lines[0] = render.Sanitize(c.Author) + ": " + lines[0]
		for _, l := range lines {
			b.WriteString(strings.TrimRight("> "+l, " "))
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "\nQuoted from the review of #%d.", pr)
	return b.String()
}

// openHere opens the repository of the working directory.
func openHere(ctx context.Context) (*history.Git, error) {
	g, err := history.Open(ctx, ".")
	if err != nil {
		return nil, errors.New("run it inside a git repository")
	}
	return g, nil
}

// rootPath turns a target relative to the repository root into one that
// record, which resolves paths from the working directory, finds.
func rootPath(g *history.Git, target string) string {
	return filepath.Join(g.Root, filepath.FromSlash(target))
}

// harvestProvider connects to the code host; tests replace it.
var harvestProvider = newProvider
