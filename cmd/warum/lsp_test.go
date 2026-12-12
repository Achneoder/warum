package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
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
