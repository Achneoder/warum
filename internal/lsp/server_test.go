package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/knowledge"
)

// client drives a server over pipes, like an editor.
type client struct {
	t      *testing.T
	in     *io.PipeWriter
	out    chan []byte
	done   chan error
	nextID int
	// diags holds the latest diagnostics published per document.
	diags map[string][]diagnostic
	logs  []string
	// answers holds responses that arrived while waiting for another.
	answers map[int]response
}

func start(t *testing.T, s *Server) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{t: t, in: inW, out: make(chan []byte, 1<<10), done: make(chan error, 1), diags: map[string][]diagnostic{}, answers: map[int]response{}}
	// Read all the time, as editors do: the server blocks while its output
	// is not read.
	go func() {
		r := bufio.NewReader(outR)
		for {
			body, err := readMessage(r)
			if err != nil {
				close(c.out)
				return
			}
			c.out <- body
		}
	}()
	go func() {
		err := s.Serve(context.Background(), inR, outW)
		_ = outW.Close()
		c.done <- err
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return c
}

func (c *client) send(v any) {
	c.t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := writeMessage(c.in, body); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) notify(method string, params any) {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// request sends a request and reads until its response, collecting the
// notifications on the way. The server handles messages in order, so
// everything caused by earlier messages has arrived by then.
func (c *client) request(method string, params any) response {
	c.t.Helper()
	return c.await(c.ask(method, params), method)
}

// ask sends a request without waiting for its response.
func (c *client) ask(method string, params any) int {
	c.t.Helper()
	c.nextID++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.nextID, "method": method, "params": params})
	return c.nextID
}

// await reads until the response to request id, keeping the responses to
// other requests for later.
func (c *client) await(id int, method string) response {
	c.t.Helper()
	if r, ok := c.answers[id]; ok {
		delete(c.answers, id)
		return r
	}
	for {
		var body []byte
		select {
		case b, ok := <-c.out:
			if !ok {
				c.t.Fatalf("no answer to %s: the server ended", method)
			}
			body = b
		case <-time.After(30 * time.Second):
			c.t.Fatalf("no answer to %s", method)
		}
		var msg struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			response
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			c.t.Fatalf("invalid message %s: %v", body, err)
		}
		switch {
		case msg.Method == "textDocument/publishDiagnostics":
			var p struct {
				URI         string       `json:"uri"`
				Diagnostics []diagnostic `json:"diagnostics"`
			}
			if err := json.Unmarshal(msg.Params, &p); err != nil {
				c.t.Fatal(err)
			}
			c.diags[p.URI] = p.Diagnostics
		case msg.Method == "window/logMessage":
			c.logs = append(c.logs, string(msg.Params))
		case msg.ID != nil && *msg.ID == id:
			return msg.response
		case msg.ID != nil:
			c.answers[*msg.ID] = msg.response
		}
	}
}

// sync waits until the server has handled everything sent so far.
func (c *client) sync() {
	c.t.Helper()
	if r := c.request("warum/sync", nil); r.Error == nil || r.Error.Code != codeMethodNotFound {
		c.t.Fatalf("sync: unexpected answer %+v", r)
	}
}

func (c *client) initialize(folders ...string) {
	c.t.Helper()
	c.initializeWith(true, folders...)
}

func (c *client) initializeWith(markdown bool, folders ...string) {
	c.t.Helper()
	var ws []map[string]string
	for _, f := range folders {
		ws = append(ws, map[string]string{"uri": uriFromPath(f), "name": filepath.Base(f)})
	}
	formats := []string{"plaintext"}
	if markdown {
		formats = []string{"markdown", "plaintext"}
	}
	r := c.request("initialize", map[string]any{
		"processId":        nil,
		"rootUri":          nil,
		"workspaceFolders": ws,
		"capabilities":     map[string]any{"textDocument": map[string]any{"hover": map[string]any{"contentFormat": formats}}},
	})
	if r.Error != nil {
		c.t.Fatalf("initialize: %+v", r.Error)
	}
	c.notify("initialized", map[string]any{})
}

