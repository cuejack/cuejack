package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// Client is a sequential RPC connection to a user's Codex app-server. It
// never starts, resumes or controls an executor.
type Client struct {
	// send writes one JSON-RPC message; recv reads the next one into v;
	// closeFn ends the connection. A control socket speaks WebSocket, a
	// stdio app-server one JSON message per line (doorbell.go).
	send     func(ctx context.Context, b []byte) error
	recv     func(ctx context.Context, v any) error
	closeFn  func()
	sequence int
	// peer is the app-server's pid on a control socket; 0 when unknown.
	peer int
	// broken: a call failed below JSON-RPC (the transport, or its context
	// ended before the answer), so the stream may still hold its answer.
	broken bool
	// notify, when set, gets each notification read while a call waits for
	// its reply (account/rateLimits/updated, usage.go).
	notify func(method string, params json.RawMessage)
}

// Dial connects to an app-server at a clean absolute unix:/// endpoint and
// completes the initialize handshake.
func Dial(ctx context.Context, endpoint string) (*Client, error) {
	return dial(ctx, endpoint, nil)
}

// experimental asks for the app-server's experimental API
// (capabilities.experimentalApi), which thread/queue/add needs.
var experimental = map[string]any{"experimentalApi": true}

// dial is Dial with the initialize capabilities caps (none when nil).
func dial(ctx context.Context, endpoint string, caps map[string]any) (*Client, error) {
	if !strings.HasPrefix(endpoint, "unix:///") {
		return nil, fmt.Errorf("Codex endpoint must be unix:///absolute/path")
	}
	path := strings.TrimPrefix(endpoint, "unix://")
	if filepath.Clean(path) != path {
		return nil, fmt.Errorf("Codex socket path must be clean")
	}
	peer := 0
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
		if err == nil {
			peer = harness.PeerPID(conn)
		}
		return conn, err
	}}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("unexpected redirect") }}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		transport.CloseIdleConnections()
		return nil, &transportError{step: "connect", err: err}
	}
	conn.SetReadLimit(4 * 1024 * 1024)
	c := &Client{
		peer:    peer,
		send:    func(ctx context.Context, b []byte) error { return conn.Write(ctx, websocket.MessageText, b) },
		recv:    func(ctx context.Context, v any) error { return wsjson.Read(ctx, conn, v) },
		closeFn: func() { conn.CloseNow(); transport.CloseIdleConnections() },
	}
	if err := c.handshake(ctx, caps); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// handshake is initialize with the capabilities caps, then initialized.
func (c *Client) handshake(ctx context.Context, caps map[string]any) error {
	params := map[string]any{"clientInfo": map[string]string{"name": "cuejack", "version": "0.1.0"}}
	if caps != nil {
		params["capabilities"] = caps
	}
	var initialized struct{}
	if err := c.Call(ctx, "initialize", params, &initialized); err != nil {
		return err
	}
	return c.write(ctx, map[string]any{"method": "initialized"})
}

func (c *Client) Close() { c.closeFn() }

// write sends one JSON-RPC message in Cuejack's encoding (delivery.Marshal,
// no HTML escaping), the one a digest's byte budget is measured in.
func (c *Client) write(ctx context.Context, v any) error {
	b, err := delivery.Marshal(v)
	if err != nil {
		return err
	}
	return c.send(ctx, b)
}

// Call sends one request and decodes its result. Only JSON-RPC request,
// method and params errors wrap harness.ErrRejected; any other failure
// leaves the outcome unknown.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	c.sequence++
	if err := c.write(ctx, map[string]any{"id": c.sequence, "method": method, "params": params}); err != nil {
		c.broken = true
		return &transportError{method: method, step: "write", err: err}
	}
	for i := 0; i < 1000; i++ {
		var reply struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := c.recv(ctx, &reply); err != nil {
			c.broken = true
			return &transportError{method: method, step: "read", err: err}
		}
		if reply.Method != "" {
			if len(reply.ID) == 0 && c.notify != nil {
				c.notify(reply.Method, reply.Params)
			}
			continue // a notification or server request for other clients
		}
		if string(reply.ID) != fmt.Sprint(c.sequence) {
			continue
		}
		if len(reply.Error) > 0 && string(reply.Error) != "null" {
			var failure struct {
				Code    *int64 `json:"code"`
				Message string `json:"message"`
			}
			if json.Unmarshal(reply.Error, &failure) != nil || failure.Code == nil {
				return fmt.Errorf("Codex %s returned a malformed error", method)
			}
			return &callError{method: method, code: *failure.Code, message: failure.Message}
		}
		if len(reply.Result) == 0 || string(reply.Result) == "null" {
			return fmt.Errorf("Codex %s returned no result", method)
		}
		return json.Unmarshal(reply.Result, out)
	}
	c.broken = true
	return fmt.Errorf("too many unrelated Codex messages")
}

// callError is an app-server's JSON-RPC error reply. Only JSON-RPC
// request/method/params errors prove the request was never accepted
// (harness.ErrRejected). Others, such as an internal error (-32603) after
// the input was queued, leave the outcome unknown. The message is the
// app-server's own; it is not part of the error's text.
type callError struct {
	method  string
	code    int64
	message string
}

func (e *callError) rejected() bool { return e.code == -32600 || e.code == -32601 || e.code == -32602 }

func (e *callError) Error() string {
	if e.rejected() {
		return fmt.Sprintf("Codex %s refused (%d): %v", e.method, e.code, harness.ErrRejected)
	}
	return fmt.Sprintf("Codex %s failed (%d); outcome unknown", e.method, e.code)
}

func (e *callError) Unwrap() error {
	if e.rejected() {
		return harness.ErrRejected
	}
	return nil
}

// transportError is a connection or call that failed below JSON-RPC: the
// method, the step and the cause's class, never the cause's text, which can
// quote what the app-server sent (a close reason, a header value or its
// output). The cause stays in the chain for errors.Is (a timeout, a cancel).
type transportError struct {
	method, step string
	err          error
}

func (e *transportError) Error() string {
	if e.method == "" {
		return "the " + e.step + " failed: " + describe(e.err)
	}
	return "Codex " + e.method + ": the " + e.step + " failed: " + describe(e.err)
}

func (e *transportError) Describe() string { return e.Error() }
func (e *transportError) Unwrap() error    { return e.err }

// describe is a transport cause's class: a WebSocket close by its code,
// else redact.Cause.
func describe(err error) string {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return fmt.Sprintf("closed (code %d)", ce.Code)
	}
	return redact.Cause(err)
}
