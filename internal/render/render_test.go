package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/story"
	"github.com/Achneoder/warum/internal/trace"
)

func sample() *story.Story {
	return &story.Story{
		Path: "src/billing.ts", Line: 42, Content: "\treturn round(total);",
		Origin: &story.Origin{Commit: "0123456789abcdef", Subject: "fix: round per line", Author: "Ada",
			Date: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), Path: "src/old.ts", Line: 7},
		Skipped:     []trace.Skipped{{SHA: "fedcba9876543210", Subject: "style: prettier", Reason: "reformatted"}},
		PullRequest: &forge.PullRequest{Number: 412, Title: "Round", State: "merged", Author: "ada", URL: "https://x/pull/412", Body: "<!-- template -->\nBecause the tax authority says so."},
		Discussion: []story.Thread{{Match: "on this line", Comments: []forge.ReviewComment{
			{Author: "bob", Body: "why per line?", URL: "https://x/c/1"},
			{Author: "ada", Body: "see #398"},
		}}},
		Issues: []story.LinkedIssue{
			{Issue: forge.Issue{Number: 398, Title: "Off by a cent", State: "closed", URL: "https://x/398", Body: "Audit failed."}, Closes: true},
			{Issue: forge.Issue{Number: 12, Title: "Epic", State: "open"}},
		},
		Notes: []string{"something to know"},
	}
}

func TestTextTellsTheWholeStory(t *testing.T) {
	var buf bytes.Buffer
	if err := Text(&buf, sample(), Options{}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"src/billing.ts:42\n    return round(total);",
		"Introduced in 0123456789 as src/old.ts:7 · 2026-03-04 · Ada",
		"Looked past 1 cosmetic commit\n    fedcba9876  style: prettier (reformatted)",
		"Pull request #412 · merged · @ada",
		"    Because the tax authority says so.",
		"Review discussion on this line\n    @bob: why per line?\n    @ada: see #398\n    https://x/c/1",
		"Resolves issue #398 · closed",
		"Mentioned\n    #12    Epic (issue open)",
		"Note: something to know",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "template") {
		t.Error("HTML comments from PR templates must not be printed")
	}
	if strings.Contains(out, "Audit failed") == false {
		t.Error("the resolved issue's description should be shown")
	}
}

func TestExcerptCutsLongTextUnlessFull(t *testing.T) {
	long := strings.Repeat("line\n", 20)
	if got := excerpt(long, 3, false); got != "line\nline\nline\n…" {
		t.Errorf("excerpt = %q", got)
	}
	if got := excerpt(long, 3, true); strings.Count(got, "line") != 20 {
		t.Errorf("full excerpt lost lines: %q", got)
	}
	if got := excerpt("a\r\n\r\n\r\n\r\nb  ", 10, false); got != "a\n\nb" {
		t.Errorf("cleanup = %q", got)
	}
}

func TestWrapKeepsIndentationAndMarkers(t *testing.T) {
	got := wrap("  - "+strings.Repeat("word ", 10), 20)
	if len(got) < 2 || !strings.HasPrefix(got[0], "  - word") || !strings.HasPrefix(got[1], "    word") {
		t.Errorf("wrap = %q", got)
	}
	got = wrap("> "+strings.Repeat("quoted ", 6), 20)
	for _, l := range got {
		if !strings.HasPrefix(l, "> ") || len([]rune(l)) > 20 {
			t.Errorf("quote line %q", l)
		}
	}
}

func TestJSONIsMachineReadable(t *testing.T) {
	var buf bytes.Buffer
	if err := JSON(&buf, sample()); err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	issues := back["issues"].([]any)
	if first := issues[0].(map[string]any); first["number"] != float64(398) || first["closes"] != true {
		t.Errorf("issue json = %v", first)
	}
}

func TestTerminalOutputIsSanitized(t *testing.T) {
	s := sample()
	s.PullRequest.Title = "Round\x1b[2J\x1b]52;c;ZXZpbA==\x07 totals"
	s.PullRequest.Body = "line one\u202eevil\u202c\r\nline two\x9b"
	s.Recorded = []story.Recorded{{ID: "abcdefgh", Reason: "ok\x1b[31m red"}}
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, bad := range []rune{0x1b, 0x07, 0x9b, 0x202e, 0x202c, '\r'} {
		if strings.ContainsRune(out, bad) {
			t.Errorf("output contains %U", bad)
		}
	}
	if !strings.Contains(out, "Round[2J]52;c;ZXZpbA== totals") || !strings.Contains(out, "line oneevil") {
		t.Errorf("visible text should survive:\n%s", out)
	}
}

func TestSanitizeTextKeepsLineBreaks(t *testing.T) {
	if got := SanitizeText("a\x1b[0m\nb\r\nc"); got != "a[0m\nb\nc" {
		t.Errorf("got %q", got)
	}
}

