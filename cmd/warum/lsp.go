package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Achneoder/warum/internal/lsp"
)

var lspStdin io.Reader = os.Stdin

func runLSP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("warum lsp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: warum lsp")
		_, _ = fmt.Fprintln(stderr, "\nShows recorded reasons in editors over the Language Server Protocol (stdio):")
		_, _ = fmt.Fprintln(stderr, "on hover, and as diagnostics on anchored code and on edits to it. It serves")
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
	srv := &lsp.Server{Name: "warum", Version: buildVersion()}
	if err := srv.Serve(ctx, lspStdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		printErr(stderr, "warum lsp:", err)
		return 1
	}
	return 0
}
