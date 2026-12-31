package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// The MCP relay (mcp-relay.md): `cuejack mcp` in an originator mode is a
// stdio relay, and the daemon serves the originator MCP server to it over
// one upgraded connection on the agent socket. The relay sends one
// POST relayPath with its descriptor and the Upgrade headers; the daemon
// answers 101 with the catalog revisions, and from then on the connection
// carries newline-delimited MCP frames both ways, opaque to this package.
const (
	// RelayProtocol is the relay protocol this binary speaks: the bootstrap
	// and the framing. An incompatible change needs a new number, and
	// relays of another number are refused, never served by old code.
	RelayProtocol = 1

	relayPath           = "/v1/mcp/relay"
	relayUpgrade        = "cuejack-mcp-relay"
	headerRelayProtocol = "Cuejack-Relay-Protocol"
	headerRelayCatalog  = "Cuejack-Relay-Catalog"
	headerRelayTools    = "Cuejack-Relay-Tools"

	// maxRelays bounds the relay connections a daemon serves at once.
	maxRelays = 256
	// WriteWait bounds one write on every MCP stream (boundedWriter): the
	// relay's, and the executor bridge's stdout.
	WriteWait = 30 * time.Second
)

// RelayDescriptor is everything a relay tells the daemon about itself: the
// allowlisted launch facts of its `cuejack mcp` process. Exactly one mode:
// Client (a harness plugin that binds its own calls), Originator (a fixed
// originator) or Join. Home is the harness home of a --client relay whose
// binding takes one (harness.Binding.TakesHome), as the relay was
// configured with it. Executor says the relay runs inside an executor
// session (CUEJACK_ROLE=executor). Instance is a random id of the relay
// process, which stays the same across reconnects: the joined connection
// generation and a Loader's load and waiter id. Process is what a --client
// relay says of its own process and its parent, display and end evidence
// only. Build is accepted and not read: the relays of open sessions send
// it, and without it this strict form would refuse them. No field
// selects authority: the agent socket fixes it.
type RelayDescriptor struct {
	Instance   string `json:"instance"`
	Client     string `json:"client,omitempty"`
	Originator string `json:"originator,omitempty"`
	Join       bool   `json:"join,omitempty"`
	Home       string `json:"home,omitempty"`
	Executor   bool   `json:"executor,omitempty"`
	// Incarnation is the executor session's host incarnation
	// (CUEJACK_SESSION_INCARNATION) of an Executor relay: its calls carry
	// the origin of that session's context (service-grants.md).
	Incarnation string               `json:"incarnation,omitempty"`
	Process     *harness.LoadProcess `json:"process,omitempty"`
	Build       string               `json:"build,omitempty"`
}

// RelayCatalog names what the daemon serves a relay. Catalog is a revision
// of the tool names, descriptions, schemas and instructions; Tools of the
// tools alone, so a relay tells a client of a changed list only when the
// tools changed.
type RelayCatalog struct {
	Catalog string
	Tools   string
}

// MCPRelay is the daemon's originator MCP server (mcp.Relayed): Accept
// checks a descriptor and returns the session that serves its connection.
// A *service.Error refuses the relay with its code and message.
type MCPRelay interface {
	Accept(ctx context.Context, d RelayDescriptor) (RelaySession, error)
}

// RelaySession serves the MCP frames of one relay connection until ctx ends
// or the connection does.
type RelaySession interface {
	Catalog() RelayCatalog
	Serve(ctx context.Context, r io.Reader, w io.Writer) error
}

// relays serves relay connections and tracks them: http.Server.Shutdown
// does not know hijacked connections, so the daemon stops them itself
// before it closes the ledger.
type relays struct {
	mcp       MCPRelay
	writeWait time.Duration
	ctx       context.Context
	stop      context.CancelFunc
	mu        sync.Mutex
	active    int
	wg        sync.WaitGroup
}

func newRelays(ctx context.Context, m MCPRelay, writeWait time.Duration) *relays {
	ctx, stop := context.WithCancel(ctx)
	if writeWait <= 0 {
		writeWait = WriteWait
	}
	return &relays{mcp: m, writeWait: writeWait, ctx: ctx, stop: stop}
}

// close ends every relay connection and waits for their requests to end.
func (rs *relays) close() {
	if rs == nil {
		return
	}
	rs.stop()
	rs.wg.Wait()
}

func (rs *relays) enter() bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.active >= maxRelays || rs.ctx.Err() != nil {
		return false
	}
	rs.active++
	rs.wg.Add(1)
	return true
}

func (rs *relays) leave() {
	rs.mu.Lock()
	rs.active--
	rs.mu.Unlock()
	rs.wg.Done()
}

