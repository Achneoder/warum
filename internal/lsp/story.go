package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	d := s.docs[p.TextDocument.URI]
	open := d != nil
	if !open {
		d = s.document(p.TextDocument.URI)
	}
	if d == nil {
		return &rpcError{Code: codeRequestFailed, Message: "This file is not in a git repository of the workspace."}
	}
	saved, ok := d.repo.store.Lines(d.path)
	if !ok {
		return &rpcError{Code: codeRequestFailed, Message: "This file is not saved in the repository yet, so it has no history."}
	}
	line := p.Position.Line + 1
	switch {
	case open && d.tooLarge:
		return &rpcError{Code: codeRequestFailed, Message: "This file is too large for the editor; run warum in a terminal."}
	case open:
		// An open buffer is what the user sees, even when it is empty.
		if line, ok = knowledge.SavedLine(saved, d.lines, line); !ok {
			return &rpcError{Code: codeRequestFailed, Message: "This line has unsaved changes, so it has no history yet. Save the file, or ask about a line you did not change."}
		}
	case line < 1 || line > len(saved):
		return &rpcError{Code: codeInvalidParams, Message: "The line is outside the file."}
	}

	select {
	case s.storySlots <- struct{}{}:
	default:
		return &rpcError{Code: codeRequestFailed, Message: fmt.Sprintf("Already telling %d stories; ask again when one is done.", maxStories)}
	}
	ctx, cancel := context.WithTimeout(s.storyCtx, storyTimeout)
	key := string(id)
	s.mu.Lock()
	s.storyCancel[key] = cancel
	s.mu.Unlock()

	root, path := d.repo.git.Root, d.path
	s.stories.Add(1)
	go func() {
		defer s.stories.Done()
		defer func() { <-s.storySlots }()
		defer func() {
			s.mu.Lock()
			delete(s.storyCancel, key)
			s.mu.Unlock()
			cancel()
		}()
		text, err := s.Story(ctx, root, path, line)
		switch {
		case ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled):
			s.reply(id, nil, &rpcError{Code: codeCancelled, Message: "cancelled"})
		case ctx.Err() != nil:
			s.reply(id, nil, &rpcError{Code: codeRequestFailed, Message: "Telling the story took too long; try again, or run warum in a terminal."})
		case err != nil:
			s.reply(id, nil, &rpcError{Code: codeRequestFailed, Message: render.Sanitize(err.Error())})
		default:
			s.reply(id, storyResult{Path: path, Line: line, Text: text}, nil)
		}
	}()
	return nil
}

// cancelStory stops telling the story asked for by request id, if it is
// still being told.
func (s *Server) cancelStory(id json.RawMessage) {
	s.mu.Lock()
	cancel := s.storyCancel[string(id)]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