func TestRecordedReasonsComeFirstAndFlagChangedCode(t *testing.T) {
	s := sample()
	s.Recorded = []story.Recorded{{ID: "abcdefgh", State: knowledge.Changed, Confirmed: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Reason: "Because.", Sources: []string{"https://x/1"}}}
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	rec := strings.Index(out, "Recorded reason · abcdefgh · confirmed 2026-01-02 · the code changed since")
	if rec < 0 || rec > strings.Index(out, "Introduced in") {
		t.Errorf("recorded reason missing or not first:\n%s", out)
	}
}

func TestSanitizeTurnsUnicodeLineSeparatorsIntoSpaces(t *testing.T) {
	// Some terminals break lines at U+2028/U+2029, which would let quoted
	// text start a line that looks like warum's own output.
	if got := Sanitize("a\u2028Recorded reason\u2029b"); got != "a Recorded reason b" {
		t.Errorf("got %q", got)
	}
}

func TestTheStoryOfAnIntegratedPullRequestNamesTheOneThatIntegratedIt(t *testing.T) {
	s := sample()
	s.IntegratedBy = &forge.PullRequest{Number: 500, Title: "Integrate\x1b[2J billing", State: "merged", URL: "https://x/pull/500"}
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if want := "Integrated by #500 · merged\n    Integrate[2J billing\n    https://x/pull/500\n"; !strings.Contains(out, want) {
		t.Errorf("missing %q in:\n%s", want, out)
	}
	if strings.Index(out, "Pull request #412") > strings.Index(out, "Integrated by") {
		t.Errorf("the integrating pull request should follow the one that brought the line:\n%s", out)
	}
	buf.Reset()
	if err := JSON(&buf, s); err != nil {
		t.Fatal(err)
	}
	var back struct {
		IntegratedBy struct{ Number int } `json:"integrated_by"`
	}
	if err := json.Unmarshal(buf.Bytes(), &back); err != nil || back.IntegratedBy.Number != 500 {
		t.Errorf("integrated_by = %+v, %v", back.IntegratedBy, err)
	}
	buf.Reset()
	if err := JSON(&buf, sample()); err != nil || strings.Contains(buf.String(), "integrated_by") {
		t.Errorf("a story without an integrating pull request should not name one: %s", buf.String())
	}
}

func TestTheCommitThatAddedTheLineToAnIntegrationBranchIsToldInsteadOfTheBranchesMessage(t *testing.T) {
	s := sample()
	s.Origin.Body = "* feat: invoices\n\n* fix: round per line"
	s.IntegratedBy = &forge.PullRequest{Number: 500, Title: "Integrate billing", State: "merged"}
	s.BranchCommit = &story.BranchCommit{Commit: "abcdef0123456789", Subject: "fix: round per line (#412)", Body: "Rounds each line.\n\nSigned-off-by: Ada <a@x>",
		Author: "Grace", Date: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)}
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	want := "Added to the integration branch in abcdef0123 · 2026-03-01 · Grace\n    fix: round per line (#412)\n\n    Rounds each line.\n\n"
	if !strings.Contains(out, want) || strings.Contains(out, "Signed-off-by") {
		t.Errorf("missing %q in:\n%s", want, out)
	}
	if strings.Contains(out, "feat: invoices") || !strings.Contains(out, "the rest of its message is about the whole integration branch") {
		t.Errorf("the branch's message should be left out, and said so:\n%s", out)
	}
	if i, j := strings.Index(out, "Introduced in"), strings.Index(out, "Added to the integration branch"); i > j {
		t.Errorf("the commit in this history comes first:\n%s", out)
	}
	buf.Reset()
	if err := Text(&buf, s, Options{Full: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "feat: invoices") || strings.Contains(buf.String(), "the rest of its message") {
		t.Errorf("--full should show the branch's message:\n%s", buf.String())
	}
}

func TestAnIntegrationBranchsMessageIsLeftOutAlsoWithoutTheCommitThatAddedTheLine(t *testing.T) {
	s := sample()
	s.Origin.Body = "* feat: invoices"
	s.IntegratedBy = &forge.PullRequest{Number: 500, Title: "Integrate billing", State: "merged"}
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); strings.Contains(out, "feat: invoices") || strings.Contains(out, "Added to the integration branch") {
		t.Errorf("got:\n%s", out)
	}
	s.Origin.Body = ""
	s.BranchCommit = &story.BranchCommit{Commit: "abcdef0123456789", Subject: "fix: round"}
	buf.Reset()
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); strings.Contains(out, "the rest of its message") || !strings.Contains(out, "Added to the integration branch in abcdef0123\n") {
		t.Errorf("a commit without a body has nothing left out, and one without date or author says none:\n%s", out)
	}
}

func TestACommitOfAnotherBranchIsNoReasonToLeaveTheMessageOut(t *testing.T) {
	s := sample()
	s.Origin.Body = "Because the tax authority says so."
	var buf bytes.Buffer
	if err := Text(&buf, s, Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Because the tax authority says so.") {
		t.Errorf("got:\n%s", buf.String())
	}
}
