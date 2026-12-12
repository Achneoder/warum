package lsp

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/Achneoder/warum/internal/guard"
	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

const (
	// maxHoverReasons bounds the reasons shown in one hover.
	maxHoverReasons = 5
	// maxReasonText bounds the text shown of one reason.
	maxReasonText = 4 << 10
	// maxSummary bounds the summary quoted in a diagnostic.
	maxSummary = 200
)

func (s *Server) publishRepo(r *repo) {
	for _, d := range s.docs {
		if d.repo == r {
			s.publish(d)
		}
	}
}

func (s *Server) publish(d *document) {
	diags := []diagnostic{}
	for _, p := range d.placements() {
		diags = append(diags, d.diagnostic(p))
	}
	s.notify("textDocument/publishDiagnostics", map[string]any{"uri": d.uri, "diagnostics": diags})
}

func (d *document) diagnostic(p placed) diagnostic {
	r := p.match.Record
	id := r.ID
	summary := clip(render.Sanitize(guard.Summary(r)), maxSummary)
	diag := diagnostic{Source: "warum", Code: id, Severity: severityWarning}
	switch {
	case p.at.State == knowledge.Lost:
		line := min(p.at.Start, len(d.lines)) - 1
		line = max(line, 0)
		diag.Range = lspRange{Start: position{Line: line}, End: position{Line: line}}
		diag.Message = fmt.Sprintf("This removes code with a recorded reason (%s): %s\nIf the reason no longer holds, delete %s in the same change; otherwise undo the removal.",
			id, summary, knowledge.File(id))
		return diag
	case p.match.Location.State == knowledge.Changed:
		diag.Message = fmt.Sprintf("Edited since the reason was recorded (%s): %s\nCheck whether it still holds: if so, run 'warum keep %s'; if not, delete %s.",
			id, summary, id, knowledge.File(id))
	case p.at.State == knowledge.Changed:
		diag.Message = fmt.Sprintf("This edits code with a recorded reason (%s): %s\nIf the reason still holds, save and run 'warum keep %s'; if not, delete %s in the same change.",
			id, summary, id, knowledge.File(id))
	default:
		diag.Severity = severityHint
		diag.Message = fmt.Sprintf("Recorded reason (%s): %s", id, summary)
	}
	diag.Range = d.lineRange(p.at.Start, p.at.End)
	return diag
}

// lineRange covers the 1-based lines start..end completely.
func (d *document) lineRange(start, end int) lspRange {
	last := ""
	if end >= 1 && end <= len(d.lines) {
		last = d.lines[end-1]
	}
	return lspRange{
		Start: position{Line: start - 1},
		End:   position{Line: end - 1, Character: len(utf16.Encode([]rune(last)))},
	}
}

func (s *Server) hover(ctx context.Context, p hoverParams) any {
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		return nil
	}
	if s.refresh(ctx, d.repo, false) {
		s.publishRepo(d.repo)
	}
	line := p.Position.Line + 1
	var parts []string
	var covered *lspRange
	for _, pl := range d.placements() {
		if pl.at.State == knowledge.Lost || line < pl.at.Start || line > pl.at.End {
			continue
		}
		if len(parts) == maxHoverReasons {
			parts = append(parts, s.text("More reasons are recorded for this line: run warum list."))
			break
		}
		parts = append(parts, s.reason(d, pl))
		if covered == nil {
			r := d.lineRange(pl.at.Start, pl.at.End)
			covered = &r
		}
	}
	if len(parts) == 0 {
		return nil
	}
	kind, sep := "plaintext", "\n\n"
	if s.markdown {
		kind, sep = "markdown", "\n\n---\n\n"
	}
	return hover{Contents: markupContent{Kind: kind, Value: strings.Join(parts, sep)}, Range: covered}
}

// reason renders one record for a hover. Its text comes from the repository
// and is shown as text only.
func (s *Server) reason(d *document, p placed) string {
	r := p.match.Record
	var b strings.Builder
	head := "Recorded reason " + r.ID
	if !r.Confirmed.IsZero() {
		head += ", confirmed " + r.Confirmed.Format("2006-01-02")
	}
	if s.markdown {
		fmt.Fprintf(&b, "**warum** · %s\n\n", escapeMarkdown(head))
	} else {
		fmt.Fprintf(&b, "warum · %s\n\n", head)
	}
	switch {
	case p.match.Location.State == knowledge.Changed:
		b.WriteString(s.text("The code was edited since the reason was recorded; it may no longer hold.") + "\n\n")
	case p.at.State == knowledge.Changed:
		b.WriteString(s.text("Your unsaved edit changes this code.") + "\n\n")
	}
	b.WriteString(s.text(clip(strings.TrimSpace(render.SanitizeText(r.Body)), maxReasonText)))
	if len(r.Sources) > 0 {
		b.WriteString("\n\n" + s.text("Sources: "+render.Sanitize(strings.Join(r.Sources, ", "))))
	}
	file := knowledge.File(r.ID)
	if s.markdown {
		uri := uriFromPath(filepath.Join(d.repo.git.Root, filepath.FromSlash(file)))
		fmt.Fprintf(&b, "\n\n[%s](%s)", escapeMarkdown(file), uri)
	} else {
		b.WriteString("\n\n" + file)
	}
	return b.String()
}

// text prepares plain text for the client's hover format.
func (s *Server) text(t string) string {
	if s.markdown {
		return escapeMarkdown(t)
	}
	return t
}

// escapeMarkdown makes text show as written. Characters that can start
// links, images, HTML, entities, emphasis, code or tables are escaped
// everywhere; those that start headings, lists or quotes are escaped at
// the beginning of a line. Leading whitespace is dropped, so the text
// cannot form code blocks. Line breaks are kept.
func escapeMarkdown(t string) string {
	lines := strings.Split(t, "\n")
	for i, l := range lines {
		l = strings.TrimLeft(l, " \t")
		var b strings.Builder
		digits := 0 // leading digits, which "1." or "1)" make a list
		for j, c := range l {
			switch {
			case strings.ContainsRune("\\`*_[]<>!&|~", c),
				j == 0 && strings.ContainsRune("#+-=", c),
				j > 0 && j == digits && (c == '.' || c == ')'):
				b.WriteByte('\\')
			}
			if c >= '0' && c <= '9' && j == digits {
				digits++
			}
			b.WriteRune(c)
		}
		lines[i] = b.String()
	}
	// Two trailing spaces keep single line breaks inside a paragraph.
	return strings.Join(lines, "  \n")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xc0 != 0x80 }
