// Package lsp is a language server that shows recorded reasons in editors:
// on hover, and as diagnostics on anchored code and on edits to it (see
// docs/adr/0011-show-reasons-in-the-editor-over-lsp.md). On request it
// also tells a line's story (docs/adr/0020-ask-for-a-line-s-story-in-the-editor.md).
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/Achneoder/warum/internal/history"
	"github.com/Achneoder/warum/internal/render"
)

// Server is the language server. Messages are handled one at a time, in
// the order they arrive.
type Server struct {
	Name, Version string
	// Recheck is how long the server trusts its resolved anchors before it
	// looks for changes on disk again while the user types or hovers.
	// Opening and saving a file always look.
	Recheck time.Duration
	// Story tells the story of line (1-based) of the file at path,
	// relative to the repository at root, as text for a person to read.
	// Without it the server does not answer warum/story.
	Story func(ctx context.Context, root, path string, line int) (string, error)

	mu           sync.Mutex
	out          io.Writer
	initialized  bool
	shuttingDown bool
	markdown     bool
	repos        []*repo
	docs         map[string]*document
	// afterLoad, for tests, runs between reading a repository's records
	// and resolving them.
	afterLoad func()

	// Record keeps a reason for lines start..end (1-based) of the file at
	// path, relative to the repository at root: reason, or if it is empty
	// what the history says. lines are the file as the person saw it; if
	// it has changed since, nothing is recorded. Without it the server
	// does not answer warum/record.
	Record func(ctx context.Context, root, path string, start, end int, lines []string, reason string) (Recorded, error)

	// Stories and records are made in the background, so that hovers and
	// diagnostics are not held up by the code host.
	stories     sync.WaitGroup
	storyCtx    context.Context
	stopStories context.CancelFunc
	storySlots  chan struct{}
	recordSlots chan struct{}
	storyCancel map[string]context.CancelFunc // by request id, under mu
	// after takes work done in the background back to the loop that
	// handles messages, which owns the documents and repositories.
	after chan func()
}

// ErrExitWithoutShutdown is returned when the client ends the session
// without asking the server to shut down first.
var ErrExitWithoutShutdown = errors.New("exit without shutdown")

const (
	codeParseError      = -32700
	codeInvalidRequest  = -32600
	codeMethodNotFound  = -32601
	codeInvalidParams   = -32602
	codeNotInitialized  = -32002
	codeRequestFailed   = -32803
	codeCancelled       = -32800
	codeContentModified = -32801
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads messages from in and answers on out until the client exits,
// in ends, or ctx is cancelled, even while waiting for input.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.out = out
	s.docs = map[string]*document{}
	if s.Recheck == 0 {
		s.Recheck = time.Second
	}
	storyCtx, stopStories := context.WithCancel(ctx)
	s.storyCtx, s.stopStories = storyCtx, stopStories
	s.storySlots = make(chan struct{}, maxStories)
	s.recordSlots = make(chan struct{}, maxRecords)
	s.after = make(chan func(), maxStories+maxRecords)
	s.storyCancel = map[string]context.CancelFunc{}
	defer func() {
		// No story answers after Serve returns: out may be closed by then.
		stopStories()
		s.stories.Wait()
	}()
	bodies := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		defer close(bodies)
		r := bufio.NewReader(in)
		for {
			body, err := readMessage(r)
			if err != nil {
				readErr <- err
				return
			}
			select {
			case bodies <- body:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		var body []byte
		select {
		case <-ctx.Done():
			return ctx.Err() // the reader may stay blocked on in; the process is ending
		case f := <-s.after:
			f()
			continue
		case b, ok := <-bodies:
			if !ok {
				select {
				case err := <-readErr:
					if errors.Is(err, io.EOF) {
						return nil
					}
					return err
				default:
					return ctx.Err()
				}
			}
			body = b
		}
		var msg message
		if err := json.Unmarshal(body, &msg); err != nil {
			s.reply(nil, nil, &rpcError{Code: codeParseError, Message: "parse error"})
			continue
		}
		if msg.Method == "exit" {
			if !s.shuttingDown {
				return ErrExitWithoutShutdown
			}
			return nil
		}
		s.handle(ctx, msg)
	}
}

func (s *Server) handle(ctx context.Context, msg message) {
	isRequest := len(msg.ID) > 0
	if msg.Method == "" {
		return // a response to a request of ours; we send none
	}
	if !s.initialized && msg.Method != "initialize" {
		if isRequest {
			s.reply(msg.ID, nil, &rpcError{Code: codeNotInitialized, Message: "not initialized"})
		}
		return
	}
	if s.shuttingDown && isRequest {
		s.reply(msg.ID, nil, &rpcError{Code: codeInvalidRequest, Message: "shutting down"})
		return
	}

	var (
		result any
		rerr   *rpcError
	)
	switch msg.Method {
	case "initialize":
		if s.initialized {
			rerr = &rpcError{Code: codeInvalidRequest, Message: "already initialized"}
			break
		}
		var p initializeParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			rerr = invalidParams(err)
			break
		}
		result = s.initialize(ctx, p)
	case "shutdown":
		s.shuttingDown = true
		s.stopStories() // no more work for a client that is leaving
	case "textDocument/hover":
		var p hoverParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			rerr = invalidParams(err)
			break
		}
		result = s.hover(ctx, p)
	case "textDocument/didOpen":
		var p didOpenParams
		if json.Unmarshal(msg.Params, &p) == nil {
			s.didOpen(ctx, p)
		}
	case "textDocument/didChange":
		var p didChangeParams
		if json.Unmarshal(msg.Params, &p) == nil {
			s.didChange(ctx, p)
		}
	case "textDocument/didSave":
		var p documentParams
		if json.Unmarshal(msg.Params, &p) == nil {
			s.didSave(ctx, p)
		}
	case "textDocument/didClose":
		var p documentParams
		if json.Unmarshal(msg.Params, &p) == nil {
			s.didClose(p)
		}
	case "workspace/didChangeWatchedFiles":
		s.refreshAll(ctx)
	case "warum/story":
		if s.Story == nil || !isRequest {
			if isRequest {
				rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found"}
			}
			break
		}
		var p hoverParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			rerr = invalidParams(err)
			break
		}
		if rerr = s.story(msg.ID, p); rerr == nil {
			return // answered when the story is told
		}
	case "warum/record":
		if s.Record == nil || !isRequest {
			if isRequest {
				rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found"}
			}
			break
		}
		var p recordParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			rerr = invalidParams(err)
			break
		}
		if rerr = s.record(msg.ID, p); rerr == nil {
			return // answered when the reason is recorded
		}
	case "$/cancelRequest":
		var p struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(msg.Params, &p) == nil {
			s.cancelStory(p.ID)
		}
	default:
		if isRequest {
			rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found"}
		}
	}
	if isRequest {
		s.reply(msg.ID, result, rerr)
	}
}

