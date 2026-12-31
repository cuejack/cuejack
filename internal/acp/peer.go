// Package acp implements the subset of the Agent Client Protocol (ACP v1) that
// the Cuejack host uses, over a newline-delimited JSON-RPC 2.0 peer.
//
// The peer hands every inbound frame, with its exact bytes, to one handler in
// wire order before it acts on the frame. A slow handler slows the reader and
// therefore the remote writer; it never disconnects. Nothing is sent implicitly:
// a caller that stops waiting sends no cancellation.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

// MaxFrame bounds one inbound line. A longer line closes the peer with
// ErrFrameTooLarge rather than being silently skipped.
const MaxFrame = 16 << 20

var (
	// ErrDisconnected matches every *DisconnectError.
	ErrDisconnected        = errors.New("acp: peer disconnected")
	ErrFrameTooLarge error = redact.Fixed("acp: inbound frame exceeds limit")
)

// DisconnectError reports that the peer's stream ended or failed. Cause is the
// read or write error, or the handler's error when the handler stopped the peer.
type DisconnectError struct{ Cause error }

func (e *DisconnectError) Error() string { return "acp: peer disconnected: " + e.Cause.Error() }
func (e *DisconnectError) Describe() string {
	return "acp: peer disconnected: " + redact.Cause(e.Cause)
}
func (e *DisconnectError) Unwrap() error        { return e.Cause }
func (e *DisconnectError) Is(target error) bool { return target == ErrDisconnected }

// RPCError is a JSON-RPC error object, received or sent. A received one's
// Message and Data are the peer's text.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Error is the code and the message, never Data: a peer's data has no
// bound and can hold a stack, a request or a credential. Data is read
// typed by its one reader (a turn's end).
// The auth error is its message alone: the host's words for a person.
func (e *RPCError) Error() string {
	if e.Code == CodeAuthRequired {
		return e.Message
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// Describe is the code only, for a log line or a stored status: a
// received message is the peer's text.
func (e *RPCError) Describe() string { return fmt.Sprintf("rpc error %d", e.Code) }

// SessionNotFound reports ACP's answer that the session a request names is
// not active on this connection (code -32002, the id in data.sessionId): the
// request had no session to go to.
func (e *RPCError) SessionNotFound(sessionID string) bool {
	var d struct {
		SessionID string `json:"sessionId"`
	}
	return e.Code == CodeNotFound && sessionID != "" && json.Unmarshal(e.Data, &d) == nil && d.SessionID == sessionID
}

const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
	// CodeQuotaExceeded is ACP's "Quota exceeded": the account's usage
	// quota refused the request.
	CodeQuotaExceeded = -32003
	// CodeAuthRequired is ACP's "Authentication required".
	CodeAuthRequired = -32000
	// CodeNotFound is ACP's "Resource not found".
	CodeNotFound = -32002
)

// Frame is one inbound message. Raw is the exact line without its newline.
// Invalid is set when the line is not a JSON-RPC message; such frames are
// still handed to the handler so nothing on the wire goes unrecorded.
type Frame struct {
	Raw     json.RawMessage
	ID      json.RawMessage
	Method  string
	Params  json.RawMessage
	Result  json.RawMessage
	Error   *RPCError
	Invalid error
}

func (f Frame) IsRequest() bool      { return f.Invalid == nil && f.Method != "" && f.ID != nil }
func (f Frame) IsNotification() bool { return f.Invalid == nil && f.Method != "" && f.ID == nil }
func (f Frame) IsResponse() bool     { return f.Invalid == nil && f.Method == "" && f.ID != nil }

// Handler observes each inbound frame on the peer's single reader goroutine,
// in wire order, before the peer acts on it (for a response: before the
// waiting caller sees it). It may write (Respond, Notify, Start) but must never
// wait for a response, which only this goroutine can read. Returning an error
// stops the peer with that cause.
type Handler func(Frame) error

type Peer struct {
	w       io.Writer
	writeMu sync.Mutex
	handler Handler

	mu      sync.Mutex
	next    int64
	pending map[string]chan Frame
	// answered holds a request's hook (StartAt), run by the reader when its
	// response arrives, before the next frame is read.
	answered map[string]func(Frame)
	err      error
	done     chan struct{}
}

// NewPeer starts reading r immediately. The caller owns both streams; closing
// r ends the peer.
func NewPeer(r io.Reader, w io.Writer, h Handler) *Peer {
	p := &Peer{w: w, handler: h, pending: map[string]chan Frame{}, answered: map[string]func(Frame){}, done: make(chan struct{})}
	go p.read(r)
	return p
}

// Done is closed when the peer stops reading; Err then reports why.
func (p *Peer) Done() <-chan struct{} { return p.done }

func (p *Peer) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *Peer) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	var cause error
	for {
		line, err := readLine(br)
		if err != nil {
			cause = err
			break
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		f := parse(line)
		if p.handler != nil {
			if err := p.handler(f); err != nil {
				cause = err
				break
			}
		}
		if f.IsResponse() {
			p.mu.Lock()
			ch, at := p.pending[idKey(f.ID)], p.answered[idKey(f.ID)]
			delete(p.pending, idKey(f.ID))
			delete(p.answered, idKey(f.ID))
			p.mu.Unlock()
			if at != nil {
				at(f)
			}
			if ch != nil {
				ch <- f
			}
		}
	}
	p.mu.Lock()
	p.err = &DisconnectError{Cause: cause}
	p.mu.Unlock()
	close(p.done)
}

