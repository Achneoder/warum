package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

const (
	// maxRecords bounds the reasons recorded at the same time.
	maxRecords = 1
	// maxReason bounds a reason given in a request, as the command line
	// bounds one read from standard input.
	maxReason = 64 << 10
)

// recordParams asks warum/record to keep a reason for the lines of range.
type recordParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Range        lspRange               `json:"range"`
	// Reason is the person's own words; empty quotes the history.
	Reason string `json:"reason"`
}

// Recorded answers warum/record: the record made and where it is saved.
type Recorded struct {
	ID string `json:"id"`
	// File is where the record is saved, relative to the repository root.
	File string `json:"file"`
	// URI is the file's URI, for the editor to open; the server sets it.
	URI   string   `json:"uri"`
	Notes []string `json:"notes,omitempty"`
}

// record starts recording a reason for the lines of p.Range in the
// background and answers the request when it is saved, after the new hint
// is published. The lines are those of the saved file, as for a story;
// all of them must be unchanged in the buffer. It returns an error, and
// answers nothing, if the reason cannot be recorded.
func (s *Server) record(id json.RawMessage, p recordParams) *rpcError {
	if len(p.Reason) > maxReason {
		return &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("The reason is longer than %d KiB; link to a document instead.", maxReason>>10)}
	}
	first, last := p.Range.Start.Line+1, p.Range.End.Line+1
	if p.Range.End.Character == 0 && last > first {
		last-- // a selection that ends at the start of a line leaves that line out
	}
	if last < first {
		return &rpcError{Code: codeInvalidParams, Message: "The range ends before it starts."}
	}
	if last-first >= knowledge.MaxAnchorLines {
		return &rpcError{Code: codeRequestFailed, Message: fmt.Sprintf("A reason anchors at most %d lines; link to an ADR for larger reasons.", knowledge.MaxAnchorLines)}
	}
	d, saved, open, rerr := s.target(p.TextDocument.URI)
	if rerr != nil {
		return rerr
	}
	const unsaved = "These lines have unsaved changes. Save the file first, so that the reason is anchored to what everyone will see."
	start, rerr := savedLine(d, saved, open, first, unsaved)
	if rerr != nil {
		return rerr
	}
	for l := first + 1; l <= last; l++ {
		got, rerr := savedLine(d, saved, open, l, unsaved)
		if rerr != nil {
			return rerr
		}
		if got != start+l-first {
			return &rpcError{Code: codeRequestFailed, Message: unsaved}
		}
	}
	end := start + last - first

	r, root, path := d.repo, d.repo.git.Root, d.path
	return s.background(id, s.recordSlots,
		"Already recording a reason; wait until it is saved.",
		"Recording took too long; try again, or run warum confirm in a terminal.",
		func(ctx context.Context) (any, *rpcError, func()) {
			res, err := s.Record(ctx, root, path, start, end, saved, p.Reason)
			if err != nil {
				return nil, &rpcError{Code: codeRequestFailed, Message: render.Sanitize(err.Error())}, nil
			}
			res.URI = uriFromPath(filepath.Join(root, filepath.FromSlash(res.File)))
			res.File = render.Sanitize(res.File)
			for i, n := range res.Notes {
				res.Notes[i] = render.Sanitize(n)
			}
			// Saved: show its hint before answering, even if the client
			// stopped waiting meanwhile.
			return res, nil, func() {
				s.refresh(s.storyCtx, r, true)
				s.publishRepo(r)
			}
		})
}