func (c *client) open(uri, text string) {
	c.t.Helper()
	c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uri, "languageId": "go", "version": 1, "text": text}})
	c.sync()
}

func (c *client) change(uri, text string) {
	c.t.Helper()
	c.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": text}},
	})
	c.sync()
}

func (c *client) save(uri string) {
	c.t.Helper()
	c.notify("textDocument/didSave", map[string]any{"textDocument": map[string]any{"uri": uri}})
	c.sync()
}

// hover returns the hover text at a 1-based line, or "" for none.
func (c *client) hover(uri string, line int) string {
	c.t.Helper()
	r := c.request("textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line - 1, "character": 0},
	})
	if r.Error != nil {
		c.t.Fatalf("hover: %+v", r.Error)
	}
	if string(r.Result) == "null" {
		return ""
	}
	var h hover
	if err := json.Unmarshal(r.Result, &h); err != nil {
		c.t.Fatal(err)
	}
	return h.Contents.Value
}

func (c *client) shutdown() error {
	c.t.Helper()
	if r := c.request("shutdown", nil); r.Error != nil || string(r.Result) != "null" {
		c.t.Fatalf("shutdown: %+v", r)
	}
	c.notify("exit", nil)
	return <-c.done
}

// billing is a repository with one recorded reason for lines 4-5 of
// tax.go.
type billing struct {
	repo   *gittest.Repo
	uri    string
	lines  []string
	record *knowledge.Record
}

var taxLines = []string{
	"package tax",
	"",
	"func total(items []Item) (sum int) {",
	"\t// the tax authority rounds per line item",
	"\tfor _, it := range items { sum += round(it) }",
	"\treturn sum",
	"}",
}

func newBilling(t *testing.T, body string) *billing {
	t.Helper()
	r := gittest.New(t)
	r.Write("tax.go", taxLines...)
	commit := r.Commit("add tax")
	rec := &knowledge.Record{
		ID:        "k3xq7mfa",
		Status:    knowledge.StatusConfirmed,
		Confirmed: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Anchors: []knowledge.Anchor{{
			Path: "tax.go", Start: 4, End: 5,
			Fingerprint: knowledge.Fingerprint(taxLines[3:5]),
			Commit:      commit,
		}},
		Body: body,
	}
	if _, err := (&knowledge.Store{Root: r.Dir}).Save(rec); err != nil {
		t.Fatal(err)
	}
	r.Commit("record the reason")
	return &billing{repo: r, uri: uriFromPath(filepath.Join(r.Dir, "tax.go")), lines: taxLines, record: rec}
}

func text(lines []string) string { return strings.Join(lines, "\n") + "\n" }

func edited(f func([]string) []string) string {
	return text(f(append([]string(nil), taxLines...)))
}

func severities(ds []diagnostic) string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("%d@%d-%d", d.Severity, d.Range.Start.Line+1, d.Range.End.Line+1))
	}
	return strings.Join(out, " ")
}

