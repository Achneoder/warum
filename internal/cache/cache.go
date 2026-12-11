// Package cache keeps derived data (API responses) in the user's cache
// directory. Everything in it can be rebuilt; deleting it is always safe.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

// Dir is a cache rooted at one directory. Entries are private to the user:
// they can hold content of private repositories.
type Dir struct {
	Path string
	now  func() time.Time
}

// Default returns the cache in the platform's user cache directory.
func Default() (*Dir, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	return New(filepath.Join(base, "warum", "v1")), nil
}

// New returns a cache rooted at path.
func New(path string) *Dir { return &Dir{Path: path, now: time.Now} }

func (d *Dir) file(key string) string {
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(d.Path, h[:2], h)
}

// Get returns the entry for key if it was stored less than maxAge ago.
func (d *Dir) Get(key string, maxAge time.Duration) ([]byte, bool) {
	f := d.file(key)
	st, err := os.Stat(f)
	if err != nil || d.now().Sub(st.ModTime()) > maxAge {
		return nil, false
	}
	b, err := os.ReadFile(f) //nolint:gosec // f is derived from a SHA-256 hash inside the cache directory
	if err != nil {
		return nil, false
	}
	return b, true
}

// Put stores data under key, replacing any earlier entry atomically.
func (d *Dir) Put(key string, data []byte) error {
	f := d.file(key)
	dir := filepath.Dir(f)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*") // created with mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), f)
}
