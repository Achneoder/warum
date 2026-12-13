package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// teller is a Story function that records what it was asked.
type teller struct {
	mu    sync.Mutex
	asked []string
	// wait, if set, holds every story until it is closed or the story is
	// cancelled.
	wait    chan struct{}
	started chan struct{}
	// stopped, if set, is closed when a held story is cancelled.
	stopped chan struct{}
	err     error
}

func (tl *teller) story(ctx context.Context, root, path string, line int) (string, error) {
	tl.mu.Lock()
	tl.asked = append(tl.asked, filepath.Base(root)+" "+path+":"+strconv.Itoa(line))
	tl.mu.Unlock()
	if tl.started != nil {
		tl.started <- struct{}{}
	}
	if tl.wait != nil {
		select {
		case <-tl.wait:
		case <-ctx.Done():
			if tl.stopped != nil {
				close(tl.stopped)
			}
			return "", ctx.Err()
		}
	}
	if tl.err != nil {
		return "", tl.err
	}
	return "story of " + path + ":" + strconv.Itoa(line), nil
}

// waitStarted waits until a story is being told.
func (tl *teller) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-tl.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no story was started")
	}
}

func (tl *teller) questions() []string {
	tl.mu.Lock()
	defer tl.mu.Unlock()
	return append([]string(nil), tl.asked...)
}

func storyParams(uri string, line int) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     map[string]any{"line": line - 1, "character": 0},
	}
}

func storyOf(t *testing.T, r response) storyResult {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("warum/story: %+v", r.Error)
	}
	var res storyResult
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestStoryIsToldForTheSavedLineUnderTheCursor(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	// Two unsaved lines above: buffer line 7 is saved line 5.
	c.change(b.uri, edited(func(l []string) []string {
		return append([]string{"// new", "// lines"}, l...)
	}))

	got := storyOf(t, c.request("warum/story", storyParams(b.uri, 7)))
	if got.Path != "tax.go" || got.Line != 5 || got.Text != "story of tax.go:5" {
		t.Errorf("story = %+v, want tax.go:5", got)
	}
	if q := tl.questions(); len(q) != 1 || q[0] != filepath.Base(b.repo.Dir)+" tax.go:5" {
		t.Errorf("asked %v", q)
	}
	if err := c.shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestStoryOfAFileNotOpenInTheEditorUsesTheSavedFile(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	if got := storyOf(t, c.request("warum/story", storyParams(b.uri, 3))); got.Line != 3 {
		t.Errorf("story = %+v, want line 3", got)
	}
	r := c.request("warum/story", storyParams(b.uri, len(taxLines)+1))
	if r.Error == nil || r.Error.Code != codeInvalidParams {
		t.Errorf("a line past the end: %+v, want invalid params", r)
	}
}

func TestStoryRefusesAnUnsavedLineAndAsksNothing(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	c.change(b.uri, edited(func(l []string) []string {
		l[2] = "func total(items []Item) (sum int64) {"
		return append(l, "// appended")
	}))

	for _, line := range []int{3, len(taxLines) + 1} {
		r := c.request("warum/story", storyParams(b.uri, line))
		if r.Error == nil || r.Error.Code != codeRequestFailed || !strings.Contains(r.Error.Message, "unsaved") {
			t.Errorf("unsaved line %d: %+v, want a refusal that names the unsaved change", line, r)
		}
	}
	if q := tl.questions(); len(q) != 0 {
		t.Errorf("asked for the story of unsaved lines: %v", q)
	}
}

func TestStoryIsRefusedForFilesOutsideTheWorkspaceRepositories(t *testing.T) {
	served := newBilling(t, "Served.")
	other := newBilling(t, "Another repository.")
	tl := &teller{}
	c := start(t, &Server{Story: tl.story})
	c.initialize(served.repo.Dir)
	c.open(other.uri, text(taxLines))

	for name, uri := range map[string]string{
		"another repository": other.uri,
		"the .git directory": uriFromPath(filepath.Join(served.repo.Dir, ".git", "HEAD")),
		"a file not on disk": uriFromPath(filepath.Join(served.repo.Dir, "missing.go")),
		"not a file URI":     "untitled:Untitled-1",
	} {
		r := c.request("warum/story", storyParams(uri, 1))
		if r.Error == nil || r.Error.Code != codeRequestFailed {
			t.Errorf("%s: %+v, want a refusal", name, r)
		}
	}
	if q := tl.questions(); len(q) != 0 {
		t.Errorf("told stories outside the served repository: %v", q)
	}
}

func TestHoversAreAnsweredWhileAStoryIsTold(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	id := c.ask("warum/story", storyParams(b.uri, 4))
	tl.waitStarted(t)
	if h := c.hover(b.uri, 4); !strings.Contains(h, "Rounded per line item") {
		t.Errorf("hover while a story is told: %q", h)
	}
	close(tl.wait)
	if got := storyOf(t, c.await(id, "warum/story")); got.Line != 4 {
		t.Errorf("story = %+v", got)
	}
}

func TestACancelledStoryStopsAndSaysSo(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	id := c.ask("warum/story", storyParams(b.uri, 4))
	tl.waitStarted(t)
	c.notify("$/cancelRequest", map[string]any{"id": id})
	r := c.await(id, "warum/story")
	if r.Error == nil || r.Error.Code != codeCancelled {
		t.Errorf("cancelled story: %+v, want the cancelled error", r)
	}
}

func TestStoriesAreLimitedAndTheirSlotsFreedWhenDone(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, maxStories)}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	var ids []int
	for range maxStories {
		ids = append(ids, c.ask("warum/story", storyParams(b.uri, 4)))
		tl.waitStarted(t)
	}
	for range 2 {
		r := c.request("warum/story", storyParams(b.uri, 4))
		if r.Error == nil || r.Error.Code != codeRequestFailed {
			t.Errorf("story beyond the limit: %+v, want a refusal", r)
		}
	}
	close(tl.wait)
	for _, id := range ids {
		storyOf(t, c.await(id, "warum/story"))
	}
	tl.wait, tl.started = nil, nil
	storyOf(t, c.request("warum/story", storyParams(b.uri, 4)))
}