func TestHoverShowsTheRecordedReasonOnAnchoredLinesOnly(t *testing.T) {
	b := newBilling(t, "Rounded per line item because the tax authority does.\n\nSee the 2019 audit.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	got := c.hover(b.uri, 5)
	for _, want := range []string{"k3xq7mfa", "Rounded per line item because the tax authority does", "2019 audit", "confirmed 2026-12-01", ".warum"} {
		if !strings.Contains(got, want) {
			t.Errorf("hover on line 5 lacks %q:\n%s", want, got)
		}
	}
	for _, line := range []int{3, 6} {
		if h := c.hover(b.uri, line); h != "" {
			t.Errorf("hover on line %d without a reason: %q, want none", line, h)
		}
	}
	if err := c.shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestAnchoredLinesGetAHintAndNoWarning(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	if got := severities(c.diags[b.uri]); got != "4@4-5" {
		t.Errorf("diagnostics = %q, want a hint on lines 4-5", got)
	}
	if d := c.diags[b.uri]; len(d) == 1 && (d[0].Code != "k3xq7mfa" || !strings.Contains(d[0].Message, "Rounded per line item.")) {
		t.Errorf("hint = %+v, want the id and the summary", d[0])
	}
}

func TestTheReasonFollowsUnsavedLinesInsertedAbove(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	c.change(b.uri, edited(func(l []string) []string {
		return append(l[:2], append([]string{"// one", "// two"}, l[2:]...)...)
	}))
	if got := severities(c.diags[b.uri]); got != "4@6-7" {
		t.Errorf("diagnostics = %q, want the hint moved to lines 6-7", got)
	}
	if c.hover(b.uri, 4) != "" || !strings.Contains(c.hover(b.uri, 7), "k3xq7mfa") {
		t.Error("the hover did not move with the lines")
	}
}

func TestAnUnsavedEditOfAnchoredCodeIsWarnedAbout(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	c.change(b.uri, edited(func(l []string) []string {
		l[4] = "\tfor _, it := range items { sum += it }"
		return l
	}))
	d := c.diags[b.uri]
	if got := severities(d); got != "2@4-5" {
		t.Fatalf("diagnostics = %q, want a warning on lines 4-5", got)
	}
	for _, want := range []string{"k3xq7mfa", "warum keep k3xq7mfa", ".warum/k3xq7mfa.md"} {
		if !strings.Contains(d[0].Message, want) {
			t.Errorf("warning lacks %q: %s", want, d[0].Message)
		}
	}
	if !strings.Contains(c.hover(b.uri, 5), "unsaved edit") {
		t.Error("the hover does not say that the edit changes the code")
	}

	// Undoing the edit takes the warning away.
	c.change(b.uri, text(taxLines))
	if got := severities(c.diags[b.uri]); got != "4@4-5" {
		t.Errorf("after undo: diagnostics = %q, want the hint back", got)
	}
}

func TestReformattingAnchoredCodeIsNotWarnedAbout(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	c.change(b.uri, edited(func(l []string) []string {
		l[4] = "    for _, it := range items {  sum += round(it)  }"
		return l
	}))
	if got := severities(c.diags[b.uri]); got != "4@4-5" {
		t.Errorf("diagnostics = %q, want only the hint", got)
	}
}

func TestDeletingAnchoredCodeInTheBufferIsWarnedAbout(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	c.change(b.uri, edited(func(l []string) []string { return append(l[:3], l[5:]...) }))
	d := c.diags[b.uri]
	if got := severities(d); got != "2@4-4" {
		t.Fatalf("diagnostics = %q, want a warning where the lines were", got)
	}
	if !strings.Contains(d[0].Message, "Code with a recorded reason (k3xq7mfa) was removed here") {
		t.Errorf("warning = %q", d[0].Message)
	}
	if h := c.hover(b.uri, 4); h != "" {
		t.Errorf("hover on the line that took their place: %q, want none", h)
	}
}

func TestDeletingAnUntouchedCopyDoesNotHideTheEditOfTheAnchoredOne(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	// A second, identical loop further down, not anchored.
	withCopy := append(append([]string(nil), taxLines...), "", "func again(items []Item) (sum int) {",
		"\t// the tax authority rounds per line item",
		"\tfor _, it := range items { sum += round(it) }", "\treturn sum", "}")
	b.repo.Write("tax.go", withCopy...)
	b.repo.Commit("copy")

	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(withCopy))

	broken := append([]string(nil), withCopy...)
	broken[4] = "\tfor _, it := range items { sum += it }"
	c.change(b.uri, text(broken))
	if got := severities(c.diags[b.uri]); got != "2@4-5" {
		t.Errorf("diagnostics = %q, want a warning on the edited lines 4-5", got)
	}
}

func TestCodeEditedSinceTheReasonWasRecordedIsWarnedAbout(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	stale := append([]string(nil), taxLines...)
	stale[4] = "\tfor _, it := range items { sum += it }"
	b.repo.Write("tax.go", stale...)
	b.repo.Commit("simplify")

	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(stale))

	d := c.diags[b.uri]
	if got := severities(d); got != "2@4-5" {
		t.Fatalf("diagnostics = %q, want a warning on lines 4-5", got)
	}
	if !strings.Contains(d[0].Message, "Edited since the reason was recorded") {
		t.Errorf("warning = %q", d[0].Message)
	}
	if !strings.Contains(c.hover(b.uri, 4), "may no longer hold") {
		t.Error("the hover does not say that the reason may be stale")
	}
}

