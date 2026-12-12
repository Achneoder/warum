// Command warum explains why a line of code looks the way it does.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/Achneoder/warum/internal/cache"
	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/render"
	"github.com/Achneoder/warum/internal/story"
	"github.com/Achneoder/warum/internal/trace"
)

// version is set at build time (-ldflags "-X main.version=...").
var version = ""

const usage = `warum explains why a line of code looks the way it does.

Usage:
  warum [flags] <path>:<line>

It follows the line back past commits that only reformatted or moved it to
the commit that gave it its meaning, then shows that commit's pull request,
the review discussion about the line and linked issues.

Flags:
`

func main() {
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

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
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

	st, err := explain(ctx, path, line, opt)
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

func explain(ctx context.Context, path string, line int, opt options) (*story.Story, error) {
	g, rel, err := locate(ctx, path)
	if err != nil {
		return nil, err
	}
	topt := trace.Options{MaxDepth: opt.maxDepth}
	if opt.rev != "" {
		if topt.Rev, err = g.ResolveCommit(ctx, opt.rev); err != nil {
			return nil, err
		}
	}
	tr, err := trace.Run(ctx, g, rel, line, topt)
	if err != nil {
		return nil, err
	}
	var provider forge.Provider
	var notes []string
	if !opt.offline && !tr.Uncommitted {
		provider, notes = newProvider(ctx, g, opt.noCache)
	}
	st := story.Build(ctx, tr, provider)
	st.Notes = append(notes, st.Notes...)
	return st, nil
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
	if repo.Host != forge.GitHubHost {
		return nil, []string{fmt.Sprintf("Code host %s is not supported yet; showing git history only.", repo.Host)}
	}
	cfg := forge.GitHubConfig{
		Repo:      repo,
		Token:     forge.DiscoverGitHubToken(ctx),
		UserAgent: "warum/" + buildVersion(),
	}
	if !noCache {
		if c, err := cache.Default(); err == nil {
			cfg.Cache = c
		}
	}
	p, err := forge.NewGitHub(cfg)
	if err != nil {
		return nil, []string{"Cannot query the code host: " + err.Error()}
	}
	return p, nil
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
// "warum src/a.go:12 --json".
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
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
