package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

func frame(body string) string { return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body) }

func TestLSPCommandServesOverStdio(t *testing.T) {
	lspStdin = strings.NewReader(
		frame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`) +
			frame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`) +
			frame(`{"jsonrpc":"2.0","method":"exit"}`))
	t.Cleanup(func() { lspStdin = os.Stdin })
	out, errOut, code := runCmd(t, "lsp")
	if code != 0 || !strings.Contains(out, `"hoverProvider":true`) || !strings.Contains(out, `"id":2,"result":null`) {
		t.Errorf("exit %d: %s %s", code, out, errOut)
	}
}

func TestLSPCommandFailsWhenTheClientExitsWithoutShutdown(t *testing.T) {
	lspStdin = strings.NewReader(frame(`{"jsonrpc":"2.0","method":"exit"}`))
	t.Cleanup(func() { lspStdin = os.Stdin })
	if _, errOut, code := runCmd(t, "lsp"); code != 1 || !strings.Contains(errOut, "exit without shutdown") {
		t.Errorf("exit %d: %s", code, errOut)
	}
}

func TestLSPCommandTakesNoArguments(t *testing.T) {
	if _, _, code := runCmd(t, "lsp", "extra"); code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
}

func TestLSPStoryTellsTheLineAsTheCommandLineDoes(t *testing.T) {
	r := gittest.New(t)
	r.Write("tax.go", "package tax", "const rate = 19")
	r.Commit("feat: tax at the standard rate")
	r.Git("remote", "add", "origin", "https://github.com/acme/shop.git")

	got, err := lineStory(true)(context.Background(), r.Dir, "tax.go", 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tax.go:2", "const rate = 19", "feat: tax at the standard rate"} {
		if !strings.Contains(got, want) {
			t.Errorf("story lacks %q:\n%s", want, got)
		}
	}
	if _, err := lineStory(true)(context.Background(), r.Dir, "tax.go", 3); err == nil {
		t.Error("a line past the end got a story")
	}
}

func TestLSPStoryIsNotToldFromARepositoryNestedInTheServedOne(t *testing.T) {
	parent := gittest.New(t)
	parent.Write("a.go", "package a")
	parent.Commit("init")
	parent.Write("vendor/lib/lib.go", "package lib")
	parent.Git("-C", "vendor/lib", "init", "-q")
	parent.Git("-C", "vendor/lib", "add", ".")
	parent.Git("-C", "vendor/lib", "commit", "-q", "-m", "nested")
	parent.Git("-C", "vendor/lib", "remote", "add", "origin", "https://github.com/someone/else.git")

	_, err := lineStory(true)(context.Background(), parent.Dir, "vendor/lib/lib.go", 1)
	if err == nil || !strings.Contains(err.Error(), "another git repository") {
		t.Errorf("story from a nested repository: %v, want a refusal", err)
	}
	if _, err := lineStory(true)(context.Background(), parent.Dir, "a.go", 1); err != nil {
		t.Errorf("story from the served repository: %v", err)
	}
}
