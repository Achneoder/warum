// Package render prints a story for people (Text) or machines (JSON).
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/story"
)

// Options tune text output.
type Options struct {
	// Full prints descriptions and comments completely instead of excerpts.
	Full bool
}

const (
	excerptLines = 8
	commentLines = 6
	indent       = "    "
	width        = 100
)

// JSON writes the story as indented JSON.
func JSON(w io.Writer, s *story.Story) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(s)
}

// Text writes the story for a person reading a terminal.
func Text(w io.Writer, s *story.Story, opt Options) error {
	p := &printer{w: w}
	p.line("%s:%d", s.Path, s.Line)
	p.line(indent+"%s", strings.TrimSpace(s.Content))

	for _, r := range s.Recorded {
		p.blank()
		state := ""
		if r.State == knowledge.Changed {
			state = " · the code changed since; check that this still holds"
		}
		p.line("Recorded reason · %s · confirmed %s%s", r.ID, r.Confirmed.Format("2006-01-02"), state)
		p.block(excerpt(r.Reason, excerptLines, opt.Full), indent)
		if len(r.Sources) > 0 {
			p.line(indent + "Sources:")
			for _, src := range r.Sources {
				p.line(indent+"  %s", src)
			}
		}
	}

	if o := s.Origin; o != nil {
		p.blank()
		where := ""
		if o.Path != s.Path || o.Line != s.Line {
			where = fmt.Sprintf(" as %s:%d", o.Path, o.Line)
		}
		p.line("Introduced in %s%s · %s · %s", short(o.Commit), where, o.Date.Format("2006-01-02"), o.Author)
		p.line(indent+"%s", o.Subject)
		body := history.StripTrailers(o.Body)
		if s.IntegratedBy != nil && !opt.Full && body != "" {
			// The squash of a whole integration branch lists all it
			// brought: its start is rarely about this line.
			p.line(indent + "… (the rest of its message is about the whole integration branch)")
			body = ""
		}
		if body := excerpt(body, excerptLines, opt.Full); body != "" {
			p.blank()
			p.block(body, indent)
		}
	}

	if b := s.BranchCommit; b != nil {
		p.blank()
		by := ""
		if !b.Date.IsZero() {
			by += " · " + b.Date.Format("2006-01-02")
		}
		if b.Author != "" {
			by += " · " + b.Author
		}
		p.line("Added to the integration branch in %s%s", short(b.Commit), by)
		p.line(indent+"%s", b.Subject)
		if body := excerpt(history.StripTrailers(b.Body), excerptLines, opt.Full); body != "" {
			p.blank()
			p.block(body, indent)
		}
	}

	if len(s.Skipped) > 0 {
		p.blank()
		noun := "commits"
		if len(s.Skipped) == 1 {
			noun = "commit"
		}
		p.line("Looked past %d cosmetic %s", len(s.Skipped), noun)
		for _, sk := range s.Skipped {
			p.line(indent+"%s  %s (%s)", short(sk.SHA), sk.Subject, sk.Reason)
		}
	}

	if pr := s.PullRequest; pr != nil {
		p.blank()
		by := ""
		if pr.Author != "" {
			by = " · @" + pr.Author
		}
		noun := "Pull request"
		if pr.IsMergeRequest() {
			noun = "Merge request"
		}
		p.line("%s %s · %s%s", noun, refOf(pr.Ref, pr.Number), pr.State, by)
		p.line(indent+"%s", pr.Title)
		p.line(indent+"%s", pr.URL)
		if body := excerpt(pr.Body, excerptLines, opt.Full); body != "" {
			p.blank()
			p.block(body, indent)
		}
		if in := s.IntegratedBy; in != nil {
			p.blank()
			p.line("Integrated by %s · %s", refOf(in.Ref, in.Number), in.State)
			p.line(indent+"%s", in.Title)
			p.line(indent+"%s", in.URL)
		}
	}

	for _, t := range s.Discussion {
		p.blank()
		p.line("Review discussion %s", t.Match)
		for _, c := range t.Comments {
			text := excerpt(c.Body, commentLines, opt.Full)
			first, rest, _ := strings.Cut(text, "\n")
			p.line(indent+"@%s: %s", c.Author, first)
			if rest != "" {
				p.block(rest, indent+"  ")
			}
		}
		p.line(indent+"%s", t.Comments[0].URL)
	}

	// Issues the change resolves carry the reason; show their description.
	for _, is := range s.Issues {
		if !is.Closes {
			continue
		}
		p.blank()
		p.line("Resolves %s %s · %s", kind(is), refOf(is.Ref, is.Number), is.State)
		p.line(indent+"%s", is.Title)
		p.line(indent+"%s", is.URL)
		if body := excerpt(is.Body, excerptLines, opt.Full); body != "" {
			p.blank()
			p.block(body, indent)
		}
	}
	// Mere mentions are context, and text matching can misfire: keep them short.
	first := true
	for _, is := range s.Issues {
		if is.Closes {
			continue
		}
		if first {
			p.blank()
			p.line("Mentioned")
			first = false
		}
		p.line(indent+"%-6s %s (%s %s)", refOf(is.Ref, is.Number), is.Title, kind(is), is.State)
	}

	if len(s.Tickets) > 0 {
		p.blank()
		p.line("Tickets, recognised by your tracker links")
		for _, t := range s.Tickets {
			p.line(indent+"%-10s %s", t.ID, t.URL)
		}
	}

	if len(s.Notes) > 0 {
		p.blank()
		for _, n := range s.Notes {
			p.line("Note: %s", n)
		}
	}
	return p.err
}

