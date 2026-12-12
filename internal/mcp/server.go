// Package mcp implements the small part of the Model Context Protocol that
// warum needs: a server offering tools over standard input and output
// (newline-delimited JSON-RPC 2.0). See docs/adr/0009-offer-read-only-tools-to-agents.md.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Tool is one tool the server offers.
type Tool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *Annotations    `json:"annotations,omitempty"`
	// Call runs the tool. A returned error is reported to the agent as a
	// tool error (isError), not as a protocol error.
	Call func(ctx context.Context, args json.RawMessage) (string, error) `json:"-"`
}

// Annotations describe a tool's behaviour to clients.
type Annotations struct {
	ReadOnlyHint   bool `json:"readOnlyHint"`
	OpenWorldHint  bool `json:"openWorldHint"`
	IdempotentHint bool `json:"idempotentHint"`
}

// Server answers MCP requests.
type Server struct {
	Name, Version string
	Instructions  string
	Tools         []Tool

	mu  sync.Mutex
	out *json.Encoder
}

// supportedVersions are the protocol revisions this server speaks, newest
// first.
var supportedVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const (
	maxMessageSize = 1 << 20

	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads requests from in and writes responses to out until in ends
// or ctx is cancelled, even while waiting for input. Requests are handled
// one at a time.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	s.out = json.NewEncoder(out)
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 0, 64*1024), maxMessageSize)
		for sc.Scan() {
			select {
			case lines <- append([]byte(nil), sc.Bytes()...):
			case <-ctx.Done():
				return
			}
		}
		readErr <- sc.Err()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err() // the reader may stay blocked on in; the process is ending
		case line, ok := <-lines:
			if !ok {
				if err := <-readErr; err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				return ctx.Err()
			}
			if len(line) > 0 {
				s.handle(ctx, line)
			}
		}
	}
}

func (s *Server) handle(ctx context.Context, line []byte) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		s.reply(json.RawMessage("null"), nil, &rpcError{codeParseError, "parse error"})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		if len(req.ID) > 0 {
			s.reply(req.ID, nil, &rpcError{codeInvalidRequest, "invalid request"})
		}
		return
	}
	if len(req.ID) == 0 {
		return // a notification (e.g. notifications/initialized): no reply
	}
	result, rerr := s.dispatch(ctx, req)
	s.reply(req.ID, result, rerr)
}

func (s *Server) dispatch(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := supportedVersions[0]
		for _, v := range supportedVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			"instructions":    s.Instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.Tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{codeInvalidParams, "invalid params"}
		}
		for _, t := range s.Tools {
			if t.Name != p.Name {
				continue
			}
			args := p.Arguments
			if len(args) == 0 || string(args) == "null" {
				args = json.RawMessage("{}")
			}
			text, err := t.Call(ctx, args)
			if err != nil {
				return toolResult(err.Error(), true), nil
			}
			return toolResult(text, false), nil
		}
		return nil, &rpcError{codeInvalidParams, fmt.Sprintf("unknown tool %.100q", p.Name)}
	default:
		return nil, &rpcError{codeMethodNotFound, fmt.Sprintf("method not found: %.100q", req.Method)}
	}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}

func (s *Server) reply(id json.RawMessage, result any, rerr *rpcError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := response{JSONRPC: "2.0", ID: id, Error: rerr}
	if rerr == nil {
		resp.Result = result
	}
	_ = s.out.Encode(resp)
}
