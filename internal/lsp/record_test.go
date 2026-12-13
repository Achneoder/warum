package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/knowledge"
)

// recorder is a Record function that saves a real record, as warum does,
// and records what it was asked.
type recorder struct {
	t     *testing.T
	mu    sync.Mutex
	asked []string
	// wait, if set, holds every record until it is closed or cancelled.
	wait    chan struct{}
	started chan struct{}
	err     error
}

func (rc *recorder) record(ctx context.Context, root, path string, start, end int, lines []string, reason string) (Recorded, error) {
	rc.mu.Lock()
	rc.asked = append(rc.asked, path+":"+strconv.Itoa(start)+"-"+strconv.Itoa(end)+" "+reason)
	rc.mu.Unlock()
	if rc.started != nil {
		rc.started <- struct{}{}
	}
	if rc.wait != nil {
		select {
		case <-rc.wait:
		case <-ctx.Done():
			return Recorded{}, ctx.Err()
		}
	}
	if rc.err != nil {
		return Recorded{}, rc.err
	}
	head, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		rc.t.Error(err)
		return Recorded{}, err
	}
	r := &knowledge.Record{
		ID:        knowledge.NewID(),
		Status:    knowledge.StatusConfirmed,
		Confirmed: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		Anchors: []knowledge.Anchor{{
			Path: path, Start: start, End: end,
			Fingerprint: knowledge.Fingerprint(lines[start-1 : end]),
			Commit:      strings.TrimSpace(string(head)),
		}},
		Body: reason + "quoted",
	}
	file, err := (&knowledge.Store{Root: root}).Save(r)
	if err != nil {
		return Recorded{}, err
	}
	return Recorded{ID: r.ID, File: "\x1b[31m" + file, Notes: []string{"a \x1b[31mnote"}}, nil
}

func (rc *recorder) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-rc.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no record was started")
	}
}

func (rc *recorder) questions() []string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]string(nil), rc.asked...)
}

// recordParams asks for buffer lines first-last (1-based), as an editor
// selection of whole lines that ends at the start of the next line.
func recordRange(uri string, first, last int, reason string) map[string]any {
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range": map[string]any{
			"start": map[string]any{"line": first - 1, "character": 0},
			"end":   map[string]any{"line": last, "character": 0},
		},
		"reason": reason,
	}
}

func recordedOf(t *testing.T, r response) Recorded {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("warum/record: %+v", r.Error)
	}
	var res Recorded
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestARecordIsMadeForTheSavedLinesOfTheSelectionAndShownBeforeTheAnswer(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))
	// The stub names its file with control characters, which the answer
	// must not carry, except percent-encoded in the URI.
	// Two unsaved lines above: buffer lines 5-8 are saved lines 3-6.
	c.change(b.uri, edited(func(l []string) []string {
		return append([]string{"// new", "// lines"}, l...)
	}))

	got := recordedOf(t, c.request("warum/record", recordRange(b.uri, 5, 8, "Sums per item.")))
	if got.ID == "" || !strings.HasSuffix(got.File, got.ID+".md") || got.URI != uriFromPath(filepath.Join(b.repo.Dir, "\x1b[31m.warum", got.ID+".md")) {
		t.Errorf("recorded %+v", got)
	}
	if strings.ContainsRune(got.File, '\x1b') || len(got.Notes) != 1 || strings.ContainsRune(got.Notes[0], '\x1b') {
		t.Errorf("file %q, notes %q, want them without control characters", got.File, got.Notes)
	}
	if q := rc.questions(); len(q) != 1 || q[0] != "tax.go:3-6 Sums per item." {
		t.Errorf("asked %v", q)
	}
	// The new hint arrived before the answer, on the buffer's lines.
	if got := severities(c.diags[b.uri]); !strings.Contains(got, "4@5-8") {
		t.Errorf("diagnostics = %q, want the new hint on lines 5-8", got)
	}
}

func TestASelectionEndingInsideALineKeepsThatLine(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)

	p := recordRange(b.uri, 3, 3, "")
	p["range"].(map[string]any)["end"] = map[string]any{"line": 3, "character": 4}
	recordedOf(t, c.request("warum/record", p))
	// A cursor without a selection is its line.
	p = recordRange(b.uri, 6, 6, "")
	p["range"].(map[string]any)["end"] = map[string]any{"line": 5, "character": 0}
	recordedOf(t, c.request("warum/record", p))
	if q := rc.questions(); len(q) != 2 || q[0] != "tax.go:3-4 " || q[1] != "tax.go:6-6 " {
		t.Errorf("asked %v, want lines 3-4 and 6", q)
	}
}

