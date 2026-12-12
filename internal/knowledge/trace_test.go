package knowledge

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Achneoder/warum/internal/history"
)

// failingSource has a file but cannot diff.
type failingSource struct{ err error }

func (f failingSource) Lines(string) ([]string, bool) { return []string{"a();", "  x++;"}, true }
func (f failingSource) Changes(context.Context, string) ([]history.FileDiff, error) {
	return nil, f.err
}

func TestTraceFallsBackToContentOnlyWhenTheCommitIsMissing(t *testing.T) {
	a := Anchor{Path: "f.ts", Start: 2, End: 2, Fingerprint: Fingerprint([]string{"  x++;"}), Commit: "0123456789012345678901234567890123456789"}
	ctx := context.Background()
	missing := failingSource{fmt.Errorf("%w: x", history.ErrUnknownCommit)}
	if got := Trace(ctx, a, missing); got.State != Current {
		t.Errorf("commit missing: %+v, want found by content", got)
	}
	// Any other failure must not let an equal line stand in.
	if got := Trace(ctx, a, failingSource{errors.New("diff too large")}); got.State != Lost {
		t.Errorf("diff failed: %+v, want Lost", got)
	}
}
