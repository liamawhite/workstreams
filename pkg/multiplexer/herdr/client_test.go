package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportRequest struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func transportServer(t *testing.T, handle func(net.Conn, transportRequest)) string {
	t.Helper()
	// Keep paths short enough for macOS's Unix socket path limit.
	dir, err := os.MkdirTemp("/tmp", "ws-herdr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "socket")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var request transportRequest
		if err := json.NewDecoder(conn).Decode(&request); err != nil {
			t.Errorf("decode test request: %v", err)
			return
		}
		handle(conn, request)
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("test socket handler did not finish")
		}
	})
	return path
}

func TestClientCallMatchesResponseID(t *testing.T) {
	path := transportServer(t, func(conn net.Conn, request transportRequest) {
		if request.ID == "" || request.Method != "workspace.create" {
			t.Errorf("unexpected request: %+v", request)
		}
		var params struct {
			Cwd string            `json:"cwd"`
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Error(err)
		}
		if params.Cwd != "/home/with spaces" || params.Env["WORKSTREAM_ID"] != "ws-1" {
			t.Errorf("request parameters changed: %+v", params)
		}
		encoder := json.NewEncoder(conn)
		for _, response := range []any{
			map[string]any{"event": "tab_focused"},
			map[string]any{"id": "unrelated", "result": map[string]any{"workspace_id": "wrong"}},
			map[string]any{"id": request.ID, "result": map[string]any{"workspace_id": "w1"}},
		} {
			if err := encoder.Encode(response); err != nil {
				t.Error(err)
			}
		}
	})
	var result struct {
		WorkspaceID string `json:"workspace_id"`
	}
	err := (&Client{SocketPath: path}).Call(context.Background(), "workspace.create", map[string]any{
		"cwd": "/home/with spaces", "env": map[string]string{"WORKSTREAM_ID": "ws-1"},
	}, &result)
	if err != nil || result.WorkspaceID != "w1" {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
}

func TestClientCallAPIError(t *testing.T) {
	path := transportServer(t, func(conn net.Conn, request transportRequest) {
		if string(request.Params) != "{}" {
			t.Errorf("nil params encoded as %s", request.Params)
		}
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id": request.ID, "error": APIError{Code: "not_found", Message: "unknown workspace"},
		})
	})
	err := (&Client{SocketPath: path}).Call(context.Background(), "workspace.focus", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "not_found" || apiErr.Message != "unknown workspace" {
		t.Fatalf("expected typed API rejection, got %v", err)
	}
	if !strings.Contains(err.Error(), "workspace.focus") {
		t.Fatalf("method missing from error: %v", err)
	}
}

func TestClientCallInvalidResponse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response func(string) string
	}{
		{"malformed", func(string) string { return "{invalid\n" }},
		{"missing result", func(id string) string { return fmt.Sprintf("{\"id\":%q}\n", id) }},
		{"null result", func(id string) string { return fmt.Sprintf("{\"id\":%q,\"result\":null}\n", id) }},
		{"invalid result", func(id string) string {
			return fmt.Sprintf("{\"id\":%q,\"result\":{\"count\":\"not a number\"}}\n", id)
		}},
		{"oversized", func(id string) string {
			return fmt.Sprintf("{\"id\":%q,\"result\":%q}\n", id, strings.Repeat("x", maxResponseBytes))
		}},
		{"disconnected", func(string) string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := transportServer(t, func(conn net.Conn, request transportRequest) {
				_, _ = io.WriteString(conn, tc.response(request.ID))
			})
			var result struct {
				Count int `json:"count"`
			}
			err := (&Client{SocketPath: path}).Call(context.Background(), "tab.create", nil, &result)
			var apiErr *APIError
			if err == nil || errors.As(err, &apiErr) || !strings.Contains(err.Error(), "tab.create") {
				t.Fatalf("expected contextual ambiguous response error, got %v", err)
			}
		})
	}
}

func TestClientCallCancellation(t *testing.T) {
	received := make(chan struct{})
	path := transportServer(t, func(conn net.Conn, _ transportRequest) {
		close(received)
		_, _ = io.Copy(io.Discard, conn)
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- (&Client{SocketPath: path}).Call(ctx, "session.snapshot", nil, nil) }()
	select {
	case <-received:
	case <-time.After(time.Second):
		t.Fatal("request did not arrive")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop response read")
	}
}

func TestClientCallTimeout(t *testing.T) {
	path := transportServer(t, func(conn net.Conn, _ transportRequest) {
		_, _ = io.Copy(io.Discard, conn)
	})
	err := (&Client{SocketPath: path, Timeout: 30 * time.Millisecond}).Call(context.Background(), "session.snapshot", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got %v", err)
	}
}

func TestClientCallUnavailableSocket(t *testing.T) {
	err := (&Client{SocketPath: "/nonexistent/workstreams-herdr.sock"}).Call(context.Background(), "workspace.list", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "workspace.list: connect:") {
		t.Fatalf("expected contextual connection error, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = (&Client{SocketPath: "/nonexistent/workstreams-herdr.sock"}).Call(ctx, "workspace.list", nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled context, got %v", err)
	}
}
