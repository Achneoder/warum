// Package lsp is a language server that shows recorded reasons in editors:
// on hover, and as diagnostics on anchored code and on edits to it (see
// docs/adr/0011-show-reasons-in-the-editor-over-lsp.md).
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
}

// ErrExitWithoutShutdown is returned when the client ends the session
// without asking the server to shut down first.
var ErrExitWithoutShutdown = errors.New("exit without shutdown")

const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeNotInitialized = -32002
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
		},
		"serverInfo": map[string]any{"name": s.Name, "version": s.Version},
	}
}