// serve is the relay route: agent socket only, the relay protocol of this
// binary only, then the descriptor, then the switch to MCP frames.
func (rs *relays) serve(role service.Role) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case role != service.Agent:
			respond(w, r, nil, &service.Error{Code: service.PermissionDenied, Message: "the MCP relay is served on the agent socket only"})
			return
		case rs == nil || rs.mcp == nil:
			respond(w, r, nil, &service.Error{Code: service.Unavailable, Message: "this daemon does not serve the MCP relay"})
			return
		case r.Header.Get("Upgrade") != relayUpgrade:
			respond(w, r, nil, invalid("the MCP relay needs Upgrade: "+relayUpgrade))
			return
		}
		// A relay of another protocol, or one whose bootstrap this daemon
		// cannot read, is of another build: a relay outlives a deploy, and
		// the only cure is a new relay.
		refuseBuild := func() {
			writeJSON(w, http.StatusUpgradeRequired, &service.Error{Code: service.Unavailable, Message: fmt.Sprintf(
				"this Cuejack daemon serves relay protocol %d, and this relay is of another build (protocol %q). Restart the MCP client, so that it starts the cuejack that is installed now",
				RelayProtocol, r.Header.Get(headerRelayProtocol))})
		}
		if v, err := strconv.Atoi(r.Header.Get(headerRelayProtocol)); err != nil || v != RelayProtocol {
			refuseBuild()
			return
		}
		var d RelayDescriptor
		if err := decodeOne(http.MaxBytesReader(w, r.Body, 64<<10), &d); err != nil {
			refuseBuild()
			return
		}
		if !rs.enter() {
			respond(w, r, nil, &service.Error{Code: service.Unavailable, Message: "the daemon is stopping or serves too many MCP relays"})
			return
		}
		defer rs.leave()
		session, err := rs.mcp.Accept(rs.ctx, d)
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		conn, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		defer conn.Close()
		// The server's general deadlines would cut a 50 s notices wait.
		_ = conn.SetDeadline(time.Time{})
		c := session.Catalog()
		_, err = fmt.Fprintf(buf, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: Upgrade\r\n%s: %d\r\n%s: %s\r\n%s: %s\r\n\r\n",
			relayUpgrade, headerRelayProtocol, RelayProtocol, headerRelayCatalog, c.Catalog, headerRelayTools, c.Tools)
		if err == nil {
			err = buf.Flush()
		}
		if err != nil {
			return
		}
		ctx, cancel := context.WithCancel(rs.ctx)
		defer cancel()
		go func() {
			<-ctx.Done()
			conn.Close() // ends the reads of a session that stops
		}()
		// A write that fails or does not end in time leaves a partial frame:
		// the connection ends, and with it the session and its requests.
		out := &boundedWriter{w: conn, wait: rs.writeWait, stop: ctx.Done(), fail: func(error) { conn.Close() }}
		_ = session.Serve(ctx, buf.Reader, out)
	}
}

// boundedWriter writes frames to a stream whose peer may stop reading.
// Each write ends within wait, or at once when stop is closed. A write that
// fails, is short or does not end in time breaks the stream for good: fail
// runs once, and must close the stream, which also releases the write
// still blocked on it, and every later write fails without touching the
// stream, so no frame is ever appended to a partial one. Writes go one at
// a time.
type boundedWriter struct {
	w    io.Writer
	wait time.Duration
	stop <-chan struct{}
	fail func(error)
	mu   sync.Mutex
	err  error
}

// errStopped is a write refused because its stream stops.
var errStopped = errors.New("the stream stops")

// BoundedWriter returns a boundedWriter on w: each write ends within wait,
// or at once when stop is closed; the first that fails breaks the stream,
// runs fail (which must close w) and fails every later write. A write
// already started on w is left to end when w is closed or the process
// exits; nothing is written after it.
func BoundedWriter(w io.Writer, wait time.Duration, stop <-chan struct{}, fail func(error)) io.Writer {
	return &boundedWriter{w: w, wait: wait, stop: stop, fail: fail}
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if _, err := b.send(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// send is Write that also says whether nothing of p reached the stream:
// the stream was broken before, or the write ended having written no
// byte. A write that does not end in time, or is cut off by stop, may
// have written some.
func (b *boundedWriter) send(p []byte) (nothing bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sendLocked(p, nil)
}

// WriteIf writes p only if ok holds before its first byte (an
// acp.ConditionalWriter): a false ok is acp.ErrNotWritten and leaves the
// stream as it was. On an output the runtime polls, ok is asked before
// each attempt at the first byte; the rest is written as Write writes. On
// another output nothing says when the first byte went, so the write is
// bounded by ok too: a write still going when ok fails breaks the stream,
// as one past wait does. sent runs once the first byte is out (on another
// output, as the write begins).
func (b *boundedWriter) WriteIf(p []byte, ok func() bool, sent func()) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return b.err
	}
	if !ok() {
		return acp.ErrNotWritten
	}
	if !acp.Polled(b.w) {
		if sent != nil {
			sent()
		}
		_, err := b.sendLocked(p, ok)
		return err
	}
	rest, err := acp.FirstByte(b.w, p, ok)
	switch {
	case errors.Is(err, acp.ErrNotWritten):
		return err
	case err != nil:
		b.broke(err)
		return err
	}
	if sent != nil {
		sent()
	}
	if len(rest) == 0 {
		return nil
	}
	_, err = b.sendLocked(rest, nil)
	return err
}

// broke breaks the stream for good with err.
func (b *boundedWriter) broke(err error) {
	b.err = err
	if b.fail != nil {
		b.fail(err)
	}
}

// sendLocked is send under b.mu; until, when set, also bounds the write:
// it is asked every 20 ms, and a write still going when it fails breaks
// the stream.
func (b *boundedWriter) sendLocked(p []byte, until func() bool) (nothing bool, err error) {
	if b.err != nil {
		return true, b.err
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1) // the writer never waits to report
	go func() {
		n, err := b.w.Write(p)
		if err == nil && n < len(p) {
			err = io.ErrShortWrite
		}
		done <- result{n, err}
	}()
	timer := time.NewTimer(b.wait)
	defer timer.Stop()
	var tick <-chan time.Time
	if until != nil {
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		tick = t.C
	}
	for err == nil {
		select {
		case r := <-done:
			nothing, err = r.n == 0, r.err
			if err == nil {
				return false, nil
			}
		case <-timer.C:
			err = fmt.Errorf("a write did not end within %s: the peer does not read", b.wait)
		case <-tick:
			if !until() {
				err = errors.New("a write did not end in its bound: the peer does not read")
			}
		case <-b.stop:
			err = errStopped
		}
	}
	b.broke(err)
	return nothing, err
}