func invalidParams(err error) *rpcError {
	return &rpcError{Code: codeInvalidParams, Message: render.Sanitize("invalid params: " + err.Error())}
}

// reply answers a request. A nil result is sent as null, as LSP expects
// for "no hover" and for shutdown.
func (s *Server) reply(id json.RawMessage, result any, rerr *rpcError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	var body []byte
	var err error
	if rerr != nil {
		body, err = json.Marshal(struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Error   *rpcError       `json:"error"`
		}{"2.0", id, rerr})
	} else {
		body, err = json.Marshal(struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  any             `json:"result"`
		}{"2.0", id, result})
	}
	if err == nil {
		s.write(body)
	}
}

// notify sends a notification to the client.
func (s *Server) notify(method string, params any) {
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", method, params})
	if err == nil {
		s.write(body)
	}
}

func (s *Server) write(body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = writeMessage(s.out, body)
}

// log sends a message to the client's log, cleaned like all output that
// may quote repository content.
func (s *Server) log(kind int, text string) {
	s.notify("window/logMessage", map[string]any{"type": kind, "message": render.Sanitize(text)})
}

const (
	logError   = 1
	logWarning = 2
)

func (s *Server) initialize(ctx context.Context, p initializeParams) any {
	s.initialized = true
	for _, f := range p.ContentFormats() {
		if f == "markdown" {
			s.markdown = true
			break
		}
	}
	seen := map[string]bool{}
	for _, dir := range p.folders() {
		g, err := history.Open(ctx, dir)
		if err != nil {
			continue
		}
		if !seen[g.Root] {
			seen[g.Root] = true
			s.repos = append(s.repos, newRepo(g))
		}
	}
	if len(s.repos) == 0 {
		s.log(logWarning, "warum: no git repository in the workspace; recorded reasons are not shown")
	}
	return map[string]any{
		"capabilities": map[string]any{
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    1, // full text: no position arithmetic on edits
				"save":      map[string]any{"includeText": false},
			},
			"hoverProvider": true,
			"experimental":  map[string]any{"warumStory": s.Story != nil, "warumRecord": s.Record != nil},
		},
		"serverInfo": map[string]any{"name": s.Name, "version": s.Version},
	}
}
