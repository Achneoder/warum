package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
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
