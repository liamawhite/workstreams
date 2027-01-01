// Package herdr implements the Herdr terminal multiplexer adapter.
package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"
)

const maxResponseBytes = 16 * 1024 * 1024

var requestSequence atomic.Uint64

// APIError is an explicit server rejection, rather than a lost or malformed
// response. Callers must reconcile ambiguous transport errors before retrying a
// mutation; this client never retries requests.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Client calls the small subset of Herdr's local socket API used by Workstreams.
// Each call owns its connection, so cancellation cannot interrupt another call.
type Client struct {
	SocketPath string
	Timeout    time.Duration
}

// Call exchanges newline-delimited JSON with the Herdr socket. The request is
// sent once. Events and responses with unrelated IDs are skipped until this
// request's response arrives or its context expires.
func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if c.SocketPath == "" {
		return fmt.Errorf("herdr %s: no socket path configured", method)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		return callError(ctx, method, "connect", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return callError(ctx, method, "set deadline", err)
	}
	if params == nil {
		params = struct{}{}
	}
	id := fmt.Sprintf("workstreams:%d", requestSequence.Add(1))
	request := struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{ID: id, Method: method, Params: params}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return callError(ctx, method, "write request", err)
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), maxResponseBytes)
	for scanner.Scan() {
		var response struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *APIError       `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
			return callError(ctx, method, "decode response", err)
		}
		if response.ID != id {
			continue
		}
		if response.Error != nil {
			return fmt.Errorf("herdr %s: %w", method, response.Error)
		}
		if len(response.Result) == 0 || string(response.Result) == "null" {
			return fmt.Errorf("herdr %s: response has no result", method)
		}
		if result != nil {
			if err := json.Unmarshal(response.Result, result); err != nil {
				return callError(ctx, method, "decode result", err)
			}
		}
		return nil
	}
	if err := scanner.Err(); err != nil {
		return callError(ctx, method, "read response", err)
	}
	return callError(ctx, method, "read response", errors.New("connection closed before response"))
}

func callError(ctx context.Context, method, operation string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = errors.Join(err, ctxErr)
	} else if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		err = errors.Join(err, context.DeadlineExceeded)
	}
	return fmt.Errorf("herdr %s: %s: %w", method, operation, err)
}