func TestChangesOutsideTheEditorArePickedUp(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{Recheck: time.Nanosecond})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	// The record is deleted in a terminal; the next keystroke notices.
	b.repo.Remove(knowledge.File(b.record.ID))
	c.change(b.uri, text(taxLines))
	if got := severities(c.diags[b.uri]); got != "" {
		t.Errorf("after deleting the record: diagnostics = %q, want none", got)
	}

	// A new record appears (e.g. a pull from colleagues).
	rec := *b.record
	rec.ID = "zz2bq7ma"
	rec.Body = "Pulled in."
	if _, err := (&knowledge.Store{Root: b.repo.Dir}).Save(&rec); err != nil {
		t.Fatal(err)
	}
	if h := c.hover(b.uri, 4); !strings.Contains(h, "Pulled in") {
		t.Errorf("the hover does not show a record added outside the editor: %q %v", h, c.logs)
	}
}

func TestSavingAnEditResolvesTheAnchorsAgain(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{Recheck: time.Hour})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	stale := append([]string(nil), taxLines...)
	stale[4] = "\tfor _, it := range items { sum += it }"
	c.change(b.uri, text(stale))
	b.repo.Write("tax.go", stale...)
	c.save(b.uri)
	d := c.diags[b.uri]
	if len(d) != 1 || !strings.Contains(d[0].Message, "Edited since the reason was recorded") {
		t.Errorf("after saving the edit: %+v, want the saved file to be stale against the record", d)
	}
}

func TestSavingAFileWithoutAnOpenDocumentStillRefreshes(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{Recheck: time.Hour})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	b.repo.Remove(knowledge.File(b.record.ID))
	c.save(uriFromPath(filepath.Join(b.repo.Dir, knowledge.File(b.record.ID))))
	if got := severities(c.diags[b.uri]); got != "" {
		t.Errorf("diagnostics = %q, want none after the record file was saved away", got)
	}
}

func TestRecordTextCannotInjectMarkdown(t *testing.T) {
	body := "Keep \u202eit. \x1b[2J[click here](command:workbench.action.terminal.new) ![x](https://tracker.example/p.png)\n" +
		"<img src=x onerror=alert(1)> **bold** `code`\n" +
		"    indented code\n" +
		"\x1b]52;c;cHduZWQ=\x07 \u202eevil"
	b := newBilling(t, body)
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	got := c.hover(b.uri, 4)
	// The only link is the one the server builds to the record file.
	if n := len(unescapedLink.FindAllString(got, -1)); n != 1 || !strings.Contains(got, "]("+uriFromPath(b.repo.Dir)) {
		t.Errorf("hover has links of the record's own (%d):\n%s", n, got)
	}
	if unescapedTag.MatchString(got) {
		t.Errorf("hover has an unescaped tag:\n%s", got)
	}
	for _, bad := range []string{"**bold**", "`code`", "\n    indented", "\x1b", "\x07", "\u202e"} {
		if strings.Contains(got, bad) {
			t.Errorf("hover contains %q unescaped:\n%q", bad, got)
		}
	}
	if !strings.Contains(got, "click here") || !strings.Contains(got, "indented code") {
		t.Errorf("the text itself is missing:\n%s", got)
	}
	for _, d := range c.diags[b.uri] {
		if strings.ContainsAny(d.Message, "\x1b\x07\u202e") {
			t.Errorf("diagnostic contains control characters: %q", d.Message)
		}
	}
}

