package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/mcp"
)

func tools(t *testing.T, r *gittest.Repo) map[string]mcp.Tool {
	t.Helper()
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]mcp.Tool{}
	for _, tool := range mcpTools(g, true) {
		out[tool.Name] = tool
	}
	return out
}

func call(t *testing.T, tool mcp.Tool, args string) (string, error) {
	t.Helper()
	return tool.Call(context.Background(), json.RawMessage(args))
}

func TestAgentsGetReadOnlyToolsOnly(t *testing.T) {
	r := billingRepo(t)
	ts := tools(t, r)
	if len(ts) != 4 || ts["reasons_in_range"].Name == "" || ts["why_line"].Name == "" || ts["list_reasons"].Name == "" || ts["check_changes"].Name == "" {
		t.Fatalf("tools = %v", ts)
	}
	for name, tool := range ts {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", name)
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil || schema["additionalProperties"] != false {
			t.Errorf("%s: schema %s (%v)", name, tool.InputSchema, err)
		}
	}
	before, _ := os.ReadDir(r.Dir)
	for _, args := range []string{`{"path":"src/billing.ts","start":1,"end":3}`} {
		if _, err := call(t, ts["reasons_in_range"], args); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := call(t, ts["why_line"], `{"path":"src/billing.ts","line":2}`); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, ts["check_changes"], `{}`); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadDir(r.Dir)
	if len(before) != len(after) {
		t.Error("a tool call wrote to the repository")
	}
}

func TestReasonsInRangeFindsOverlappingRecords(t *testing.T) {
	r := billingRepo(t)
	if _, errOut, code := runCmd(t, "add", "src/billing.ts:2", "-m", "Per line, like the tax authority."); code != 0 {
		t.Fatal(errOut)
	}
	ts := tools(t, r)
	out, err := call(t, ts["reasons_in_range"], `{"path":"src/billing.ts","start":1,"end":3}`)
	if err != nil || !strings.Contains(out, "Per line, like the tax authority.") || !strings.Contains(out, "for src/billing.ts:2") {
		t.Errorf("overlapping range: %q, %v", out, err)
	}
	if _, errOut, code := runCmd(t, "add", "src/billing.ts:2-3", "-m", "Block reason."); code != 0 {
		t.Fatal(errOut)
	}
	out, _ = call(t, ts["reasons_in_range"], `{"path":"src/billing.ts","start":1,"end":2}`)
	if !strings.Contains(out, "Block reason.") {
		t.Errorf("a range that only partly overlaps a record must still report it: %q", out)
	}
	out, _ = call(t, ts["reasons_in_range"], `{"path":"src/billing.ts","start":1}`)
	if !strings.Contains(out, "No recorded reasons for src/billing.ts:1") {
		t.Errorf("disjoint range: %q", out)
	}
	r.Write("src/billing.ts", "export function total(items) {", "  return 0;", "}")
	out, _ = call(t, ts["reasons_in_range"], `{"path":"src/billing.ts","start":2}`)
	if !strings.Contains(out, "edited since; check that the reason still holds") {
		t.Errorf("changed code not flagged to the agent: %q", out)
	}
	out, _ = call(t, ts["list_reasons"], `{"path_prefix":"src"}`)
	if !strings.Contains(out, "src/billing.ts:2") {
		t.Errorf("list_reasons: %q", out)
	}
}

func TestToolsRefusePathsOutsideTheRepository(t *testing.T) {
	r := billingRepo(t)
	other := gittest.New(t)
	other.Write("secret.ts", "const key = 'hunter2';")
	other.Commit("secret")
	t.Chdir(r.Dir)
	ts := tools(t, r)

	paths := []string{
		"../outside.ts",
		"/etc/passwd",
		filepath.Join(other.Dir, "secret.ts"),
		"src/../../" + filepath.Base(other.Dir) + "/secret.ts",
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(other.Dir, filepath.Join(r.Dir, "vendor-link")); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, "vendor-link/secret.ts")
	}
	for _, p := range paths {
		for name, args := range map[string]string{
			"why_line":         `{"path":` + quoteJSON(p) + `,"line":1}`,
			"reasons_in_range": `{"path":` + quoteJSON(p) + `,"start":1}`,
		} {
			out, err := call(t, ts[name], args)
			if err == nil || strings.Contains(out, "hunter2") {
				t.Errorf("%s(%s) = %q, %v; want a refusal", name, p, out, err)
			}
		}
	}
	if _, err := call(t, ts["list_reasons"], `{"path_prefix":"../x"}`); err == nil {
		t.Error("list_reasons accepted a prefix outside the repository")
	}
}

