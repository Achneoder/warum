package cache

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRoundTripAndExpiry(t *testing.T) {
	d := New(t.TempDir())
	now := time.Now()
	d.now = func() time.Time { return now }
	if err := d.Put("k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if b, ok := d.Get("k", time.Hour); !ok || string(b) != "v" {
		t.Fatalf("Get = %q, %v", b, ok)
	}
	d.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, ok := d.Get("k", time.Hour); ok {
		t.Error("expired entry returned")
	}
	if _, ok := d.Get("other", time.Hour); ok {
		t.Error("missing entry returned")
	}
}

func TestEntriesArePrivateToTheUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	root := t.TempDir()
	d := New(filepath.Join(root, "c"))
	if err := d.Put("private repository response", []byte("secret")); err != nil {
		t.Fatal(err)
	}
	f := d.file("private repository response")
	for path, want := range map[string]os.FileMode{f: 0o600, filepath.Dir(f): 0o700, d.Path: 0o700} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s has mode %v, want %v", path, st.Mode().Perm(), want)
		}
	}
}

func TestKeysCannotEscapeTheCacheDirectory(t *testing.T) {
	d := New(t.TempDir())
	f := d.file("../../etc/passwd")
	if rel, err := filepath.Rel(d.Path, f); err != nil || filepath.IsLocal(rel) == false {
		t.Errorf("key mapped outside the cache: %s", f)
	}
}