var (
	unescapedTag  = regexp.MustCompile(`(^|[^\\])<`)
	unescapedLink = regexp.MustCompile(`(^|[^\\])\]\(`)
)

func TestPlaintextClientsGetTheReasonUnescaped(t *testing.T) {
	b := newBilling(t, "Rounded (per item) - see #12.")
	c := start(t, &Server{})
	c.initializeWith(false, b.repo.Dir)
	c.open(b.uri, text(taxLines))

	got := c.hover(b.uri, 4)
	if !strings.Contains(got, "Rounded (per item) - see #12.") || strings.Contains(got, "\\") {
		t.Errorf("plaintext hover:\n%s", got)
	}
}

func TestFilesOutsideTheWorkspaceRepositoriesGetNothing(t *testing.T) {
	served := newBilling(t, "Served.")
	other := newBilling(t, "From another repository.")
	c := start(t, &Server{})
	c.initialize(served.repo.Dir)

	c.open(other.uri, text(taxLines))
	if d, ok := c.diags[other.uri]; ok {
		t.Errorf("a file of another repository got diagnostics: %+v", d)
	}
	if h := c.hover(other.uri, 4); h != "" {
		t.Errorf("a file of another repository got a hover: %q", h)
	}

	// Nor does a file of the served repository's .git directory.
	gitFile := uriFromPath(filepath.Join(served.repo.Dir, ".git", "HEAD"))
	c.open(gitFile, "ref: refs/heads/main\n")
	if _, ok := c.diags[gitFile]; ok {
		t.Error("a file in .git got diagnostics")
	}
}

func TestEachWorkspaceFolderShowsOnlyItsOwnReasons(t *testing.T) {
	a := newBilling(t, "Reason of A")
	bb := newBilling(t, "Reason of B")
	c := start(t, &Server{})
	c.initialize(a.repo.Dir, bb.repo.Dir)
	c.open(a.uri, text(taxLines))
	c.open(bb.uri, text(taxLines))

	if h := c.hover(a.uri, 4); !strings.Contains(h, "Reason of A") || strings.Contains(h, "Reason of B") {
		t.Errorf("hover in A: %s", h)
	}
	if h := c.hover(bb.uri, 4); !strings.Contains(h, "Reason of B") || strings.Contains(h, "Reason of A") {
		t.Errorf("hover in B: %s", h)
	}
}

