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
	// gitPaths caches where git keeps a file of its own, by name.
	gitPaths map[string]string
	matches  []knowledge.Match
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
	if s.refresh(ctx, d.repo, true) {
		s.publishRepo(d.repo) // the other documents' reasons may have changed too
		return
	}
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
// workspace's repositories, outside .git. Of nested repositories, such as
// a submodule, the innermost one owns the file.
func (s *Server) document(uri string) *document {
	p := pathFromURI(uri)
	if p == "" {
		return nil
	}
	var best *document
	for _, r := range s.repos {
		rel, ok := relativeTo(r.git.Root, p)
		if !ok || !knowledge.ValidPath(rel) {
			continue
		}
		if best == nil || len(rel) < len(best.path) {
			best = &document{uri: uri, repo: r, path: rel}
		}
	}
	return best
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
	// Remember the inputs as they were before reading them: whatever
	// changes from here on, while the records are read and resolved, makes
	// the next look differ and read them again. So do anchors that point
	// to files not yet part of the stamp.
	r.stamp = stamp
	records, invalid, err := r.store.Load()
	if s.afterLoad != nil {
		s.afterLoad()
	}
	if err != nil {
		s.log(logError, "warum: reading the recorded reasons: "+err.Error())
		r.matches = nil
	} else {
		r.matches = knowledge.ResolveAll(ctx, records, r.store)
	}
	for _, inv := range invalid {
		s.log(logWarning, fmt.Sprintf("warum: %s is not a valid record and is ignored: %v", inv.File, inv.Err))
	}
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
	for _, f := range r.gitFiles(ctx) {
		stat(f)
	}

	paths := map[string]bool{}
	for _, m := range r.matches {
		paths[m.Anchor.Path] = true
		for _, p := range []string{m.Location.Path, m.Location.AtPath} {
			if p != "" {
				paths[p] = true
			}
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

// gitFiles returns the files of the git directory that change when the
// checked-out commit or the index does: HEAD, the branch it names, the
// packed refs and the index. Their paths are asked from git once, so
// that a look costs no process.
func (r *repo) gitFiles(ctx context.Context) []string {
	names := []string{"HEAD", "index", "packed-refs", "reftable/tables.list"}
	if head, err := os.ReadFile(r.gitPath(ctx, "HEAD")); err == nil {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: "); ok && knowledge.ValidPath(ref) {
			names = append(names, ref)
		}
	}
	var out []string
	for _, n := range names {
		if p := r.gitPath(ctx, n); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (r *repo) gitPath(ctx context.Context, name string) string {
	if p, ok := r.gitPaths[name]; ok {
		return p
	}
	p, err := r.git.GitPath(ctx, name)
	if err != nil {
		return "" // asked again next time
	}
	if r.gitPaths == nil {
		r.gitPaths = map[string]string{}
	}
	r.gitPaths[name] = p
	return p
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
		inFile := m.Location.Path == d.path
		if m.Location.State == knowledge.Lost {
			// Deleted and saved: still worth a warning until the record
			// goes too, where history says the lines were.
			inFile = m.Location.AtPath == d.path && m.Location.At > 0
		}
		if !inFile {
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
