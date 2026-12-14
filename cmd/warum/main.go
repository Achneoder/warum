// Command warum explains why a line of code looks the way it does.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/Achneoder/warum/internal/cache"
	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
	"github.com/Achneoder/warum/internal/story"
	"github.com/Achneoder/warum/internal/trace"
	"github.com/Achneoder/warum/internal/tracker"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = ""

const usage = `warum explains why a line of code looks the way it does.

Usage:
  warum [flags] <path>:<line>
  warum add <path>:<line>[-<end>] -m <reason> [--source <url>]...
  warum confirm <path>:<line>[-<end>] [-m <reason>]
  warum harvest <pull request> [<discussion>...] [-m <reason>]
  warum list [<path prefix>]
  warum check [--staged] [<base>]
  warum keep <id> [<path>:<line>[-<end>]]
  warum mcp [--offline]
  warum lsp [--offline]

The first form shows the reasons recorded for the line, then follows the
line back past commits that only reformatted or moved it to the commit that
gave it its meaning, with that commit's pull request, the review discussion
about the line and linked issues.

'add' records a reason for lines in the repository's .warum directory,
'confirm' records what the history says about them, 'harvest' records
what a review discussion of a pull request answered about them, and 'list'
shows all records and whether their code is still there. 'check' reports
changes to code with a recorded reason, for hooks and CI, and 'keep'
re-anchors a reason that still holds after its code changed. 'mcp' serves
read-only tools to AI agents over the Model Context Protocol, and 'lsp'
shows the reasons in editors over the Language Server Protocol. Run
'warum <command> -h' for a command's flags.

Flags:
`

func main() {
	stdinReader = os.Stdin
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type options struct {
	json, full, offline, noCache, version bool
	rev                                   string
	maxDepth                              int
}

var commands = map[string]func(context.Context, []string, io.Writer, io.Writer) int{
	"add":     runAdd,
	"confirm": runConfirm,
	"list":    runList,
	"mcp":     runMCP,
	"lsp":     runLSP,
	"harvest": runHarvest,
	"check":   runCheck,
	"keep":    runKeep,
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if cmd, ok := commands[args[0]]; ok {
			return cmd(ctx, args[1:], stdout, stderr)
		}
	}
	var opt options
	fs := flag.NewFlagSet("warum", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&opt.json, "json", false, "print the answer as JSON")
	fs.BoolVar(&opt.full, "full", false, "print descriptions and comments completely instead of excerpts")
	fs.BoolVar(&opt.offline, "offline", false, "use git history only; do not contact the code host")
	fs.BoolVar(&opt.noCache, "no-cache", false, "do not read or write cached code host responses")
	fs.StringVar(&opt.rev, "rev", "", "ask about the file as of this revision instead of the working tree")
	fs.IntVar(&opt.maxDepth, "max-depth", trace.DefaultMaxDepth, "look past at most this many cosmetic commits")
	fs.BoolVar(&opt.version, "version", false, "print the version and exit")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}

	positional, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if opt.version {
		_, _ = fmt.Fprintln(stdout, "warum", buildVersion())
		return 0
	}
	if len(positional) != 1 {
		fs.Usage()
		return 2
	}
	path, line, err := parseTarget(positional[0])
	if err != nil {
		printErr(stderr, "warum:", err)
		return 2
	}

	st, _, err := explain(ctx, path, line, opt)
	if err != nil {
		printErr(stderr, "warum:", err)
		return 1
	}
	if opt.json {
		err = render.JSON(stdout, st)
	} else {
		err = render.Text(stdout, st, render.Options{Full: opt.full})
	}
	if err != nil {
		printErr(stderr, "warum:", err)
		return 1
	}
	return 0
}

// session is what explain learned about the repository on the way.
type session struct {
	git      *history.Git
	rel      string
	provider forge.Provider
}