func TestAnAnchorPointingOutsideTheRepositoryIsIgnored(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	evil := knowledge.Format(b.record)
	evil = bytes.Replace(evil, []byte("path: tax.go"), []byte("path: ../outside/tax.go"), 1)
	if err := os.WriteFile(filepath.Join(b.repo.Dir, knowledge.File("evil2bad")), evil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	if got := severities(c.diags[b.uri]); got != "4@4-5" {
		t.Errorf("diagnostics = %q, want only the valid record's hint", got)
	}
	if !strings.Contains(strings.Join(c.logs, "\n"), "not a valid record") {
		t.Errorf("the invalid record is not logged: %v", c.logs)
	}
}

func TestATooLargeDocumentIsLeftAlone(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	c.open(b.uri, strings.Repeat("x", maxDocument+1))
	if got := severities(c.diags[b.uri]); got != "" {
		t.Errorf("diagnostics = %q, want none", got)
	}
}

func TestLifecycle(t *testing.T) {
	t.Run("requests before initialize are refused", func(t *testing.T) {
		c := start(t, &Server{})
		if r := c.request("textDocument/hover", map[string]any{}); r.Error == nil || r.Error.Code != codeNotInitialized {
			t.Errorf("got %+v, want not initialized", r)
		}
	})
	t.Run("a second initialize is refused", func(t *testing.T) {
		c := start(t, &Server{})
		c.initialize()
		if r := c.request("initialize", map[string]any{}); r.Error == nil || r.Error.Code != codeInvalidRequest {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("exit without shutdown is an error", func(t *testing.T) {
		c := start(t, &Server{})
		c.initialize()
		c.notify("exit", nil)
		if err := <-c.done; !errors.Is(err, ErrExitWithoutShutdown) {
			t.Errorf("Serve = %v", err)
		}
	})
	t.Run("requests after shutdown are refused", func(t *testing.T) {
		c := start(t, &Server{})
		c.initialize()
		c.request("shutdown", nil)
		if r := c.request("textDocument/hover", map[string]any{}); r.Error == nil || r.Error.Code != codeInvalidRequest {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("a workspace without a repository logs why nothing is shown", func(t *testing.T) {
		c := start(t, &Server{})
		c.initialize(t.TempDir())
		c.sync()
		if !strings.Contains(strings.Join(c.logs, "\n"), "no git repository") {
			t.Errorf("logs = %v", c.logs)
		}
	})
}

func TestMalformedInput(t *testing.T) {
	for name, input := range map[string]string{
		"missing length":   "Content-Type: x\r\n\r\n{}",
		"invalid length":   "Content-Length: -1\r\n\r\n",
		"too large":        fmt.Sprintf("Content-Length: %d\r\n\r\n", maxMessage+1),
		"long header":      strings.Repeat("x", maxHeader+1) + "\r\n",
		"truncated body":   "Content-Length: 10\r\n\r\n{}",
		"truncated header": "Content-Len",
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := (&Server{}).Serve(context.Background(), strings.NewReader(input), &out)
			if err == nil {
				t.Error("Serve accepted malformed input")
			}
		})
	}
	t.Run("invalid JSON gets a parse error and the session goes on", func(t *testing.T) {
		var in, out bytes.Buffer
		_ = writeMessage(&in, []byte("{not json"))
		_ = writeMessage(&in, []byte(`{"jsonrpc":"2.0","id":7,"method":"shutdown"}`))
		if err := (&Server{}).Serve(context.Background(), &in, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), `"code":-32700`) || !strings.Contains(out.String(), `"id":7`) {
			t.Errorf("output: %s", out.String())
		}
	})
}

func TestFileURIs(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a b", "c.go")
	if got := pathFromURI(uriFromPath(p)); got != p {
		t.Errorf("round trip: %q, want %q", got, p)
	}
	for _, uri := range []string{"untitled:Untitled-1", "file://otherhost/share/x.go", "https://example.com/x.go", "file:relative.go", "::"} {
		if got := pathFromURI(uri); got != "" {
			t.Errorf("pathFromURI(%q) = %q, want none", uri, got)
		}
	}
}

func TestASavedDeletionStaysWarnedAboutUntilTheRecordGoes(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{Recheck: time.Hour})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	deleted := append(append([]string(nil), taxLines[:3]...), taxLines[5:]...)
	c.change(b.uri, text(deleted))
	b.repo.Write("tax.go", deleted...)
	c.save(b.uri)
	d := c.diags[b.uri]
	if got := severities(d); got != "2@4-4" || !strings.Contains(d[0].Message, "was removed here") {
		t.Fatalf("after saving the deletion: %q %+v, want the warning kept", got, d)
	}

	// Lines inserted above move the warning along.
	c.change(b.uri, text(append([]string{"// new"}, deleted...)))
	if got := severities(c.diags[b.uri]); got != "2@5-5" {
		t.Errorf("after inserting above: %q, want the warning on line 5", got)
	}

	b.repo.Remove(knowledge.File(b.record.ID))
	c.save(b.uri)
	if got := severities(c.diags[b.uri]); got != "" {
		t.Errorf("after deleting the record: %q, want none", got)
	}
}

func TestOpeningAFileUpdatesTheOtherOpenFiles(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	b.repo.Write("other.go", "package tax")
	b.repo.Commit("other")
	c := start(t, &Server{Recheck: time.Hour})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	b.repo.Remove(knowledge.File(b.record.ID))
	c.open(uriFromPath(filepath.Join(b.repo.Dir, "other.go")), "package tax\n")
	if got := severities(c.diags[b.uri]); got != "" {
		t.Errorf("tax.go still shows %q after the record was deleted", got)
	}
}

func TestARecordChangedWhileBeingReadIsReadAgain(t *testing.T) {
	b := newBilling(t, "First version.")
	s := &Server{Recheck: time.Nanosecond}
	edits := 0
	s.afterLoad = func() {
		if edits == 0 {
			edits++
			rec := *b.record
			rec.Body = "Second version."
			if _, err := (&knowledge.Store{Root: b.repo.Dir}).Update(&rec); err != nil {
				t.Error(err)
			}
			// Keep size and time from telling the versions apart.
			p := filepath.Join(b.repo.Dir, knowledge.File(rec.ID))
			if err := os.Chtimes(p, time.Now().Add(time.Minute), time.Now().Add(time.Minute)); err != nil {
				t.Error(err)
			}
		}
	}
	c := start(t, s)
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	if h := c.hover(b.uri, 4); !strings.Contains(h, "Second version") {
		t.Errorf("hover = %q, want the version written while the records were read", h)
	}
}

func TestTheInnermostRepositoryOwnsAFile(t *testing.T) {
	parent := newBilling(t, "Reason of the parent")
	child := gittest.New(t)
	child.Write("tax.go", taxLines...)
	commit := child.Commit("add tax")
	rec := *parent.record
	rec.ID = "childabc"
	rec.Body = "Reason of the child"
	rec.Anchors = []knowledge.Anchor{{Path: "tax.go", Start: 4, End: 5, Fingerprint: knowledge.Fingerprint(taxLines[3:5]), Commit: commit}}
	if _, err := (&knowledge.Store{Root: child.Dir}).Save(&rec); err != nil {
		t.Fatal(err)
	}
	// Move the child into the parent, as a submodule or nested checkout.
	nested := filepath.Join(parent.repo.Dir, "vendor", "child")
	if err := os.MkdirAll(filepath.Dir(nested), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(child.Dir, nested); err != nil {
		t.Fatal(err)
	}

	c := start(t, &Server{})
	c.initialize(parent.repo.Dir, nested) // the parent first
	uri := uriFromPath(filepath.Join(nested, "tax.go"))
	c.open(uri, text(taxLines))
	if h := c.hover(uri, 4); !strings.Contains(h, "Reason of the child") {
		t.Errorf("hover in the nested repository = %q, want its own reason", h)
	}
}

func TestTypingStartsNoGitProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script in place of git")
	}
	b := newBilling(t, "Rounded per line item.")
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nexec %q \"$@\"\n", log, gitBin)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil { //nolint:gosec // a test helper
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	c := start(t, &Server{Recheck: time.Nanosecond})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	c.hover(b.uri, 4)
	before, _ := os.ReadFile(log)
	for i := 0; i < 20; i++ {
		c.change(b.uri, text(taxLines)+strings.Repeat("\n", i%2))
		c.hover(b.uri, 4)
	}
	after, _ := os.ReadFile(log)
	if extra := strings.TrimPrefix(string(after), string(before)); extra != "" {
		t.Errorf("typing and hovering ran git:\n%s", extra)
	}
}

func TestServeEndsWhenTheContextIsCancelledWhileWaitingForInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	defer func() { _ = inW.Close() }()
	done := make(chan error, 1)
	go func() { done <- (&Server{}).Serve(ctx, inR, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve kept waiting for input after the context was cancelled")
	}
}