func kind(is story.LinkedIssue) string {
	switch {
	case is.IsPullRequest && strings.HasPrefix(is.Ref, "!"):
		return "merge request"
	case is.IsPullRequest:
		return "pull request"
	}
	return "issue"
}

// refOf is how the host writes a number: ref, or #n where unknown.
func refOf(ref string, n int) string {
	if ref == "" {
		return fmt.Sprintf("#%d", n)
	}
	return ref
}

type printer struct {
	w   io.Writer
	err error
}

func (p *printer) line(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintln(p.w, Sanitize(fmt.Sprintf(format, args...)))
	}
}

// SanitizeText is Sanitize for multi-line text: each line is cleaned and
// line breaks are kept.
func SanitizeText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = Sanitize(l)
	}
	return strings.Join(lines, "\n")
}

// Sanitize makes text from untrusted sources (pull requests, comments,
// records in a cloned repository) safe to print on a terminal: control
// characters, including escape sequences that could rewrite the screen or
// the clipboard, and bidirectional overrides that make text read
// differently than it is, are dropped. Line breaks become spaces.
func Sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return r
		case r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029:
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
			return -1
		}
		return r
	}, s)
}

func (p *printer) blank() { p.line("") }

// block prints prose under prefix, wrapping long lines at width.
func (p *printer) block(text, prefix string) {
	for _, l := range strings.Split(text, "\n") {
		if l == "" {
			p.blank()
			continue
		}
		for _, w := range wrap(l, width-len(prefix)) {
			p.line("%s%s", prefix, w)
		}
	}
}

// wrap breaks a line at spaces so no piece exceeds limit runes, keeping the
// line's indentation (plus room for a list marker) on continuation lines.
func wrap(line string, limit int) []string {
	if utf8.RuneCountInString(line) <= limit {
		return []string{line}
	}
	lead := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	cont := lead
	switch t := strings.TrimLeft(line, " \t"); {
	case strings.HasPrefix(t, "- "), strings.HasPrefix(t, "* "):
		cont += "  "
	case strings.HasPrefix(t, "> "):
		cont += "> "
	}
	var out []string
	cur := lead
	for _, word := range strings.Fields(line) {
		switch {
		case strings.TrimSpace(cur) == "":
			cur += word
		case utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(word) > limit:
			out = append(out, cur)
			cur = cont + word
		default:
			cur += " " + word
		}
	}
	return append(out, cur)
}

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	blankRuns   = regexp.MustCompile(`\n{3,}`)
)

// excerpt cleans up Markdown prose for a terminal and, unless full, cuts it
// to limit lines.
func excerpt(text string, limit int, full bool) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = htmlComment.ReplaceAllString(text, "")
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	text = strings.TrimSpace(blankRuns.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	if full || text == "" {
		return text
	}
	lines = strings.Split(text, "\n")
	if len(lines) <= limit {
		return text
	}
	return strings.Join(lines[:limit], "\n") + "\n…"
}

func short(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
