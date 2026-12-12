package lsp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
)

// maxDocument bounds the documents the server looks at, as the CLI bounds
// the files it searches for anchors.
const maxDocument = 8 << 20

// repo is one repository of the workspace with its anchors resolved
// against the files on disk.
type repo struct {
	git     *history.Git
	store   *knowledge.Store
	stamp   string
	checked time.Time
	index   string // path of the git index, once known
	matches []knowledge.Match
}

func newRepo(g *history.Git) *repo {
	return &repo{git: g, store: &knowledge.Store{Root: g.Root, Git: g}}
}

// document is a file open in the editor.
type document struct {
	uri   string
	repo  *repo
	path  string // slash-separated, relative to the repository root
	lines []string
	// tooLarge documents get no diagnostics or hovers.
	tooLarge bool
}

func (s *Server) didOpen(ctx context.Context, p didOpenParams) {
	d := s.document(p.TextDocument.URI)
	if d == nil {
		return
	}
	d.setText(p.TextDocument.Text)
	s.docs[d.uri] = d
	s.refresh(ctx, d.repo, true)
	s.publish(d)
}

func (s *Server) didChange(ctx context.Context, p didChangeParams) {
	d := s.docs[p.TextDocument.URI]
	if d == nil || len(p.ContentChanges) == 0 {
		return
	}
	last := p.ContentChanges[len(p.ContentChanges)-1]
	if last.Range != nil {
		return // incremental changes were not asked for
	}
	d.setText(last.Text)
	if s.refresh(ctx, d.repo, false) {
		s.publishRepo(d.repo)
		return
	}
	s.publish(d)
}

func (s *Server) didSave(ctx context.Context, p documentParams) {
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		// A save of a file that is not open here, e.g. a record: still a
		// reason to look again.
		s.refreshAll(ctx)
		return
	}
	s.refresh(ctx, d.repo, true)
	s.publishRepo(d.repo)
}

func (s *Server) didClose(p documentParams) {
	if d := s.docs[p.TextDocument.URI]; d != nil {
		delete(s.docs, d.uri)
		s.notify("textDocument/publishDiagnostics", map[string]any{"uri": d.uri, "diagnostics": []diagnostic{}})
	}
}

func (s *Server) refreshAll(ctx context.Context) {
	for _, r := range s.repos {
		s.refresh(ctx, r, true)
		s.publishRepo(r)
	}
}

// document returns a new document for uri if it lies inside one of the
// workspace's repositories, outside .git.
func (s *Server) document(uri string) *document {
	p := pathFromURI(uri)
	if p == "" {
		return nil
	}
	for _, r := range s.repos {
		if rel, ok := relativeTo(r.git.Root, p); ok && knowledge.ValidPath(rel) {
			return &document{uri: uri, repo: r, path: rel}
		}
	}
	return nil
}

func (d *document) setText(text string) {
	d.tooLarge = len(text) > maxDocument
	if d.tooLarge {
		d.lines = nil
		return
	}
	d.lines = knowledge.SplitLines(text)
}

// refresh resolves the repository's anchors again if what they depend on
// changed. Unless force is set, it looks at most every Recheck. It reports
// whether the anchors were resolved again.
func (s *Server) refresh(ctx context.Context, r *repo, force bool) bool {
	if !force && time.Since(r.checked) < s.Recheck {
		return false
	}
	r.checked = time.Now()
	stamp := r.inputs(ctx)
	if stamp == r.stamp {
		return false
	}
	records, invalid, err := r.store.Load()
	if err != nil {
		s.log(logError, "warum: reading the recorded reasons: "+err.Error())
		r.matches = nil
	} else {
		r.matches = knowledge.ResolveAll(ctx, records, r.store)
	}
	for _, inv := range invalid {
		s.log(logWarning, fmt.Sprintf("warum: %s is not a valid record and is ignored: %v", inv.File, inv.Err))
	}
	// Resolving reads the files under the anchors; take the stamp again
	// so that their paths, now known, are part of it.
	r.stamp = r.inputs(ctx)
	return true
}

// inputs describes everything the resolved anchors depend on: the record
// files, the checked-out commit and the index, and the files under the
// anchors. Sizes and modification times stand in for the content.
func (r *repo) inputs(ctx context.Context) string {
	var b strings.Builder
	stat := func(p string) {
		st, err := os.Lstat(p)
		if err != nil {
			fmt.Fprintf(&b, "%s -\n", p)
			return
		}
		fmt.Fprintf(&b, "%s %d %d\n", p, st.Size(), st.ModTime().UnixNano())
	}
	root := r.git.Root
	dir := filepath.Join(root, knowledge.Dir)
	stat(dir)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			stat(filepath.Join(dir, e.Name()))
		}
	}
	fmt.Fprintf(&b, "HEAD %s\n", r.git.Head(ctx))
	if r.index == "" {
		r.index, _ = r.git.GitPath(ctx, "index")
	}
	if r.index != "" {
		stat(r.index)
	}

	paths := map[string]bool{}
	for _, m := range r.matches {
		paths[m.Anchor.Path] = true
		if m.Location.Path != "" {
			paths[m.Location.Path] = true
		}
	}
	sorted := make([]string, 0, len(paths))
	for p := range paths {
		if knowledge.ValidPath(p) {
			sorted = append(sorted, p)
		}
	}
	sort.Strings(sorted)
	for _, p := range sorted {
		stat(filepath.Join(root, filepath.FromSlash(p)))
	}
	return b.String()
}

// placed is a match as it lies in an open document's buffer.
type placed struct {
	match knowledge.Match
	// at is where the anchored lines are in the buffer; Lost with Start
	// set if the buffer removed them.
	at knowledge.Location
}

// placements follows the repository's anchors in d's file from the saved
// file into the buffer.
func (d *document) placements() []placed {
	if d.tooLarge {
		return nil
	}
	var saved []string
	var haveSaved bool
	var out []placed
	for _, m := range d.repo.matches {
		if m.Location.State == knowledge.Lost || m.Location.Path != d.path {
			continue
		}
		if !haveSaved {
			lines, ok := d.repo.store.Lines(d.path)
			if !ok {
				return nil
			}
			saved, haveSaved = lines, true
		}
		at := knowledge.Follow(saved, d.lines, m.Location, m.Anchor.Fingerprint)
		out = append(out, placed{match: m, at: at})
	}
	return out
}