func TestToolsRejectMalformedArguments(t *testing.T) {
	r := billingRepo(t)
	ts := tools(t, r)
	bad := map[string]string{
		"why_line":         `{"path":"src/billing.ts","line":0}`,
		"reasons_in_range": `{"path":"src/billing.ts","start":3,"end":1}`,
		"list_reasons":     `{"unexpected":true}`,
	}
	for name, args := range bad {
		if _, err := call(t, ts[name], args); err == nil {
			t.Errorf("%s accepted %s", name, args)
		}
	}
	if _, err := call(t, ts["why_line"], `{"path":"","line":1}`); err == nil {
		t.Error("empty path accepted")
	}
	if _, err := call(t, ts["why_line"], `{"path":"src/billing.ts","line":1,"offline":false}`); err == nil {
		t.Error("an agent must not be able to switch the server's offline setting")
	}
}

func TestMCPCommandServesOverStdio(t *testing.T) {
	billingRepo(t)
	mcpStdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"reasons_in_range","arguments":{"path":"src/billing.ts","start":2}}}` + "\n")
	t.Cleanup(func() { mcpStdin = os.Stdin })
	out, errOut, code := runCmd(t, "mcp", "--offline")
	if code != 0 || !strings.Contains(out, "No recorded reasons for src/billing.ts:2") {
		t.Errorf("exit %d: %s %s", code, out, errOut)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestCheckChangesShowsAffectedReasonsInFull(t *testing.T) {
	r, id := recordedRepo(t)
	ts := tools(t, r)
	out, err := call(t, ts["check_changes"], `{}`)
	if err != nil || !strings.Contains(out, "no recorded reasons affected") {
		t.Fatalf("clean: %q, %v", out, err)
	}
	editLine2(r)
	out, err = call(t, ts["check_changes"], `{}`)
	if err != nil || !strings.Contains(out, id+"  edited") || !strings.Contains(out, "--- .warum/"+id+".md ---\nPer line, like the tax authority.") {
		t.Errorf("edited: %q, %v", out, err)
	}
	if out, _ := call(t, ts["check_changes"], `{"staged":true}`); !strings.Contains(out, "no recorded reasons affected") {
		t.Errorf("staged: %q", out)
	}
	if _, err := call(t, ts["check_changes"], `{"base":"HEAD~5"}`); err == nil {
		t.Error("unknown argument accepted")
	}
}

func TestToolPathsAreRelativeOrInsideTheRepository(t *testing.T) {
	r := billingRepo(t)
	ts := tools(t, r)
	for _, p := range []string{"src/billing.ts", "./src/billing.ts", filepath.Join(r.Dir, "src", "billing.ts")} {
		if _, err := call(t, ts["reasons_in_range"], `{"path":`+quoteJSON(p)+`,"start":1}`); err != nil {
			t.Errorf("%s refused: %v", p, err)
		}
	}
	refused := []string{".git/config", "src/../.git/HEAD"}
	if runtime.GOOS != "windows" {
		// A link inside the repository may not redirect to other files,
		// even inside it.
		if err := os.Symlink("src", filepath.Join(r.Dir, "srclink")); err != nil {
			t.Fatal(err)
		}
		refused = append(refused, "srclink/billing.ts")
	}
	for _, p := range refused {
		if _, err := call(t, ts["reasons_in_range"], `{"path":`+quoteJSON(p)+`,"start":1}`); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
}

func TestToolErrorsAreSanitizedAndBounded(t *testing.T) {
	r := billingRepo(t)
	ts := tools(t, r)
	p := "\x1b]52;c;bad\x07\u202e" + strings.Repeat("a/", 50000) + "x.ts"
	_, err := call(t, ts["why_line"], `{"path":`+quoteJSON(p)+`,"line":1}`)
	if err == nil {
		t.Fatal("accepted")
	}
	if msg := err.Error(); len(msg) > maxToolOutput+100 || strings.ContainsAny(msg, "\x1b\x07\u202e") {
		t.Errorf("error is %d bytes and starts %.60q", len(msg), msg)
	}
}
