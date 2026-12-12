package knowledge

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/Achneoder/warum/internal/history"
)

// LoadAt reads the records as they were at commit, with the same checks as
// Store.Load: symbolic links, oversized and malformed files are invalid.
func LoadAt(ctx context.Context, g *history.Git, commit string) ([]*Record, []Invalid, error) {
	entries, err := g.ListDir(ctx, commit, Dir)
	if err != nil {
		return nil, nil, err
	}
	var (
		records []*Record
		invalid []Invalid
	)
	for _, e := range entries {
		name := path.Base(e.Path)
		// ListDir does not descend; checking the directory anyway keeps
		// this independent of how it lists.
		if path.Dir(e.Path) != Dir || !isRecordName(name) {
			continue
		}
		if len(records)+len(invalid) >= maxRecords {
			invalid = append(invalid, Invalid{File: e.Path, Err: fmt.Errorf("more than %d records; the rest are ignored", maxRecords)})
			break
		}
		if e.Mode != "100644" && e.Mode != "100755" {
			invalid = append(invalid, Invalid{File: e.Path, Err: errors.New("not a regular file")})
			continue
		}
		data, err := g.ReadFile(ctx, commit, e.Path, maxRecordSize)
		if err != nil {
			invalid = append(invalid, Invalid{File: e.Path, Err: err})
			continue
		}
		r, err := parseFile(name, data)
		if err != nil {
			invalid = append(invalid, Invalid{File: e.Path, Err: err})
			continue
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return records, invalid, nil
}

// RevSource is a Source reading files as they are at a commit or in the
// staging area (history.Index).
type RevSource struct {
	Git *history.Git
	Rev string

	mu    sync.Mutex
	diffs map[string][]history.FileDiff
}

// Lines implements Source.
func (s *RevSource) Lines(p string) ([]string, bool) {
	if !ValidPath(p) {
		return nil, false
	}
	// Like the work tree, only regular files: a symbolic link's blob is
	// its target text, which could repeat the code it replaced.
	ctx := context.Background()
	if mode, err := s.Git.FileMode(ctx, s.Rev, p); err != nil || mode != "100644" && mode != "100755" {
		return nil, false
	}
	data, err := s.Git.ReadFile(ctx, s.Rev, p, maxFileSize)
	if err != nil {
		return nil, false
	}
	return splitLines(string(data)), true
}

// Changes implements Source. Results are kept, because many anchors share
// the commit they were recorded at.
func (s *RevSource) Changes(ctx context.Context, commit string) ([]history.FileDiff, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.diffs[commit]; ok {
		return d, nil
	}
	d, err := s.Git.Diff(ctx, commit, s.Rev) // fails for history.Index: lines are not followed there
	if err != nil {
		return nil, err
	}
	if s.diffs == nil {
		s.diffs = map[string][]history.FileDiff{}
	}
	s.diffs[commit] = d
	return d, nil
}

func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
