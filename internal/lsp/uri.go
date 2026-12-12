package lsp

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// pathFromURI turns a file URI into an absolute local path, or "" if it is
// not one (another scheme, a remote host, a relative path).
func pathFromURI(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || u.Path == "" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///c:/dir/file has the path /c:/dir/file.
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		p = filepath.FromSlash(p)
	}
	if !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// uriFromPath turns an absolute local path into a file URI.
func uriFromPath(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // c:/dir on Windows
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// relativeTo returns path p relative to root, slash-separated, if p lies
// inside root. Symbolic links in p are resolved when the plain comparison
// fails, because editors and git may spell the same directory differently.
func relativeTo(root, p string) (string, bool) {
	if rel, ok := localRel(root, p); ok {
		return rel, true
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return localRel(root, resolved)
	}
	return "", false
}

func localRel(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