func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > MaxFrame {
			return nil, ErrFrameTooLarge
		}
		line = append(line, chunk...)
		switch {
		case err == nil:
			return bytes.TrimRight(line, "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) > 0:
			// A final line without newline is still a frame.
			return line, nil
		default:
			return nil, err
		}
	}
}

func parse(line []byte) Frame {
	raw := append(json.RawMessage(nil), line...)
	var m struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
		Result  json.RawMessage `json:"result"`
		Error   *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return Frame{Raw: raw, Invalid: err}
	}
	if m.JSONRPC != "2.0" || (m.Method == "" && m.ID == nil) {
		return Frame{Raw: raw, Invalid: errors.New("not a JSON-RPC 2.0 message")}
	}
	if string(m.ID) == "null" {
		m.ID = nil
	}
	f := Frame{Raw: raw, ID: m.ID, Method: m.Method, Params: m.Params, Result: m.Result, Error: m.Error}
	if f.IsResponse() && f.Error == nil && f.Result == nil {
		f.Result = json.RawMessage("null")
	}
	return f
}

// idKey canonicalizes ids we allocate (integers) and echoes others verbatim.
func idKey(id json.RawMessage) string {
	var n int64
	if err := json.Unmarshal(id, &n); err == nil {
		return strconv.FormatInt(n, 10)
	}
	return string(bytes.TrimSpace(id))
}

// write sends one frame. JSON is written without HTML escaping, so raw
// values (journal records) keep their size and a frame's size is what its
// sender measured.
func (p *Peer) write(msg any) error { return p.writeIf(msg, nil, nil) }

// ErrNotWritten is a conditional write's answer when its condition failed:
// nothing was written.
var ErrNotWritten = errors.New("acp: condition failed; nothing written")

// firstByteStep is how long a conditional write waits for its output to
// become writable before it asks its condition again.
const firstByteStep = 20 * time.Millisecond

