package knowledge

import (
	"strings"
	"testing"
)

func TestFollowMapsAnAnchorIntoAnEditedBuffer(t *testing.T) {
	saved := []string{
		"package tax",                // 1
		"",                           // 2
		"func total(items []Item) {", // 3
		"\tsum := 0",                 // 4
		"\t// rounded per item",      // 5  anchored
		"\tsum += round(item)",       // 6  anchored
		"\treturn sum",               // 7
		"}",                          // 8
	}
	anchored := Location{State: Current, Path: "tax.go", Start: 5, End: 6}
	fp := Fingerprint(saved[4:6])

	edit := func(f func(l []string) []string) []string {
		return f(append([]string(nil), saved...))
	}
	tests := []struct {
		name   string
		loc    Location
		edited []string
		want   Location
	}{
		{
			name:   "an unchanged buffer keeps the place",
			loc:    anchored,
			edited: saved,
			want:   anchored,
		},
		{
			name:   "lines inserted above shift the place",
			loc:    anchored,
			edited: edit(func(l []string) []string { return append(l[:2], append([]string{"// a", "// b"}, l[2:]...)...) }),
			want:   Location{State: Current, Path: "tax.go", Start: 7, End: 8},
		},
		{
			name:   "an edit below leaves the place alone",
			loc:    anchored,
			edited: edit(func(l []string) []string { l[6] = "\treturn sum * 2"; return l }),
			want:   anchored,
		},
		{
			name:   "an edit of an anchored line is reported as changed",
			loc:    anchored,
			edited: edit(func(l []string) []string { l[5] = "\tsum += item"; return l }),
			want:   Location{State: Changed, Path: "tax.go", Start: 5, End: 6},
		},
		{
			name:   "reformatting anchored lines does not count as an edit",
			loc:    anchored,
			edited: edit(func(l []string) []string { l[5] = "    sum += round( item )"; return l }),
			want:   anchored,
		},
		{
			name:   "deleting the anchored lines reports them lost where they were",
			loc:    anchored,
			edited: edit(func(l []string) []string { return append(l[:4], l[6:]...) }),
			want:   Location{State: Lost, AtPath: "tax.go", At: 5},
		},
		{
			name:   "deleting one of the anchored lines is an edit of the rest",
			loc:    anchored,
			edited: edit(func(l []string) []string { return append(l[:5], l[6:]...) }),
			want:   Location{State: Changed, Path: "tax.go", Start: 5, End: 5},
		},
		{
			name: "edits on both sides find the untouched lines again",
			loc:  anchored,
			edited: edit(func(l []string) []string {
				l[3] = "\tsum := 0.0"
				l[6] = "\treturn sum, nil"
				return l
			}),
			want: anchored,
		},
		{
			name: "a block moved within the edited region is found at its new place",
			loc:  anchored,
			edited: edit(func(l []string) []string {
				return []string{l[0], l[1], l[2], l[3], l[6], "\t// later", l[4], l[5], l[7]}
			}),
			want: Location{State: Current, Path: "tax.go", Start: 7, End: 8},
		},
		{
			name:   "a reason already stale stays stale when the buffer does not touch it",
			loc:    Location{State: Changed, Path: "tax.go", Start: 5, End: 6},
			edited: edit(func(l []string) []string { return append([]string{"// header"}, l...) }),
			want:   Location{State: Changed, Path: "tax.go", Start: 6, End: 7},
		},
		{
			name:   "a stale reason is not declared current by its old fingerprint",
			loc:    Location{State: Changed, Path: "tax.go", Start: 5, End: 6},
			edited: edit(func(l []string) []string { l[4] = "\t// rounded per item!"; return l }),
			want:   Location{State: Changed, Path: "tax.go", Start: 5, End: 6},
		},
		{
			name:   "a lost location stays lost",
			loc:    Location{State: Lost},
			edited: saved,
			want:   Location{State: Lost},
		},
		{
			name:   "a location outside the saved file is left alone",
			loc:    Location{State: Current, Path: "tax.go", Start: 8, End: 9},
			edited: saved[:3],
			want:   Location{State: Current, Path: "tax.go", Start: 8, End: 9},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Follow(saved, tc.edited, tc.loc, fp); got != tc.want {
				t.Errorf("Follow = %+v, want %+v\nedited:\n%s", got, tc.want, strings.Join(tc.edited, "\n"))
			}
		})
	}
}

