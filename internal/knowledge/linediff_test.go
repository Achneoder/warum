package knowledge

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/history"
)

// apply rebuilds the new lines from the old ones and the hunks, checking
// git's conventions for where pure insertions and deletions sit.
func apply(t *testing.T, a []string, hunks []history.Hunk) []string {
	t.Helper()
	var out []string
	next := 1 // next old line to copy
	for _, h := range hunks {
		first := h.OldStart // first old line the hunk replaces
		if h.OldLines == 0 {
			first++ // inserts after OldStart
		}
		if first < next {
			t.Fatalf("hunks overlap or are out of order: %+v", hunks)
		}
		out = append(out, a[next-1:first-1]...)
		if !reflect.DeepEqual(a[first-1:first-1+h.OldLines], h.Removed) && h.OldLines > 0 {
			t.Fatalf("hunk %+v does not remove the old lines %q", h, a[first-1:first-1+h.OldLines])
		}
		wantNew := len(out) + 1
		if h.NewLines == 0 {
			wantNew = len(out)
		}
		if h.NewStart != wantNew {
			t.Fatalf("hunk %+v: NewStart %d, want %d", h, h.NewStart, wantNew)
		}
		out = append(out, h.Added...)
		next = first + h.OldLines
	}
	return append(out, a[next-1:]...)
}

func TestDiffLinesRebuildsTheNewVersion(t *testing.T) {
	rng := rand.New(rand.NewSource(1)) //nolint:gosec // reproducible test input
	words := []string{"a", "b", "c", "d", "e"}
	gen := func(n int) []string {
		l := make([]string, n)
		for i := range l {
			l[i] = words[rng.Intn(len(words))]
		}
		return l
	}
	for i := 0; i < 2000; i++ {
		a, b := gen(rng.Intn(12)), gen(rng.Intn(12))
		got := apply(t, a, diffLines(a, b))
		if strings.Join(got, ",") != strings.Join(b, ",") {
			t.Fatalf("diffLines(%q, %q) rebuilds %q", a, b, got)
		}
	}
}

func TestDiffLinesFindsSeparateEdits(t *testing.T) {
	a := []string{"a", "guard()", "b", "c", "guard()", "d"}
	b := []string{"a", "b", "c", "guard()", "d2"}
	got := diffLines(a, b)
	want := []history.Hunk{
		{OldStart: 2, OldLines: 1, NewStart: 1, NewLines: 0, Removed: []string{"guard()"}, Added: []string{}},
		{OldStart: 6, OldLines: 1, NewStart: 5, NewLines: 1, Removed: []string{"d"}, Added: []string{"d2"}},
	}
	if len(got) != 2 || got[0].OldStart != 2 || got[0].NewLines != 0 || got[1].OldStart != 6 || got[1].Added[0] != "d2" {
		t.Errorf("diffLines = %+v, want %+v", got, want)
	}
}

func TestDiffLinesFallsBackToOneHunkForLargeRewrites(t *testing.T) {
	var a, b []string
	for i := 0; i < 3*maxEdits; i++ {
		a = append(a, "old", "same")
		b = append(b, "new", "same")
	}
	a = append([]string{"top"}, a...)
	b = append([]string{"top"}, b...)
	got := diffLines(a, b)
	if len(got) != 1 || got[0].OldStart != 2 || got[0].OldLines != len(a)-2 {
		t.Fatalf("want one hunk between the common ends, got %d hunks", len(got))
	}
	if r := apply(t, a, got); strings.Join(r, "\n") != strings.Join(b, "\n") {
		t.Error("the fallback hunk does not rebuild the new version")
	}
}
