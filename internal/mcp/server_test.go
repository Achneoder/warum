package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func serve(t *testing.T, s *Server, lines ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	if err := s.Serve(context.Background(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var msgs []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("server wrote invalid JSON %q: %v", sc.Text(), err)
		}
		msgs = append(msgs, m)
	}
	return msgs
}

func testServer() *Server {
	return &Server{Name: "warum", Version: "test", Instructions: "be careful", Tools: []Tool{
		{Name: "echo", Description: "echoes", InputSchema: json.RawMessage(`{"type":"object"}`),
			Call: func(_ context.Context, args json.RawMessage) (string, error) { return string(args), nil }},
		{Name: "fail", Description: "fails", InputSchema: json.RawMessage(`{"type":"object"}`),
			Call: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("boom") }},
	}}
}

func TestInitializeNegotiatesTheProtocolVersion(t *testing.T) {
	msgs := serve(t, testServer(),
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if v := msgs[0]["result"].(map[string]any)["protocolVersion"]; v != "2025-03-26" {
		t.Errorf("supported version not echoed: %v", v)
	}
	r := msgs[1]["result"].(map[string]any)
	if r["protocolVersion"] != supportedVersions[0] || r["instructions"] != "be careful" {
		t.Errorf("unsupported version answered with %v", r)
	}
}

func TestNotificationsGetNoReply(t *testing.T) {
	msgs := serve(t, testServer(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	if len(msgs) != 1 || msgs[0]["id"] != float64(7) {
		t.Errorf("messages = %v", msgs)
	}
}

func TestToolsAreListedAndCalled(t *testing.T) {
	msgs := serve(t, testServer(),
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"a":1}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail","arguments":{}}}`)
	tools := msgs[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 2 || tools[0].(map[string]any)["inputSchema"] == nil {
		t.Errorf("tools = %v", tools)
	}
	text := func(m map[string]any) (string, bool) {
		r := m["result"].(map[string]any)
		return r["content"].([]any)[0].(map[string]any)["text"].(string), r["isError"].(bool)
	}
	if s, isErr := text(msgs[1]); s != `{"a":1}` || isErr {
		t.Errorf("echo = %q, %v", s, isErr)
	}
	if s, _ := text(msgs[2]); s != "{}" {
		t.Errorf("missing arguments should arrive as {}, got %q", s)
	}
	if s, isErr := text(msgs[3]); s != "boom" || !isErr {
		t.Errorf("tool errors must be tool results with isError, got %q, %v", s, isErr)
	}
}

func TestProtocolErrors(t *testing.T) {
	msgs := serve(t, testServer(),
		`not json`,
		`{"jsonrpc":"1.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":"bad"}`)
	want := []float64{codeParseError, codeInvalidRequest, codeMethodNotFound, codeInvalidParams, codeInvalidParams}
	if len(msgs) != len(want) {
		t.Fatalf("messages = %v", msgs)
	}
	for i, m := range msgs {
		e, ok := m["error"].(map[string]any)
		if !ok || e["code"] != want[i] {
			t.Errorf("message %d = %v, want error %v", i, m, want[i])
		}
	}
}

func TestOversizedMessagesStopTheServerInsteadOfBuffering(t *testing.T) {
	var out strings.Builder
	huge := `{"jsonrpc":"2.0","id":1,"method":"ping","params":"` + strings.Repeat("x", maxMessageSize) + `"}`
	if err := testServer().Serve(context.Background(), strings.NewReader(huge+"\n"), &out); err == nil {
		t.Error("an oversized message was accepted")
	}
}

func TestServeStopsWhenCancelledWhileIdle(t *testing.T) {
	// The client keeps standard input open and sends nothing.
	in, w := io.Pipe()
	defer func() { _ = w.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- testServer().Serve(ctx, in, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve kept waiting for input after cancellation")
	}
}

func TestUnknownMethodNamesAreBoundedInErrors(t *testing.T) {
	long := strings.Repeat("x", 10000) + "\x1b[31m"
	msgs := serve(t, testServer(), `{"jsonrpc":"2.0","id":1,"method":`+strconvQuote(long)+`}`)
	msg := msgs[0]["error"].(map[string]any)["message"].(string)
	if len(msg) > 200 || strings.ContainsRune(msg, 0x1b) {
		t.Errorf("error message is %d bytes: %.80q", len(msg), msg)
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