func TestRecordRefusesSelectionsWithUnsavedLinesAndRecordsNothing(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)
	c.open(b.uri, text(taxLines))

	for name, buf := range map[string]string{
		"an edited line": edited(func(l []string) []string { l[4] = "\tfor range items {}"; return l }),
		"a deleted line": edited(func(l []string) []string { return append(l[:3], l[4:]...) }),
		"an added line":  edited(func(l []string) []string { return append(l[:4], append([]string{"\t// added"}, l[4:]...)...) }),
	} {
		c.change(b.uri, buf)
		r := c.request("warum/record", recordRange(b.uri, 3, 6, "x"))
		if r.Error == nil || r.Error.Code != codeRequestFailed || !strings.Contains(r.Error.Message, "unsaved") {
			t.Errorf("%s: %+v, want a refusal", name, r)
		}
	}
	if q := rc.questions(); len(q) != 0 {
		t.Errorf("recorded %v, want nothing", q)
	}
}

func TestRecordRefusesMalformedRangesAndHugeReasons(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)

	backwards := recordRange(b.uri, 5, 5, "")
	backwards["range"].(map[string]any)["end"] = map[string]any{"line": 3, "character": 3}
	for name, tc := range map[string]struct {
		p    map[string]any
		code int
	}{
		"backwards":       {backwards, codeInvalidParams},
		"past the end":    {recordRange(b.uri, 6, len(taxLines)+1, ""), codeInvalidParams},
		"too many lines":  {recordRange(b.uri, 1, knowledge.MaxAnchorLines+1, ""), codeRequestFailed},
		"too long reason": {recordRange(b.uri, 3, 4, strings.Repeat("x", maxReason+1)), codeInvalidParams},
		"outside":         {recordRange(uriFromPath(filepath.Join(t.TempDir(), "a.go")), 1, 1, ""), codeRequestFailed},
	} {
		if r := c.request("warum/record", tc.p); r.Error == nil || r.Error.Code != tc.code {
			t.Errorf("%s: %+v, want code %d", name, r, tc.code)
		}
	}
	if q := rc.questions(); len(q) != 0 {
		t.Errorf("recorded %v, want nothing", q)
	}
	recordedOf(t, c.request("warum/record", recordRange(b.uri, 3, 4, strings.Repeat("x", maxReason))))
}

func TestACancelledRecordSaysSo(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t, wait: make(chan struct{}), started: make(chan struct{}, 1)}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)

	id := c.ask("warum/record", recordRange(b.uri, 3, 4, ""))
	rc.waitStarted(t)
	if r := c.request("warum/record", recordRange(b.uri, 3, 4, "")); r.Error == nil || r.Error.Code != codeRequestFailed {
		t.Errorf("a second record meanwhile: %+v, want a refusal", r)
	}
	c.notify("$/cancelRequest", map[string]any{"id": id})
	if r := c.await(id, "warum/record"); r.Error == nil || r.Error.Code != codeCancelled {
		t.Errorf("cancelled record: %+v, want the cancelled error", r)
	}
	rc.wait, rc.started = nil, nil
	recordedOf(t, c.request("warum/record", recordRange(b.uri, 3, 4, "")))
}

func TestAFailedRecordReportsTheErrorWithoutControlCharacters(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	rc := &recorder{t: t, err: errors.New("no \x1b[31mhistory")}
	c := start(t, &Server{Record: rc.record})
	c.initialize(b.repo.Dir)

	r := c.request("warum/record", recordRange(b.uri, 3, 4, ""))
	if r.Error == nil || r.Error.Code != codeRequestFailed || strings.ContainsRune(r.Error.Message, '\x1b') || !strings.Contains(r.Error.Message, "history") {
		t.Errorf("failed record: %+v", r.Error)
	}
	if entries, _ := os.ReadDir(filepath.Join(b.repo.Dir, ".warum")); len(entries) != 1 {
		t.Errorf("records %v, want only the first", entries)
	}
}

func TestWithoutARecorderTheServerDoesNotOfferRecording(t *testing.T) {
	b := newBilling(t, "Rounded per line item.")
	for _, s := range []*Server{{}, {Record: (&recorder{t: t}).record}} {
		c := start(t, s)
		r := c.request("initialize", map[string]any{"workspaceFolders": []map[string]string{{"uri": uriFromPath(b.repo.Dir)}}, "capabilities": map[string]any{}})
		want := `"warumRecord":` + strconv.FormatBool(s.Record != nil)
		if !strings.Contains(string(r.Result), want) {
			t.Errorf("capabilities: %s, want %s", r.Result, want)
		}
	}
	c := start(t, &Server{})
	c.initialize(b.repo.Dir)
	if r := c.request("warum/record", recordRange(b.uri, 3, 4, "")); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("warum/record without a recorder: %+v", r)
	}
}
