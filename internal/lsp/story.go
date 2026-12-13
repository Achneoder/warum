package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Achneoder/warum/internal/knowledge"
	"github.com/Achneoder/warum/internal/render"
)

const (
	// maxStories bounds the stories told at the same time.
	maxStories = 2
	// storyTimeout bounds how long one story may take.
	storyTimeout = time.Minute
)

// storyResult answers warum/story: the story of a line of the saved file,
// as text for a person to read.
type storyResult struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// story starts telling the story of the line at p in the background and
// answers the request when it is told. The line is looked up in the saved
// file, where the history is: a line the buffer added or edited has none
// yet. It returns an error, and answers nothing, if the story cannot be
// started.
func (s *Server) story(id json.RawMessage, p hoverParams) *rpcError {
	d, saved, open, rerr := s.target(p.TextDocument.URI)
	if rerr != nil {
		return rerr
	}
	line, rerr := savedLine(d, saved, open, p.Position.Line+1,
		"This line has unsaved changes, so it has no history yet. Save the file, or ask about a line you did not change.")
	if rerr != nil {
		return rerr
	}
	root, path, store := d.repo.git.Root, d.path, d.repo.store
	return s.background(id, s.storySlots,
		fmt.Sprintf("Already telling %d stories; ask again when one is done.", maxStories),
		"Telling the story took too long; try again, or run warum in a terminal.",
		func(ctx context.Context) (any, *rpcError, func()) {
			text, err := s.Story(ctx, root, path, line)
			switch {
			case err != nil:
				return nil, &rpcError{Code: codeRequestFailed, Message: render.Sanitize(err.Error())}, nil
			case !sameLines(store, path, saved):
				// Saved meanwhile: the story may be of another line now.
				return nil, &rpcError{Code: codeContentModified, Message: "The file was saved while its story was told; ask again."}, nil
			}
			return storyResult{Path: path, Line: line, Text: text}, nil, nil
		})
}

// target finds the document uri names in the workspace's repositories, and
// the lines of its saved file. open reports whether the editor has it open.
func (s *Server) target(uri string) (d *document, saved []string, open bool, rerr *rpcError) {
	d = s.docs[uri]
	open = d != nil
	if !open {
		d = s.document(uri)
	}
	if d == nil {
		return nil, nil, false, &rpcError{Code: codeRequestFailed, Message: "This file is not in a git repository of the workspace."}
	}
	saved, ok := d.repo.store.Lines(d.path)
	if !ok {
		return nil, nil, false, &rpcError{Code: codeRequestFailed, Message: "warum cannot read this file: it is a symbolic link, larger than 8 MiB, or not readable."}
	}
	if open && d.tooLarge {
		return nil, nil, false, &rpcError{Code: codeRequestFailed, Message: "This file is too large for the editor; run warum in a terminal."}
	}
	return d, saved, open, nil
}

// savedLine finds line (1-based) of what the editor shows in the saved
// file. An open buffer is what the user sees, even when it is empty; a line
// the buffer added or edited is refused with unsaved.
func savedLine(d *document, saved []string, open bool, line int, unsaved string) (int, *rpcError) {
	return savedLines(d, saved, open, line, line, unsaved)
}

// savedLines is savedLine for the lines first..last, which must stay
// together in the saved file.
func savedLines(d *document, saved []string, open bool, first, last int, unsaved string) (int, *rpcError) {
	if open {
		if l, ok := knowledge.SavedLines(saved, d.lines, first, last); ok {
			return l, nil
		}
		return 0, &rpcError{Code: codeRequestFailed, Message: unsaved}
	}
	if first < 1 || last > len(saved) {
		return 0, &rpcError{Code: codeInvalidParams, Message: "The line is outside the file."}
	}
	return first, nil
}

// background does work in the background, in one of slots, and answers
// request id with its result. Work that changed what the server shows
// returns a follow-up, which runs on the loop that handles messages before
// the answer is sent. background returns an error, and answers nothing, if
// no slot is free.
func (s *Server) background(id json.RawMessage, slots chan struct{}, busy, tooLong string,
	work func(ctx context.Context) (any, *rpcError, func()),
) *rpcError {
	select {
	case slots <- struct{}{}:
	default:
		return &rpcError{Code: codeRequestFailed, Message: busy}
	}
	ctx, cancel := context.WithTimeout(s.storyCtx, storyTimeout)
	key := idKey(id)
	s.mu.Lock()
	s.storyCancel[key] = cancel
	s.mu.Unlock()

	s.stories.Add(1)
	go func() {
		defer s.stories.Done()
		res, rerr, followUp := work(ctx)
		switch {
		case ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) && followUp == nil:
			res, rerr = nil, &rpcError{Code: codeCancelled, Message: "cancelled"}
		case ctx.Err() != nil && followUp == nil:
			res, rerr = nil, &rpcError{Code: codeRequestFailed, Message: tooLong}
		}
		// Free the slot and the request id before answering: the client may
		// ask again as soon as it has the answer.
		s.mu.Lock()
		delete(s.storyCancel, key)
		s.mu.Unlock()
		cancel()
		<-slots
		if followUp == nil {
			s.reply(id, res, rerr)
			return
		}
		select {
		case s.after <- func() { followUp(); s.reply(id, res, rerr) }:
		case <-s.storyCtx.Done():
			s.reply(id, res, rerr) // shutting down: no one looks any more
		}
	}()
	return nil
}

// cancelStory stops telling the story asked for by request id, if it is
// still being told.
func (s *Server) cancelStory(id json.RawMessage) {
	s.mu.Lock()
	cancel := s.storyCancel[idKey(id)]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// sameLines reports whether the file at path still has the given lines.
func sameLines(store *knowledge.Store, path string, lines []string) bool {
	now, ok := store.Lines(path)
	return ok && slices.Equal(now, lines)
}

// idKey makes a request id comparable however the client spelled it: with
// or without spaces, escapes or a fraction of zero.
func idKey(id json.RawMessage) string {
	var v any
	if json.Unmarshal(id, &v) != nil {
		return string(id)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(id)
	}
	return string(b)
}