func TestFollowDoesNotLetAnUntouchedCopyHideAnEdit(t *testing.T) {
	saved := []string{"a", "guard()", "b", "c", "guard()", "d"}
	fp := Fingerprint([]string{"guard()"})
	edited := []string{"a", "b", "c", "guard()", "d"} // the first guard() deleted

	got := Follow(saved, edited, Location{State: Current, Path: "f", Start: 2, End: 2}, fp)
	if got.State != Lost || got.At != 2 {
		t.Errorf("deleting the anchored copy: got %+v, want lost before line 2", got)
	}
	// The other copy is not anchored and shifts like any line.
	got = Follow(saved, edited, Location{State: Current, Path: "f", Start: 5, End: 5}, fp)
	if got != (Location{State: Current, Path: "f", Start: 4, End: 4}) {
		t.Errorf("the untouched copy: got %+v, want current at line 4", got)
	}
}

func TestFollowKeepsAnAnchorCurrentWhenACopyIsPastedNextToIt(t *testing.T) {
	saved := []string{"x", "keep()", "y"}
	fp := Fingerprint([]string{"keep()"})
	edited := []string{"x2", "keep()", "y2", "keep()", "y"} // edits around it, a copy pasted below

	// Either copy may be taken for the anchored line: both are unchanged.
	got := Follow(saved, edited, Location{State: Current, Path: "f", Start: 2, End: 2}, fp)
	if got.State != Current || edited[got.Start-1] != "keep()" || got.End != got.Start {
		t.Errorf("got %+v, want current at a copy of the line", got)
	}
}

func TestFollowDoesNotLetACopyHideADeletionWhenTheBufferHasOtherEdits(t *testing.T) {
	saved := []string{"a", "guard()", "b", "c", "guard()", "d"}
	edited := []string{"a", "b", "c", "guard()", "d2"} // first guard() deleted, d edited
	got := Follow(saved, edited, Location{State: Current, Path: "f", Start: 2, End: 2}, Fingerprint([]string{"guard()"}))
	if got.State != Lost || got.At != 2 {
		t.Errorf("got %+v, want lost before line 2", got)
	}
}

func TestFollowKeepsAnEditedAnchorToItsOwnLines(t *testing.T) {
	saved := []string{"a", "x := 1", "y := 2", "b", "c", "d", "e"}
	edited := []string{"a", "x := 10", "y := 2", "b", "c", "d", "e2"} // two separate edits
	got := Follow(saved, edited, Location{State: Current, Path: "f", Start: 2, End: 3}, Fingerprint(saved[1:3]))
	if got != (Location{State: Changed, Path: "f", Start: 2, End: 3}) {
		t.Errorf("got %+v, want changed at 2-3 only", got)
	}
}

func TestFollowTreatsRewrappingAsUnchanged(t *testing.T) {
	saved := []string{"func f() {", "\tcall(a, b)", "}"}
	edited := []string{"func f() {", "\tcall(", "\t\ta,", "\t\tb,", "\t)", "}"}
	got := Follow(saved, edited, Location{State: Current, Path: "f", Start: 2, End: 2}, Fingerprint(saved[1:2]))
	if got != (Location{State: Current, Path: "f", Start: 2, End: 5}) {
		t.Errorf("got %+v, want current at 2-5", got)
	}
	// Rewrapped and then left alone: still current.
	again := Follow(edited, edited, got, Fingerprint(saved[1:2]))
	if again != got {
		t.Errorf("untouched rewrapped lines: got %+v, want %+v", again, got)
	}
}

func TestFollowMapsWhereDeletedLinesWere(t *testing.T) {
	saved := []string{"a", "b", "c"}
	lost := Location{State: Lost, AtPath: "f", At: 2}
	if got := Follow(saved, []string{"new", "a", "b", "c"}, lost, ""); got.At != 3 {
		t.Errorf("after an insertion above: at %d, want 3", got.At)
	}
	if got := Follow(saved, []string{"a", "c"}, lost, ""); got.At != 2 {
		t.Errorf("after deleting the line there: at %d, want 2", got.At)
	}
	if got := Follow(saved, saved, Location{State: Lost, AtPath: "f", At: 4}, ""); got.At != 4 {
		t.Errorf("at the end: at %d, want 4", got.At)
	}
}