func TestAFailedStoryReportsTheErrorWithoutControlCharacters(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{err: errors.New("bad \x1b[31mred\x1b[0m object")}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	r := c.request("warum/story", storyParams(b.uri, 4))
	if r.Error == nil || r.Error.Code != codeRequestFailed || strings.ContainsRune(r.Error.Message, '\x1b') || !strings.Contains(r.Error.Message, "object") {
		t.Errorf("failed story: %+v", r.Error)
	}
}

func TestWithoutAStoryTellerTheServerDoesNotOfferStories(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	c := start(t, &Server{})
	r := c.request("initialize", map[string]any{"workspaceFolders": []map[string]string{{"uri": uriFromPath(b.repo.Dir)}}, "capabilities": map[string]any{}})
	if !strings.Contains(string(r.Result), `"warumStory":false`) {
		t.Errorf("capabilities: %s", r.Result)
	}
	if r := c.request("warum/story", storyParams(b.uri, 4)); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("warum/story without a teller: %+v", r)
	}
}

func TestShutdownStopsStoriesStillBeingTold(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1), stopped: make(chan struct{})}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)
	c.ask("warum/story", storyParams(b.uri, 4))
	tl.waitStarted(t)

	// Shutting down stops the story at once, before the client exits.
	if r := c.request("shutdown", nil); r.Error != nil {
		t.Fatalf("shutdown: %+v", r.Error)
	}
	select {
	case <-tl.stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the story went on after shutdown")
	}
	c.notify("exit", nil)
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not end while a story was told")
	}
}

func TestStoryOfAnEmptiedOrTooLargeBufferIsNotToldFromDisk(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	c.change(b.uri, "")
	if r := c.request("warum/story", storyParams(b.uri, 4)); r.Error == nil || r.Error.Code != codeRequestFailed {
		t.Errorf("emptied buffer: %+v, want a refusal", r)
	}
	c.change(b.uri, strings.Repeat("x", maxDocument+1))
	if r := c.request("warum/story", storyParams(b.uri, 1)); r.Error == nil || r.Error.Code != codeRequestFailed || !strings.Contains(r.Error.Message, "too large") {
		t.Errorf("too large buffer: %+v, want a refusal that says so", r)
	}
	if q := tl.questions(); len(q) != 0 {
		t.Errorf("told the story of the file on disk instead: %v", q)
	}
}

func TestAStoryIsNotReturnedWhenTheFileWasSavedMeanwhile(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	id := c.ask("warum/story", storyParams(b.uri, 4))
	tl.waitStarted(t)
	// Saved with a line above: line 4 is another line now.
	b.repo.Write("tax.go", append([]string{"// new"}, taxLines...)...)
	close(tl.wait)
	r := c.await(id, "warum/story")
	if r.Error == nil || r.Error.Code != codeContentModified {
		t.Errorf("story of a file saved meanwhile: %+v, want content modified", r)
	}
}

func TestAStorySlotIsFreeAsSoonAsTheAnswerArrives(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{}

	// One story held in the background, then one after another in the
	// other slot, each asked the moment the last one is answered.
	held := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c2 := start(t, &Server{Story: func(ctx context.Context, root, path string, line int) (string, error) {
		if line == 1 {
			return held.story(ctx, root, path, line)
		}
		return tl.story(ctx, root, path, line)
	}})
	c2.initialize(b.repo.Dir)
	c2.ask("warum/story", storyParams(b.uri, 1))
	held.waitStarted(t)
	for i := range 200 {
		for range maxStories - 1 {
			if r := c2.request("warum/story", storyParams(b.uri, 4)); r.Error != nil {
				t.Fatalf("story %d right after the last answer: %+v", i, r.Error)
			}
		}
	}
	close(held.wait)
}

func TestAFileWarumCannotReadIsNotCalledUnsaved(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	if err := os.Symlink(filepath.Join(b.repo.Dir, "tax.go"), filepath.Join(b.repo.Dir, "link.go")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	c := start(t, &Server{Story: (&teller{}).story})
	c.initialize(b.repo.Dir)
	r := c.request("warum/story", storyParams(uriFromPath(filepath.Join(b.repo.Dir, "link.go")), 1))
	if r.Error == nil || !strings.Contains(r.Error.Message, "symbolic link") {
		t.Errorf("story of a symbolic link: %+v, want a refusal that names the reason", r)
	}
}

func TestACancelFindsItsRequestHoweverTheIDIsSpelled(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	tl := &teller{wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c := start(t, &Server{Story: tl.story})
	c.initialize(b.repo.Dir)

	params, err := json.Marshal(storyParams(b.uri, 4))
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"jsonrpc":"2.0","id":"st\u006fry-1","method":"warum/story","params":` + string(params) + `}`,
		`{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id": "\u0073tory-1" }}`,
	} {
		if err := writeMessage(c.in, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, "warum/story") {
			tl.waitStarted(t)
		}
	}
	select {
	case body := <-c.out:
		if !strings.Contains(string(body), `"code":-32800`) {
			t.Errorf("answer: %s, want the cancelled error", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancel did not reach the story")
	}
}
