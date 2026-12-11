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
	if line < 1 {
		return nil, fmt.Errorf("line must be 1 or greater, got %d", line)
	}
	args := []string{"blame", "--porcelain", "-w", "-C", "-C", "-C", "-L", fmt.Sprintf("%d,%d", line, line)}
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
	return parsePorcelain(out)
}

func parsePorcelain(out []byte) (*BlameLine, error) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	if !sc.Scan() {
		return nil, errors.New("empty blame output")
	}
	head := strings.Fields(sc.Text())
	if len(head) < 3 {
		return nil, fmt.Errorf("unexpected blame header %q", sc.Text())
	}
	orig, err := strconv.Atoi(head[1])
	if err != nil {
		return nil, fmt.Errorf("unexpected blame header %q", sc.Text())
	}
	b := &BlameLine{Commit: head[0], Line: orig}
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "\t") {
			b.Content = l[1:]
			return b, nil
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
	return nil, errors.New("blame output ended before the line's content")
}
