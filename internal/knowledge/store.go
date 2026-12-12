package knowledge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Achneoder/warum/internal/history"
)

// Dir is the directory, relative to the repository root, holding records.
const Dir = ".warum"

const (
	maxRecordSize = 256 << 10
	maxRecords    = 10000
	maxFileSize   = 8 << 20 // larger files are not searched for anchors
)

// Store reads and writes the records of one repository.
type Store struct {
	Root string // repository root
	Git  *history.Git
}

// Invalid is a record file that could not be read. Invalid files are
// reported, never trusted.
type Invalid struct {
	File string
	Err  error
}

// Load reads every record. Files that are not regular files, too large, or
// malformed are returned as invalid instead.
func (s *Store) Load() ([]*Record, []Invalid, error) {
	dir := filepath.Join(s.Root, Dir)
	st, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() {
		return nil, []Invalid{{File: Dir, Err: errors.New("not a directory")}}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	var (
		records []*Record
		invalid []Invalid
	)
	for _, e := range entries {
		name := e.Name()
		if !isRecordName(name) {
			continue
		}
		rel := path.Join(Dir, name)
		if len(records)+len(invalid) >= maxRecords {
			invalid = append(invalid, Invalid{File: rel, Err: fmt.Errorf("more than %d records; the rest are ignored", maxRecords)})
			break
		}
		if !e.Type().IsRegular() {
			invalid = append(invalid, Invalid{File: rel, Err: errors.New("not a regular file")})
			continue
		}
		data, err := readLimited(filepath.Join(dir, name), maxRecordSize)
		if err != nil {
			invalid = append(invalid, Invalid{File: rel, Err: err})
			continue
		}
		r, err := parseFile(name, data)
		if err != nil {
			invalid = append(invalid, Invalid{File: rel, Err: err})
			continue
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	return records, invalid, nil
}

// isRecordName reports whether a file name in Dir is meant to be a record.
func isRecordName(name string) bool {
	return strings.HasSuffix(name, ".md") && !strings.HasPrefix(name, ".") && !strings.EqualFold(name, "README.md")
}

// File returns the path of a record's file relative to the repository root.
func File(id string) string { return path.Join(Dir, id+".md") }

func parseFile(name string, data []byte) (*Record, error) {
	r, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if name != r.ID+".md" {
		return nil, fmt.Errorf("file name does not match id %q", r.ID)
	}
	return r, nil
}

// errTooLarge refuses a record that Load would skip.
var errTooLarge = fmt.Errorf("the record would be larger than %d KiB, which is not read back; link to a document instead", maxRecordSize>>10)

// Save writes a record, refusing to overwrite an existing one.
func (s *Store) Save(r *Record) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	dir := filepath.Join(s.Root, Dir)
	if st, err := os.Lstat(dir); err == nil && !st.IsDir() {
		return "", fmt.Errorf("%s exists and is not a directory", Dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // records are shared repository content
		return "", err
	}
	data := Format(r)
	if len(data) > maxRecordSize {
		return "", errTooLarge
	}
	rel := path.Join(Dir, r.ID+".md")
	f, err := os.OpenFile(filepath.Join(dir, r.ID+".md"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // as above
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return "", err
	}
	return rel, f.Close()
}

// Update replaces the file of an existing record.
func (s *Store) Update(r *Record) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	rel := File(r.ID)
	full := filepath.Join(s.Root, filepath.FromSlash(rel))
	if !insideWithoutLinks(s.Root, full) {
		return "", fmt.Errorf("%s is not a regular file inside the repository", rel)
	}
	data := Format(r)
	if len(data) > maxRecordSize {
		return "", errTooLarge
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_TRUNC, 0) //nolint:gosec // checked above
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return "", err
	}
	return rel, f.Close()
}

// NewID returns a fresh random record id.
func NewID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// Lines implements Source: the current lines of a file in the work tree.
// Paths leaving the repository and symbolic links are never read, because
// anchors come from repository content that may not be trusted.
func (s *Store) Lines(p string) ([]string, bool) {
	if !ValidPath(p) {
		return nil, false
	}
	full := filepath.Join(s.Root, filepath.FromSlash(p))
	if !insideWithoutLinks(s.Root, full) {
		return nil, false
	}
	data, err := readLimited(full, maxFileSize)
	if err != nil {
		return nil, false
	}
	return splitLines(string(data)), true
}

// Changes implements Source.
func (s *Store) Changes(ctx context.Context, commit string) ([]history.FileDiff, error) {
	if s.Git == nil {
		return nil, errors.New("no repository")
	}
	return s.Git.DiffToWorktree(ctx, commit)
}

// maxLinksSize bounds the tracker links file (Dir/links).
const maxLinksSize = 64 << 10

// Links returns the lines of the tracker links file (Dir/links), nil if
// there is none. Like records, it is read only as a regular file inside
// the repository, without following symbolic links.
func (s *Store) Links() ([]string, error) {
	full := filepath.Join(s.Root, Dir, "links")
	if _, err := os.Lstat(full); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if !insideWithoutLinks(s.Root, full) {
		return nil, errors.New("not a regular file inside the repository")
	}
	data, err := readLimited(full, maxLinksSize)
	if err != nil {
		return nil, err
	}
	return SplitLines(string(data)), nil
}

// insideWithoutLinks reports whether full is a regular file under root
// reached without following any symbolic link.
func insideWithoutLinks(root, full string) bool {
	rel, err := filepath.Rel(root, full)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	st, err := os.Lstat(full)
	return err == nil && st.Mode().IsRegular()
}

func readLimited(file string, limit int64) ([]byte, error) {
	f, err := os.Open(file) //nolint:gosec // callers validate the path
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(bufio.NewReader(f), limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}
