package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Achneoder/warum/internal/lsp"
	"github.com/Achneoder/warum/internal/render"
	"github.com/Achneoder/warum/internal/trace"
)

var lspStdin io.Reader = os.Stdin

func runLSP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum lsp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	offline := fs.Bool("offline", false, "tell stories from git history only; do not contact the code host")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum lsp [--offline]")
		_, _ = fmt.Fprintln(stderr, "\nShows recorded reasons in editors over the Language Server Protocol (stdio):")
		_, _ = fmt.Fprintln(stderr, "on hover, and as diagnostics on anchored code and on edits to it. On request")
		_, _ = fmt.Fprintln(stderr, "(warum/story) it tells a line's story, as 'warum <path>:<line>' does. It serves")
		_, _ = fmt.Fprintln(stderr, "the git repositories of the editor's workspace folders.")
		fs.PrintDefaults()
	}
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return usageExit(err)
	}
	if len(positional) > 0 {
		fs.Usage()
		return 2
	}
	srv := &lsp.Server{Name: "warum", Version: buildVersion(), Story: lineStory(*offline)}
	if err := srv.Serve(ctx, lspStdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		printErr(stderr, "warum lsp:", err)
		return 1
	}
	return 0
}

// lineStory tells a line's story for the editor, as the first form of the
// command line prints it.
func lineStory(offline bool) func(ctx context.Context, root, path string, line int) (string, error) {
	return func(ctx context.Context, root, path string, line int) (string, error) {
		file := filepath.Join(root, filepath.FromSlash(path))
		// The story is told from the repository the file belongs to. That
		// must be the one the server serves it from, not a repository nested
		// in it that is no workspace folder: its remote was never chosen.
		g, rel, err := locate(ctx, file)
		if err != nil {
			return "", err
		}
		if !sameDir(g.Root, root) || rel != path {
			return "", fmt.Errorf("%s belongs to another git repository, %s; open that one as a workspace folder to ask about it", path, g.Root)
		}
		st, _, err := explain(ctx, file, line, options{offline: offline, maxDepth: trace.DefaultMaxDepth})
		if err != nil {
			return "", err
		}
		var b bytes.Buffer
		if err := render.Text(&b, st, render.Options{}); err != nil {
			return "", err
		}
		return b.String(), nil
	}
}