// writeIf is write that first runs ok, when given, under the write order:
// after every earlier frame was written and before the first byte of this
// one. A false ok writes nothing. On an output the runtime polls (an
// *os.File pipe), ok is asked again right before every attempt at the
// first byte, inside the poller's write callback: while a full pipe takes
// no byte, a false ok still writes nothing, also when the pipe becomes
// writable. sent runs once the first byte is out. With another output
// (a test's io.Pipe), sent runs as the write begins.
func (p *Peer) writeIf(msg any, ok func() bool, sent func()) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return err
	}
	b := buf.Bytes()
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if cw, has := p.w.(ConditionalWriter); has && ok != nil {
		return cw.WriteIf(b, ok, sent)
	}
	if ok != nil {
		if !ok() {
			return ErrNotWritten
		}
		var err error
		if b, err = p.firstByte(b, ok); err != nil {
			return err
		}
		if sent != nil {
			sent()
		}
	}
	if len(b) == 0 {
		return nil
	}
	if _, err := p.w.Write(b); err != nil {
		return &DisconnectError{Cause: err}
	}
	return nil
}

// firstByte writes b until its first byte is out and returns what is
// left. Each attempt is one nonblocking write made right after ok holds,
// in the poller's write callback; a full pipe makes the poller wait for
// writability and call it again. Every firstByteStep without a byte, ok is
// asked again too, so a false ok (a frame, or the caller's bound) writes
// nothing. It writes nothing on an output the runtime does not poll.
func (p *Peer) firstByte(b []byte, ok func() bool) ([]byte, error) { return FirstByte(p.w, b, ok) }

// ConditionalWriter is an output that writes a frame only if ok holds
// before its first byte, and runs sent once that byte is out; a false ok
// is ErrNotWritten with nothing written. A Peer's conditional writes go to
// it whole.
type ConditionalWriter interface {
	WriteIf(b []byte, ok func() bool, sent func()) error
}

// Polled says that w is an output the runtime polls, on which FirstByte
// asks ok before each attempt at the first byte.
func Polled(w io.Writer) bool {
	_, has := w.(interface {
		SyscallConn() (syscall.RawConn, error)
		SetWriteDeadline(time.Time) error
	})
	return has
}

// FirstByte writes b to w until its first byte is out and returns what is
// left, as Peer.writeIf does (its comment says how). On an output the
// runtime does not poll it writes nothing and returns b.
func FirstByte(w io.Writer, b []byte, ok func() bool) ([]byte, error) {
	sc, has := w.(interface {
		SyscallConn() (syscall.RawConn, error)
		SetWriteDeadline(time.Time) error
	})
	if !has {
		return b, nil
	}
	rc, err := sc.SyscallConn()
	if err != nil || sc.SetWriteDeadline(time.Now().Add(firstByteStep)) != nil {
		return b, nil // not polled: no deadlines
	}
	defer sc.SetWriteDeadline(time.Time{})
	for {
		var n int
		var stopped bool
		var werr error
		err := rc.Write(func(fd uintptr) bool {
			if !ok() {
				stopped = true
				return true
			}
			for {
				m, e := syscall.Write(int(fd), b)
				switch {
				case e == syscall.EINTR:
					continue
				case e == syscall.EAGAIN:
					return false // the poller waits for writability, then asks again
				case e != nil:
					werr = e
				case m > 0:
					n = m
				default:
					return false
				}
				return true
			}
		})
		switch {
		case stopped:
			return nil, ErrNotWritten
		case werr != nil:
			return nil, &DisconnectError{Cause: werr}
		case err == nil:
			return b[n:], nil
		case !errors.Is(err, os.ErrDeadlineExceeded):
			return nil, &DisconnectError{Cause: err}
		case !ok():
			return nil, ErrNotWritten
		}
		if err := sc.SetWriteDeadline(time.Now().Add(firstByteStep)); err != nil {
			return nil, &DisconnectError{Cause: err}
		}
	}
}