func explain(ctx context.Context, path string, line int, opt options) (*story.Story, *session, error) {
	g, rel, err := locate(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	topt := trace.Options{MaxDepth: opt.maxDepth}
	if opt.rev != "" {
		if topt.Rev, err = g.ResolveCommit(ctx, opt.rev); err != nil {
			return nil, nil, err
		}
	}
	sess := &session{git: g, rel: rel}
	tr, err := trace.Run(ctx, g, rel, line, topt)
	if err != nil {
		// Without history (no commits yet, a broken clone) recorded
		// reasons still answer the question.
		if opt.rev != "" {
			return nil, nil, err
		}
		matches, recNotes := recordsAt(ctx, g, rel, line)
		if len(matches) == 0 {
			return nil, nil, err
		}
		st := &story.Story{Path: rel, Line: line}
		if lines, ok := (&knowledge.Store{Root: g.Root, Git: g}).Lines(rel); ok && line <= len(lines) {
			st.Content = lines[line-1]
		}
		st.AddRecorded(matches)
		st.Notes = append(st.Notes, recNotes...)
		st.Notes = append(st.Notes, "Could not read the history of this line: "+err.Error())
		return st, sess, nil
	}
	var notes []string
	if !opt.offline && !tr.Uncommitted {
		sess.provider, notes = newProvider(ctx, g, opt.noCache)
	}
	st := story.BuildWith(ctx, tr, sess.provider, story.Options{SameChange: g.SameChange,
		ReadFile: func(ctx context.Context, commit, path string) ([]byte, error) {
			return g.ReadFile(ctx, commit, path, maxRevisionSize)
		}})
	links, linkNotes := trackerLinks(ctx, g)
	st.AddTickets(links)
	notes = append(notes, linkNotes...)
	if opt.rev == "" {
		// Records describe the code as it is now; they say nothing about
		// an older revision.
		matches, recNotes := recordsAt(ctx, g, rel, line)
		st.AddRecorded(matches)
		notes = append(notes, recNotes...)
	}
	st.Notes = append(notes, st.Notes...)
	return st, sess, nil
}

// trackerLinks reads the team's tracker links (tracker.File) and the
// user's (git config warum.link). Links only point somewhere and are never
// fetched, so a repository's own configuration may name them.
func trackerLinks(ctx context.Context, g *history.Git) ([]tracker.Link, []string) {
	var notes []string
	lines, err := (&knowledge.Store{Root: g.Root, Git: g}).Links()
	if err != nil {
		notes = append(notes, fmt.Sprintf("Ignored %s: %v", tracker.File, err))
	}
	links, errs := tracker.ParseAll(lines)
	for _, e := range errs {
		notes = append(notes, fmt.Sprintf("Ignored %s %v", tracker.File, e))
	}
	own, errs := tracker.ParseAll(g.ConfigAll(ctx, "warum.link"))
	for _, e := range errs {
		notes = append(notes, fmt.Sprintf("Ignored git config warum.link (value %v)", strings.TrimPrefix(e.Error(), "line ")))
	}
	all := append(append([]tracker.Link(nil), own...), links...)
	if len(all) > tracker.MaxLinks {
		notes = append(notes, fmt.Sprintf("Using the first %d tracker links (git config warum.link first, then %s); %d more are ignored.",
			tracker.MaxLinks, tracker.File, len(all)-tracker.MaxLinks))
		all = all[:tracker.MaxLinks]
	}
	return all, notes
}

// recordsAt finds the confirmed reasons anchored to rel:line.
func recordsAt(ctx context.Context, g *history.Git, rel string, line int) ([]knowledge.Match, []string) {
	store := &knowledge.Store{Root: g.Root, Git: g}
	records, invalid, err := store.Load()
	var notes []string
	if err != nil {
		return nil, []string{"Could not read " + knowledge.Dir + ": " + err.Error()}
	}
	for _, inv := range invalid {
		notes = append(notes, fmt.Sprintf("Ignored %s: %v", inv.File, inv.Err))
	}
	return knowledge.At(knowledge.ResolveAll(ctx, records, store), rel, line), notes
}

// newProvider connects to the code host of the "origin" remote. When that
// is not possible it returns a nil provider and a note explaining why.
func newProvider(ctx context.Context, g *history.Git, noCache bool) (forge.Provider, []string) {
	url, err := g.RemoteURL(ctx, "origin")
	if err != nil {
		return nil, []string{"No 'origin' remote; showing git history only."}
	}
	repo, err := forge.ParseRemote(url)
	if err != nil {
		return nil, []string{"Could not recognise the 'origin' remote; showing git history only."}
	}
	var c forge.Cache
	if !noCache {
		if dc, err := cache.Default(); err == nil {
			c = dc
		}
	}
	ua := "warum/" + buildVersion()
	var p forge.Provider
	switch {
	case repo.Host == forge.GitHubHost:
		p, err = forge.NewGitHub(forge.GitHubConfig{Repo: repo, Token: forge.DiscoverGitHubToken(ctx), Cache: c, UserAgent: ua})
	case repo.Host == forge.GitLabHost || slices.Contains(namedHosts(ctx, "gitlab"), repo.Host):
		p, err = forge.NewGitLab(forge.GitLabConfig{Repo: repo, Token: forge.DiscoverGitLabToken(ctx, repo.Host), Cache: c, UserAgent: ua})
	case repo.Host == forge.BitbucketHost:
		email, token := forge.DiscoverBitbucketToken()
		p, err = forge.NewBitbucket(forge.BitbucketConfig{Repo: repo, Token: token, Email: email, Cache: c, UserAgent: ua})
	case slices.Contains(forge.GiteaHosts, repo.Host) || slices.Contains(namedHosts(ctx, "gitea"), repo.Host):
		p, err = forge.NewGitea(forge.GiteaConfig{Repo: repo, Token: forge.DiscoverGiteaToken(repo.Host), Cache: c, UserAgent: ua})
	case !forge.ValidHost(repo.Host):
		// Not a plain host name: name no command to copy with it.
		return nil, []string{"Code host not supported; showing git history only."}
	default:
		return nil, []string{fmt.Sprintf("Code host %s is not supported yet; showing git history only. If it runs GitLab, Gitea or Forgejo: git config --global --add warum.gitlab %s (or warum.gitea)", repo.Host, repo.Host)}
	}
	if err != nil {
		return nil, []string{"Cannot query the code host: " + err.Error()}
	}
	return p, nil
}

// namedHosts lists the self-hosted instances of a kind ("gitlab",
// "gitea") the user named in their global git configuration (warum.gitlab,
// warum.gitea). Only the user's own configuration counts: a repository's
// configuration travels with it and must not be able to send tokens
// anywhere (ADR 0007, ADR 0014).
func namedHosts(ctx context.Context, kind string) []string {
	out, err := exec.CommandContext(ctx, "git", "config", "--global", "--get-all", "warum."+kind).Output() //nolint:gosec // kind is a constant
	if err != nil {
		return nil
	}
	var hosts []string
	for _, h := range strings.Fields(string(out)) {
		if h = strings.ToLower(h); forge.ValidHost(h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// locate finds the repository containing path and returns path relative to
// its root, slash-separated. Paths outside the repository are rejected.
func locate(ctx context.Context, path string) (*history.Git, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	// With --rev the file's directory may no longer exist; open the
	// repository from the nearest directory that does and keep the rest.
	if len(abs) > maxPathLen {
		return nil, "", fmt.Errorf("path is longer than %d bytes", maxPathLen)
	}
	existing := filepath.Dir(abs)
	for {
		if fi, err := os.Stat(existing); err == nil && fi.IsDir() {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	missing, err := filepath.Rel(existing, filepath.Dir(abs))
	if err != nil {
		return nil, "", err
	}
	if resolved, err := filepath.EvalSymlinks(existing); err == nil {
		existing = resolved
	}
	dir := filepath.Join(existing, missing)
	g, err := history.Open(ctx, existing)
	if err != nil {
		return nil, "", err
	}
	root := g.Root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	// The repository was found from the file's own directory, so rel cannot
	// normally escape it; checking anyway is deliberate redundancy, because
	// everything after this trusts rel to name a file in the repository.
	rel, err := filepath.Rel(root, filepath.Join(dir, filepath.Base(abs)))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("%s is not inside the repository at %s", path, g.Root)
	}
	return g, filepath.ToSlash(rel), nil
}

// locateDir finds the repository containing dir (a directory or file) and
// returns dir relative to its root, slash-separated; "" for the root itself.
func locateDir(ctx context.Context, dir string) (*history.Git, string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	start := abs
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		start = filepath.Dir(abs)
	}
	g, err := history.Open(ctx, start)
	if err != nil {
		return nil, "", err
	}
	root := g.Root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(rel) && rel != "." {
		return nil, "", fmt.Errorf("%s is not inside the repository at %s", dir, g.Root)
	}
	if rel == "." {
		rel = ""
	}
	return g, filepath.ToSlash(rel), nil
}

// maxPathLen bounds the paths locate walks up from; no file system accepts
// longer ones.
const maxPathLen = 4096

// parseTarget splits "<path>:<line>".
func parseTarget(s string) (string, int, error) {
	i := strings.LastIndex(s, ":")
	if i <= 0 {
		return "", 0, fmt.Errorf("expected <path>:<line>, got %q", s)
	}
	line, err := strconv.Atoi(s[i+1:])
	if err != nil || line < 1 {
		return "", 0, fmt.Errorf("expected a line number of 1 or greater after ':' in %q", s)
	}
	return s[:i], line, nil
}

// parseInterspersed allows flags after positional arguments, as in
// "warum src/a.go:12 --json". After "--", everything is positional, as
// usual: "warum harvest --scan -- -a.go -b.go".
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if ended(fs, args[:len(args)-len(rest)]) {
			return append(positional, rest...), nil
		}
		if len(rest) == 0 {
			return positional, nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

// ended tells whether the arguments fs.Parse consumed end with the "--"
// that ends the flags, not with "--" as the value of a flag ("-m --"). It
// walks them as fs.Parse did, skipping the value of each flag that takes
// one, even a value that looks like a flag ("-m -m --").
func ended(fs *flag.FlagSet, consumed []string) bool {
	// fs.Parse stops right after the "--" that ends the flags, and before
	// the first positional argument: what it consumed are flags, their
	// values and that "--". A flag given as "-m=x" names no flag here.
	for i := 0; i < len(consumed); i++ {
		if consumed[i] == "--" {
			return true
		}
		if f := fs.Lookup(strings.TrimLeft(consumed[i], "-")); f != nil {
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
				i++ // its value
			}
		}
	}
	return false
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// printErr prints an error that may quote repository content (paths from
// records, git messages) without its control characters.
func printErr(w io.Writer, prefix string, err error) {
	_, _ = fmt.Fprintln(w, prefix, render.Sanitize(err.Error()))
}