func TestBecameFollowsReviewedLinesToWhatTheFixLeftOfThem(t *testing.T) {
	before := []string{
		"package tax",          // 1
		"",                     // 2
		"func total() int {",   // 3
		"\tsum := 0",           // 4  reviewed
		"\tsum += round(item)", // 5  reviewed
		"\treturn sum",         // 6
		"}",                    // 7
	}
	reviewed := Location{Path: "tax.go", Start: 4, End: 5}
	edit := func(f func(l []string) []string) []string {
		return f(append([]string(nil), before...))
	}
	tests := []struct {
		name  string
		after []string
		want  Location
		ok    bool
	}{
		{
			name:  "untouched lines are current and shift with lines above",
			after: edit(func(l []string) []string { return append(l[:2], append([]string{"import \"math\"", ""}, l[2:]...)...) }),
			want:  Location{State: Current, Path: "tax.go", Start: 6, End: 7},
			ok:    true,
		},
		{
			name: "rewritten lines are changed and widened to the new lines",
			after: edit(func(l []string) []string {
				return append(l[:4], append([]string{"\tfor _, item := range items {", "\t\tsum += round(item)", "\t}"}, l[5:]...)...)
			}),
			want: Location{State: Changed, Path: "tax.go", Start: 4, End: 7},
			ok:   true,
		},
		{
			name:  "deleted lines are not followed",
			after: edit(func(l []string) []string { return append(l[:3], l[5:]...) }),
			ok:    false,
		},
		{
			name: "a rewrite too large to point at is not followed",
			after: edit(func(l []string) []string {
				grown := make([]string, MaxAnchorLines+5)
				for i := range grown {
					grown[i] = "\t// filler " + strings.Repeat("x", i)
				}
				return append(l[:3], append(grown, l[5:]...)...)
			}),
			ok: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Became(before, tt.after, reviewed)
			if ok != tt.ok || (ok && got != tt.want) {
				t.Errorf("Became = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
	for _, bad := range []Location{{Path: "tax.go", Start: 0, End: 1}, {Path: "tax.go", Start: 3, End: 2}, {Path: "tax.go", Start: 6, End: 8}} {
		if got, ok := Became(before, before, bad); ok {
			t.Errorf("Became(%+v) = %+v on lines the file does not have", bad, got)
		}
	}
}

func TestSavedLineFindsTheBufferLineInTheSavedFile(t *testing.T) {
	saved := []string{"a", "b", "c", "d"}
	edited := []string{"new", "a", "b", "B2", "d", "tail"}
	for _, tc := range []struct {
		line, want int
		ok         bool
	}{
		{1, 0, false}, // inserted above everything
		{2, 1, true},
		{3, 2, true},
		{4, 0, false}, // "c" edited to "B2"
		{5, 4, true},
		{6, 0, false}, // appended
		{0, 0, false},
		{7, 0, false}, // past the end of the buffer
	} {
		got, ok := SavedLine(saved, edited, tc.line)
		if got != tc.want || ok != tc.ok {
			t.Errorf("SavedLine(%d) = %d, %v; want %d, %v", tc.line, got, ok, tc.want, tc.ok)
		}
	}
	if got, ok := SavedLine(saved, saved, 3); got != 3 || !ok {
		t.Errorf("unchanged buffer: SavedLine(3) = %d, %v; want 3, true", got, ok)
	}
}

func TestSavedLinesNeedsEveryLineUnchangedAndTogether(t *testing.T) {
	saved := []string{"a", "b", "c", "d", "e"}
	edited := []string{"new", "a", "b", "d", "e"} // "c" deleted, a line added above
	for _, tc := range []struct {
		first, last, want int
		ok                bool
	}{
		{2, 3, 1, true},  // a b
		{4, 5, 4, true},  // d e
		{3, 4, 0, false}, // b d: apart in the saved file
		{1, 2, 0, false}, // starts on the added line
		{2, 6, 0, false}, // past the end
		{3, 2, 0, false}, // backwards
	} {
		got, ok := SavedLines(saved, edited, tc.first, tc.last)
		if got != tc.want || ok != tc.ok {
			t.Errorf("SavedLines(%d, %d) = %d, %v; want %d, %v", tc.first, tc.last, got, ok, tc.want, tc.ok)
		}
	}
}