// CloseIf closes c, the peer's output, in the write order: after every
// earlier frame was written, and only when ok holds then. It reports
// whether it closed it.
func (p *Peer) CloseIf(c io.Closer, ok func() bool) (bool, error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if !ok() {
		return false, nil
	}
	return true, c.Close()
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  any             `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Pending is an outbound request whose response has not been taken yet.
type Pending struct {
	ID json.RawMessage
	ch chan Frame
	p  *Peer
}

// Start writes a request and returns at once. The response is still handed to
// the handler first, whether or not anyone waits for it.
func (p *Peer) Start(method string, params any) (*Pending, error) {
	return p.StartAt(method, params, nil)
}

// StartAt is Start with a hook the reader runs with the response when it
// arrives, error or not: after the handler has seen it and before the next
// frame is read, so every frame before the response has passed the handler
// and none after it has. A response that never arrives never runs it; one
// whose caller stopped waiting still does. Like the handler, the hook must
// not wait for a response.
func (p *Peer) StartAt(method string, params any, at func(Frame)) (*Pending, error) {
	return p.startIf(method, params, at, nil, nil)
}

// StartIf is Start that writes only when ok holds in the write order, up
// to its first byte; sent runs once that byte is out (writeIf). Else it
// answers ErrNotWritten.
func (p *Peer) StartIf(method string, params any, ok func() bool, sent func()) (*Pending, error) {
	return p.startIf(method, params, nil, ok, sent)
}

func (p *Peer) startIf(method string, params any, at func(Frame), ok func() bool, sent func()) (*Pending, error) {
	p.mu.Lock()
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return nil, err
	}
	p.next++
	id := json.RawMessage(strconv.FormatInt(p.next, 10))
	ch := make(chan Frame, 1)
	p.pending[idKey(id)] = ch
	if at != nil {
		p.answered[idKey(id)] = at
	}
	p.mu.Unlock()
	if err := p.writeIf(request{JSONRPC: "2.0", ID: id, Method: method, Params: params}, ok, sent); err != nil {
		p.mu.Lock()
		delete(p.pending, idKey(id))
		delete(p.answered, idKey(id))
		p.mu.Unlock()
		return nil, err
	}
	return &Pending{ID: id, ch: ch, p: p}, nil
}

// Wait returns the response frame. Ending ctx only stops this wait: nothing is
// sent, and Wait may be called again. A response that arrived before the peer
// disconnected is still returned.
func (c *Pending) Wait(ctx context.Context) (Frame, error) {
	select {
	case f := <-c.ch:
		c.ch <- f // keep it for a repeated Wait
		return f, nil
	default:
	}
	select {
	case f := <-c.ch:
		c.ch <- f
		return f, nil
	case <-c.p.done:
		select {
		case f := <-c.ch:
			c.ch <- f
			return f, nil
		default:
			return Frame{}, c.p.Err()
		}
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	}
}

// Decode turns a response frame into result or *RPCError.
func Decode(f Frame, result any) error {
	if f.Error != nil {
		return f.Error
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(f.Result, result); err != nil {
		return fmt.Errorf("acp: decode result: %w", err)
	}
	return nil
}

// Call is Start, Wait and Decode.
func (p *Peer) Call(ctx context.Context, method string, params, result any) error {
	c, err := p.Start(method, params)
	if err != nil {
		return err
	}
	f, err := c.Wait(ctx)
	if err != nil {
		return err
	}
	return Decode(f, result)
}

func (p *Peer) Notify(method string, params any) error {
	return p.write(request{JSONRPC: "2.0", Method: method, Params: params})
}

// NotifyIf is Notify that writes nothing unless ok holds before its first
// byte (writeIf): a false ok is ErrNotWritten.
func (p *Peer) NotifyIf(method string, params any, ok func() bool) error {
	return p.writeIf(request{JSONRPC: "2.0", Method: method, Params: params}, ok, nil)
}

// Respond answers an inbound request. A nil result is sent as JSON null.
func (p *Peer) Respond(id json.RawMessage, result any) error {
	if result == nil {
		result = json.RawMessage("null")
	}
	return p.write(response{JSONRPC: "2.0", ID: id, Result: result})
}

func (p *Peer) RespondError(id json.RawMessage, e *RPCError) error {
	return p.write(response{JSONRPC: "2.0", ID: id, Error: e})
}
