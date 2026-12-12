package history

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BlameOptions tune a single-line blame.
type BlameOptions struct {
	// Rev is the full SHA of the commit to blame at. Empty blames the
	// working tree, including uncommitted changes.
	Rev string
	// IgnoreRevsFile is a file listing further commits to look through,
	// usually .git-blame-ignore-revs.
	IgnoreRevsFile string
}

// BlameLine is git's answer to "which commit last changed this line?".
type BlameLine struct {
	Commit      string
	Path        string // path of the file in Commit
	Line        int    // line number in Commit's version of the file
	Content     string
	Author      string
	AuthorEmail string
	AuthorTime  time.Time
	Summary     string
}

// Uncommitted reports whether the line has been changed in the working tree
// but not committed yet.
func (b *BlameLine) Uncommitted() bool { return strings.Trim(b.Commit, "0") == "" }

// Blame attributes one line of path to the commit that last changed it,
// ignoring whitespace changes and following code moved or copied from other
// files.
func (g *Git) Blame(ctx context.Context, path string, line int, opt BlameOptions) (*BlameLine, error) {
	lines, err := g.BlameRange(ctx, path, line, line, opt)
	if err != nil {
		return nil, err
	}
	return &lines[0], nil
}

// BlameRange is Blame for the lines start..end, in one call.
func (g *Git) BlameRange(ctx context.Context, path string, start, end int, opt BlameOptions) ([]BlameLine, error) {
	if start < 1 || end < start {
		return nil, fmt.Errorf("invalid line range %d-%d", start, end)
	}
	args := []string{"blame", "--line-porcelain", "-w", "-C", "-C", "-C", "-L", fmt.Sprintf("%d,%d", start, end)}
	if opt.IgnoreRevsFile != "" {
		args = append(args, "--ignore-revs-file", opt.IgnoreRevsFile)
	}
	if opt.Rev != "" {
		if !IsSHA(opt.Rev) {
			return nil, fmt.Errorf("invalid revision %q", opt.Rev)
		}
		args = append(args, opt.Rev)
	}
	args = append(args, "--", path)
	out, err := g.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	lines, err := parsePorcelain(out)
	if err != nil {
		return nil, err
	}
	if len(lines) != end-start+1 {
		return nil, fmt.Errorf("blame returned %d lines for %d-%d", len(lines), start, end)
	}
	return lines, nil
}

// parsePorcelain reads git blame --line-porcelain output: every line has a
// header, its commit's details, and its content after a tab.
func parsePorcelain(out []byte) ([]BlameLine, error) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var lines []BlameLine
	var b *BlameLine
	for sc.Scan() {
		l := sc.Text()
		if b == nil {
			if l == "" {
				continue
			}
			head := strings.Fields(l)
			if len(head) < 3 {
				return nil, fmt.Errorf("unexpected blame header %q", l)
			}
			orig, err := strconv.Atoi(head[1])
			if err != nil {
				return nil, fmt.Errorf("unexpected blame header %q", l)
			}
			b = &BlameLine{Commit: head[0], Line: orig}
			continue
		}
		if strings.HasPrefix(l, "\t") {
			b.Content = l[1:]
			lines = append(lines, *b)
			b = nil
			continue
		}
		key, val, _ := strings.Cut(l, " ")
		switch key {
		case "author":
			b.Author = val
		case "author-mail":
			b.AuthorEmail = strings.TrimSuffix(strings.TrimPrefix(val, "<"), ">")
		case "author-time":
			if secs, err := strconv.ParseInt(val, 10, 64); err == nil {
				b.AuthorTime = time.Unix(secs, 0).UTC()
			}
		case "summary":
			b.Summary = val
		case "filename":
			b.Path = unquotePath(val)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if b != nil {
		return nil, errors.New("blame output ended before the line's content")
	}
	if len(lines) == 0 {
		return nil, errors.New("empty blame output")
	}
	return lines, nil
}
