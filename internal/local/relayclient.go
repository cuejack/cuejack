package local

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/service"
)

// RelayOptions configure one stdio relay: `cuejack mcp` in an originator
// mode (mcp-relay.md).
type RelayOptions struct {
	// Dir is the state directory whose agent socket the relay uses; it
	// never connects anywhere else.
	Dir        string
	Descriptor RelayDescriptor
	In         io.Reader
	Out        io.Writer
	// Log takes the relay's diagnostics (stderr); stdout carries only MCP.
	Log io.Writer
	// Hold bounds how long a request waits for a connection to the daemon
	// before it fails unsent, counted from when the connection was lost;
	// zero is relayHold. After that, a request waits for one more
	// connection attempt, made at once.
	Hold time.Duration
	// Protocol is the relay protocol the relay asks for; zero is
	// RelayProtocol. Tests set another.
	Protocol int
	// WriteWait bounds each write to Out and to the daemon; zero is 30 s.
	// Tests set less.
	WriteWait time.Duration
	// readEnded, when set, runs after a link's reads end and before the
	// link is lost; tests widen that window with it.
	readEnded func()
}

const (
	// relayHold is the default Hold: about a daemon restart, well within a
	// client's tool timeout.
	relayHold = 5 * time.Second
	// relayDialWait bounds connecting and the bootstrap; relaySetupWait the
	// answer to the replayed initialize.
	relayDialWait  = 5 * time.Second
	relaySetupWait = 10 * time.Second
	relayBackoff   = 100 * time.Millisecond
	relayMaxWait   = 2 * time.Second
	// RelayErrorCode is the JSON-RPC error code of the errors the relay makes
	// itself: the daemon cannot be reached, a call's outcome is unknown, or
	// the client must reconnect.
	RelayErrorCode = -32000
)

// NewRelayInstance returns a fresh relay instance id.
func NewRelayInstance() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "mcp-" + hex.EncodeToString(b)
}

// Relay copies MCP frames between the client on In and Out and the daemon's
// MCP server on the agent socket, until In ends (and the answers to its
// requests are written) or ctx ends. It holds no tool, schema or result
// type: it reads of a frame only its JSON-RPC envelope, and of the
// handshake only what replaying it needs.
//
// Relay also stops when the client does not read Out for WriteWait, which
// is an error. Stopping closes the daemon link and In and Out where they
// can be closed, which releases a read or write still blocked on them. It
// does not wait for the stdin reader: a blocking read (a pipe or a terminal
// in blocking mode) does not end when the file is closed, and the reader
// does nothing once ctx ends, so it is left to the process's exit.
func Relay(ctx context.Context, o RelayOptions) error {
	if o.Hold == 0 {
		o.Hold = relayHold
	}
	if o.Protocol == 0 {
		o.Protocol = RelayProtocol
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	if o.Descriptor.Instance == "" {
		o.Descriptor.Instance = NewRelayInstance()
	}
	if o.WriteWait <= 0 {
		o.WriteWait = WriteWait
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Output stops on cancellation from outside (SIGTERM), on its own
	// failure, or once a graceful end has written every reply it owes; the
	// relay's own stop after input ends must not drop owed replies.
	outStop := make(chan struct{})
	stopOut := sync.OnceFunc(func() { close(outStop) })
	defer context.AfterFunc(parent, stopOut)()
	r := &relay{o: o, stop: ctx.Done(), changed: make(chan struct{}), kick: make(chan struct{}, 1), pending: map[string]relayCall{},
		server: map[string]serverCall{}, subs: map[string]*relaySub{}, downSince: time.Now(), down: errors.New("not connected yet")}
	var outErr error // set once, before cancel, by the writer that failed
	r.out = &lineWriter{w: &boundedWriter{w: o.Out, wait: o.WriteWait, stop: outStop, fail: func(err error) {
		if !errors.Is(err, errStopped) {
			outErr = fmt.Errorf("mcp relay: the client does not read its output (%v); stopping", err)
			r.logf("the client does not read its output (%v); stopping", err)
		}
		cancel()
		if c, ok := o.Out.(io.Closer); ok {
			c.Close()
		}
	}}}
	connecting := make(chan struct{})
	go func() {
		defer close(connecting)
		r.connect(ctx)
	}()
	go func() {
		<-ctx.Done() // the relay stops: so does its link, at once
		r.mu.Lock()
		link := r.link
		r.mu.Unlock()
		if link != nil {
			link.conn.Close()
		}
	}()
	err := r.readClient(ctx, readFrames(ctx, o.In))
	if err == nil {
		r.drain(ctx)
	}
	stopOut()
	cancel()
	r.mu.Lock()
	link := r.link
	r.mu.Unlock()
	if link != nil {
		link.conn.Close()
	}
	if c, ok := o.In.(io.Closer); ok {
		c.Close()
	}
	<-connecting
	r.out.mu.Lock() // a failed write has reported (outErr) before it unlocks
	defer r.out.mu.Unlock()
	if err == nil && outErr != nil {
		err = outErr
	}
	return err
}

// frame is one line from the client, or why there are no more.
type frame struct {
	line []byte
	err  error
}

// readFrames reads the client's frames in its own goroutine, so a relay
// that stops is never held by a read. The goroutine returns after its last
// frame, or at the first frame after ctx ended, which it drops.
func readFrames(ctx context.Context, in io.Reader) <-chan frame {
	frames := make(chan frame)
	go func() {
		br := bufio.NewReaderSize(in, 64<<10)
		for {
			line, err := readFrame(br)
			select {
			case frames <- frame{line, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return frames
}

type relay struct {
	o    RelayOptions
	out  *lineWriter
	stop <-chan struct{}

	mu sync.Mutex
	// changed is closed and replaced at every change of the state below.
	changed chan struct{}
	link    *relayLink // nil while down
	epoch   int
	// down says why there is no link, since downSince; fatal stops
	// recovery: every request fails with it.
	down      error
	downSince time.Time
	fatal     error
	// attempts counts the failed connection attempts; kick asks for the
	// next one at once.
	attempts int
	kick     chan struct{}
	// pending are the client's requests in flight, by their exact id;
	// server the daemon's requests to the client, by the id the client got.
	pending map[string]relayCall
	// owed counts the requests sent to the daemon whose reply (the daemon's
	// answer, or the relay's own error for a lost link) is not written to
	// the client yet; a cancelled one is owed nothing.
	owed int
	// seq numbers the dispatches of requests.
	seq    int64
	server map[string]serverCall
	// subs are the client's subscriptions the daemon acknowledged, by their
	// exact id, until the client cancels them or the daemon answers them.
	subs   map[string]*relaySub
	nextID int64
	// setup is the client's legacy handshake, to replay after a reconnect.
	setup relaySetup
	// catalog is the last connection's catalog.
	catalog RelayCatalog
	logged  string
}

type relayLink struct {
	conn    net.Conn
	r       *bufio.Reader
	out     *boundedWriter
	epoch   int
	catalog RelayCatalog
	// lost is set, under relay.mu, when lost has ended the link's requests;
	// a request still being written then is its writer's to end.
	lost bool
}

type relayCall struct {
	id     json.RawMessage
	epoch  int
	method string
	modern bool
	// seq is the dispatch; sending, that its write has not ended.
	seq     int64
	sending bool
	// initialize holds the params of an initialize request.
	initialize json.RawMessage
	// listen holds a subscriptions/listen request, to send again after a
	// reconnect once the daemon acknowledged it.
	listen []byte
}

// relaySub is an acknowledged subscription (subscriptions/listen).
type relaySub struct {
	id     json.RawMessage
	listen []byte
	// epoch is the link that has it; restoring, that it was sent there again
	// and its acknowledgment, which the client has had, is kept from it.
	epoch     int
	restoring bool
	// tools is whether the daemon agreed to tools list changes; told the
	// tool revision the client knows on this subscription.
	tools bool
	told  string
}

type serverCall struct {
	id    json.RawMessage
	epoch int
}

type relaySetup struct {
	params      json.RawMessage
	protocol    string
	listChanged bool
	initialized bool
}

// envelope is all the relay reads of a frame.
type envelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func (e envelope) hasID() bool { return len(e.ID) > 0 && string(e.ID) != "null" }

// idKey is a request id's identity: its exact JSON text, compacted. The
// daemon answers with the id it read, so 2^53+1 stays itself.
func idKey(id json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, id) != nil {
		return string(id)
	}
	return b.String()
}

// signal wakes every waiter on the state; the caller holds r.mu.
func (r *relay) signal() {
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *relay) logf(format string, args ...any) {
	fmt.Fprintf(r.o.Log, "cuejack mcp relay: "+format+"\n", args...)
}

// readClient handles the client's frames until In ends or ctx does.
func (r *relay) readClient(ctx context.Context, frames <-chan frame) error {
	for {
		var line []byte
		var err error
		select {
		case f := <-frames:
			line, err = f.line, f.err
		case <-ctx.Done():
			return nil
		}
		switch {
		case errors.Is(err, io.EOF):
			r.endStreams()
			return nil
		case errors.Is(err, acp.ErrFrameTooLarge):
			r.out.respondError(nil, acp.CodeInvalidRequest, fmt.Sprintf("message exceeds %d bytes; closing", acp.MaxFrame), nil)
			return fmt.Errorf("mcp relay: reading requests: %w", err)
		case err != nil:
			return fmt.Errorf("mcp relay: reading requests: %w", err)
		}
		if len(bytes.TrimSpace(line)) == 0 || ctx.Err() != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		var e envelope
		if err := json.Unmarshal(line, &e); err != nil {
			r.out.respondError(nil, acp.CodeParseError, "parse error: the line is not valid JSON", nil)
			continue
		}
		switch {
		case e.JSONRPC != "2.0" || (e.Method == "" && !e.hasID()):
			r.out.respondError(usableID(e.ID), acp.CodeInvalidRequest, "invalid request: not a JSON-RPC 2.0 message", nil)
		case e.Method == "tools/call" && e.hasID():
			// The one step that reads a frame's content: a call's files.
			// Every other byte goes unchanged.
			out, refused := r.attachFiles(ctx, e.Params, line)
			if refused != "" {
				r.out.toolError(e.ID, refused)
				continue
			}
			r.request(ctx, e, out)
		case e.Method != "" && e.hasID():
			r.request(ctx, e, line)
		case e.Method != "":
			r.notification(e, line)
		default:
			r.clientAnswer(e, line)
		}
	}
}

// endStreams cancels, at the end of the client's input, every events
// stream (events/stream) in flight, as the client's own cancellation
// would: a stream is answered only when it ends, its client is gone, and
// its final result is owed to no one (the spec's "Lifecycle"), so it
// never holds the relay's end.
func (r *relay) endStreams() {
	r.mu.Lock()
	var ids []json.RawMessage
	for _, call := range r.pending {
		if call.method == "events/stream" {
			ids = append(ids, call.id)
		}
	}
	r.mu.Unlock()
	for _, id := range ids {
		line := cancelled(id)
		var e envelope
		if json.Unmarshal(line, &e) == nil {
			r.notification(e, line)
		}
	}
}

// usableID is the id to answer an invalid message with: a string or a
// number, else none.
func usableID(id json.RawMessage) json.RawMessage {
	id = bytes.TrimSpace(id)
	if len(id) > 0 && strings.ContainsRune(`"-0123456789`, rune(id[0])) {
		return id
	}
	return nil
}

// request sends a client request to the daemon, waiting for a connection up
// to Hold. A request that cannot be sent is answered unsent. One of which
// no byte reached a link is not sent: it goes on the next link, within
// Hold. One of which any byte may have been written to a link that is lost
// has an unknown outcome and is never sent again.
func (r *relay) request(ctx context.Context, e envelope, line []byte) {
	call := relayCall{id: e.ID, method: e.Method, modern: modernRequest(e.Params)}
	if e.Method == "initialize" && !call.modern {
		call.initialize = append(json.RawMessage(nil), e.Params...)
	}
	if e.Method == "subscriptions/listen" && call.modern {
		call.listen = append([]byte(nil), line...)
	}
	key := idKey(e.ID)
	for {
		link, err := r.await(ctx)
		if err != nil {
			r.fail(call, err)
			return
		}
		r.mu.Lock()
		if r.link != link { // lost meanwhile: nothing was sent
			r.mu.Unlock()
			continue
		}
		r.seq++
		call.epoch, call.seq, call.sending = link.epoch, r.seq, true
		r.pending[key] = call
		r.owed++
		r.mu.Unlock()
		nothing, err := link.out.send(frameLine(line))
		r.mu.Lock()
		cur, mine := r.pending[key]
		mine = mine && cur.seq == call.seq // else answered or cancelled
		switch {
		case err == nil && !link.lost:
			// In flight: its answer, or lost, ends it.
			if mine {
				cur.sending = false
				r.pending[key] = cur
			}
			r.mu.Unlock()
			return
		case err != nil && nothing:
			// Not sent. The link is broken: no request goes on it again.
			if mine {
				delete(r.pending, key)
				r.owed--
			}
			r.drop(link, err)
			r.mu.Unlock()
			if !mine {
				return
			}
		default:
			// Written, wholly or in part, to a link that is lost or broken.
			if mine {
				delete(r.pending, key)
			}
			r.mu.Unlock()
			if mine {
				r.fail(call, unknownOutcome{})
				r.settle(1)
			}
			return
		}
	}
}

// await returns the live link, waiting while the connection is lost for
// less than Hold, and then for one more connection attempt.
func (r *relay) await(ctx context.Context) (*relayLink, error) {
	tried := -1
	for {
		r.mu.Lock()
		link, fatal, down, since, changed, attempts := r.link, r.fatal, r.down, r.downSince, r.changed, r.attempts
		r.mu.Unlock()
		switch {
		case fatal != nil:
			return nil, fatal
		case link != nil:
			return link, nil
		}
		left := time.Until(since.Add(r.o.Hold))
		if left <= 0 {
			switch {
			case tried < 0:
				tried = attempts
				select {
				case r.kick <- struct{}{}:
				default:
				}
			case attempts > tried:
				return nil, unsent{down}
			}
			left = relayDialWait + relaySetupWait
		}
		timer := time.NewTimer(left)
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return nil, unsent{down}
		}
		timer.Stop()
	}
}

// modernRequest reports whether params carry the modern era's
// per-request protocol version.
func modernRequest(params json.RawMessage) bool {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}
	_, ok := p.Meta["io.modelcontextprotocol/protocolVersion"]
	return ok
}

// notification forwards a client notification on the live link: a
// cancellation only for a request in flight there, which then expects no
// answer. While down a notification is dropped; the replay sends
// notifications/initialized again.
func (r *relay) notification(e envelope, line []byte) {
	r.mu.Lock()
	link := r.link
	switch e.Method {
	case "notifications/initialized":
		r.setup.initialized = true
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(e.Params, &p)
		key := idKey(p.RequestID)
		if sub, ok := r.subs[key]; ok {
			// The client ends it: it is never sent again, and the daemon
			// learns of it when it has it.
			delete(r.subs, key)
			if link == nil || sub.epoch != link.epoch {
				link = nil
			}
		} else if call, ok := r.pending[key]; !ok || link == nil || call.epoch != link.epoch {
			link = nil
		} else {
			delete(r.pending, key)
			r.owed--
			r.signal()
		}
	}
	r.mu.Unlock()
	if link != nil {
		_ = link.write(line)
	}
}

// clientAnswer forwards the client's answer to a daemon request of the live
// link, with the daemon's own id; an answer to an older link's request is
// dropped.
func (r *relay) clientAnswer(e envelope, line []byte) {
	key := idKey(e.ID)
	r.mu.Lock()
	call, ok := r.server[key]
	link := r.link
	if ok {
		delete(r.server, key)
	}
	r.mu.Unlock()
	if !ok || link == nil || call.epoch != link.epoch {
		return
	}
	if out, err := withID(line, call.id); err == nil {
		_ = link.write(out)
	}
}

// withID is the frame with another id; every other member stays as it was.
func withID(line []byte, id json.RawMessage) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return nil, err
	}
	m["id"] = id
	return encode(m)
}

// encode is v as JSON without HTML escaping, as every Cuejack frame is
// written, so values pass with their own bytes.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return b.Bytes(), err
}

// readDaemon copies the daemon's frames to the client until the link ends.
func (r *relay) readDaemon(link *relayLink) error {
	for {
		line, err := readFrame(link.r)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e envelope
		if err := json.Unmarshal(line, &e); err != nil || e.JSONRPC != "2.0" {
			return errors.New("the daemon sent a frame that is not JSON-RPC 2.0")
		}
		switch {
		case e.Method != "" && e.hasID():
			r.mu.Lock()
			r.nextID++
			id := json.RawMessage(strconv.Quote(fmt.Sprintf("cuejack-relay-%d-%d", link.epoch, r.nextID)))
			r.server[idKey(id)] = serverCall{id: e.ID, epoch: link.epoch}
			r.mu.Unlock()
			if out, err := withID(line, id); err == nil {
				r.out.write(out)
			}
		case e.Method == "notifications/subscriptions/acknowledged":
			r.acknowledged(link, e, line)
		case e.Method == "notifications/cancelled":
			r.serverCancelled(link, e)
			r.out.write(line)
		case e.Method != "":
			r.out.write(line)
		default:
			key := idKey(e.ID)
			r.mu.Lock()
			if sub, ok := r.subs[key]; ok && sub.epoch == link.epoch {
				// The daemon ended the subscription: the client gets the
				// answer, and it is not sent again.
				delete(r.subs, key)
				r.mu.Unlock()
				r.out.write(line)
				continue
			}
			call, ok := r.pending[key]
			if ok && call.epoch == link.epoch {
				delete(r.pending, key)
				if call.initialize != nil && len(e.Error) == 0 {
					r.setup = relaySetup{params: call.initialize, initialized: r.setup.initialized}
					r.setup.protocol, r.setup.listChanged = handshake(e.Result)
				}
			} else {
				ok = false // an answer of an older link, or to a cancelled request
			}
			r.mu.Unlock()
			if ok {
				r.out.write(line)
				r.settle(1)
			}
		}
	}
}

// acknowledged handles the daemon's acknowledgment of a subscription: the
// first one goes to the client, and the subscription is kept to send again
// on the next link. One for a subscription sent again is kept from the
// client, which has had it; if the tool list changed since the client last
// knew it, and the daemon agreed to tell of that, the client is told now on
// that subscription. One for a subscription the client has ended is
// cancelled at the daemon.
func (r *relay) acknowledged(link *relayLink, e envelope, line []byte) {
	var p struct {
		Meta struct {
			ID json.RawMessage `json:"io.modelcontextprotocol/subscriptionId"`
		} `json:"_meta"`
		Notifications struct {
			Tools bool `json:"toolsListChanged"`
		} `json:"notifications"`
	}
	_ = json.Unmarshal(e.Params, &p)
	key := idKey(p.Meta.ID)
	r.mu.Lock()
	if call, ok := r.pending[key]; ok && call.epoch == link.epoch && call.listen != nil {
		delete(r.pending, key)
		r.subs[key] = &relaySub{id: call.id, listen: call.listen, epoch: link.epoch, tools: p.Notifications.Tools, told: link.catalog.Tools}
		r.mu.Unlock()
		r.out.write(line)
		r.settle(1) // a subscription is owed no answer
		return
	}
	sub, ok := r.subs[key]
	if !ok || sub.epoch != link.epoch || !sub.restoring {
		_, asked := r.pending[key]
		r.mu.Unlock()
		if !ok && !asked && len(p.Meta.ID) > 0 {
			_ = link.write(cancelled(p.Meta.ID))
		}
		return
	}
	sub.restoring = false
	tell := sub.tools && p.Notifications.Tools && sub.told != link.catalog.Tools
	dropped := sub.tools && !p.Notifications.Tools
	if dropped {
		sub.tools = false
	}
	if tell {
		sub.told = link.catalog.Tools
	}
	id := sub.id
	r.mu.Unlock()
	if dropped {
		r.logf("the daemon no longer tells of tool list changes on subscription %s", id)
	}
	if tell {
		b, _ := encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed",
			"params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/subscriptionId": id}}})
		r.out.write(b)
		r.logf("the tool list changed; the client was told on subscription %s", id)
	}
}

// serverCancelled handles the daemon's notifications/cancelled, which ends
// a subscription (spec 2026-07-28, basic/patterns/cancellation): one of
// this link is never sent again, and one not acknowledged yet is owed no
// answer.
func (r *relay) serverCancelled(link *relayLink, e envelope) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(e.Params, &p)
	key := idKey(p.RequestID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if sub, ok := r.subs[key]; ok && sub.epoch == link.epoch {
		delete(r.subs, key)
		return
	}
	if call, ok := r.pending[key]; ok && call.epoch == link.epoch && call.listen != nil && !call.sending {
		delete(r.pending, key)
		r.owed--
		r.signal()
	}
}

// cancelled is a notifications/cancelled frame for the request id.
func cancelled(id json.RawMessage) []byte {
	b, _ := encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}})
	return b
}

// handshake reads of an initialize result the protocol version and whether
// the client was told of list changes.
func handshake(result json.RawMessage) (protocol string, listChanged bool) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools struct {
				ListChanged bool `json:"listChanged"`
			} `json:"tools"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(result, &p)
	return p.ProtocolVersion, p.Capabilities.Tools.ListChanged
}

// connect keeps a link to the daemon until ctx ends or recovery stops.
func (r *relay) connect(ctx context.Context) {
	wait := relayBackoff
	for ctx.Err() == nil {
		link, err := r.dial(ctx)
		if err == nil {
			if err = r.replay(link); err != nil {
				link.conn.Close()
			}
		}
		if err != nil {
			var stop fatal
			stopped := errors.As(err, &stop)
			r.mu.Lock()
			r.down = err
			r.attempts++
			if stopped {
				r.fatal = err
			}
			r.signal()
			r.mu.Unlock()
			r.logOnce(err.Error())
			if stopped {
				r.endSubs(err)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-r.kick:
			case <-time.After(wait):
			}
			wait = min(2*wait, relayMaxWait)
			continue
		}
		wait = relayBackoff
		if ctx.Err() != nil {
			link.conn.Close()
			return
		}
		r.up(link)
		err = r.readDaemon(link)
		// The link has no way back now: no request is given to it, even if
		// the daemon would still read one.
		r.mu.Lock()
		r.drop(link, err)
		r.mu.Unlock()
		if r.o.readEnded != nil {
			r.o.readEnded()
		}
		link.conn.Close()
		r.lost(link, err)
	}
}

func (r *relay) logOnce(line string) {
	r.mu.Lock()
	seen := r.logged == line
	r.logged = line
	r.mu.Unlock()
	if !seen {
		r.logf("%s", line)
	}
}

// endSubs ends every subscription with err, when recovery stops.
func (r *relay) endSubs(err error) {
	r.mu.Lock()
	subs := r.subs
	r.subs = map[string]*relaySub{}
	r.mu.Unlock()
	for _, sub := range subs {
		r.out.respondError(sub.id, RelayErrorCode, err.Error(), nil)
	}
}

// up makes link the live one, sends it the client's subscriptions again,
// and tells a legacy client whose tool list changed since the last link,
// where it was told that it may. A subscription is told when the daemon
// acknowledges it again (acknowledged).
func (r *relay) up(link *relayLink) {
	r.mu.Lock()
	before := r.catalog
	r.catalog, r.link, r.epoch, r.logged = link.catalog, link, link.epoch, ""
	setup := r.setup
	var again [][]byte
	subscribed := false
	for _, sub := range r.subs {
		sub.epoch, sub.restoring = link.epoch, true
		again = append(again, sub.listen)
		subscribed = subscribed || sub.tools
	}
	r.signal()
	r.mu.Unlock()
	r.logf("connected to the daemon (catalog %s)", link.catalog.Catalog)
	for _, line := range again {
		_ = link.write(line)
	}
	switch {
	case before.Tools == "" || before.Catalog == link.catalog.Catalog:
	case before.Tools != link.catalog.Tools && setup.params != nil && setup.listChanged:
		r.out.write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`))
		r.logf("the tool list changed; the client was told (notifications/tools/list_changed)")
	case before.Tools != link.catalog.Tools && subscribed:
	case before.Tools != link.catalog.Tools:
		r.logf("the tool list changed; this client cannot be told: it sees the new list when it lists the tools again or reconnects")
	default:
		r.logf("the instructions changed; the client sees them when it reconnects")
	}
}

// lost ends link: its requests in flight get an unknown outcome, and the
// daemon's requests to the client are forgotten.
func (r *relay) lost(link *relayLink, err error) {
	var calls []relayCall
	r.mu.Lock()
	link.lost = true
	r.drop(link, err)
	for key, call := range r.pending {
		if call.epoch == link.epoch && !call.sending { // a request being written is its writer's
			calls = append(calls, call)
			delete(r.pending, key)
		}
	}
	for key, call := range r.server {
		if call.epoch == link.epoch {
			delete(r.server, key)
		}
	}
	r.signal()
	r.mu.Unlock()
	select {
	case <-r.stop:
		// The relay ends (its client closed input, or a signal) and closed
		// the link itself: a normal end, not a lost daemon.
	default:
		r.logf("lost the connection to the daemon: %v", err)
	}
	for _, call := range calls {
		r.fail(call, unknownOutcome{})
	}
	r.settle(len(calls))
}

// drop makes link no longer the live one, so no request is given to it;
// the caller holds r.mu.
func (r *relay) drop(link *relayLink, err error) {
	if r.link == link {
		r.link, r.down, r.downSince = nil, fmt.Errorf("the connection to the daemon ended (%v)", err), time.Now()
	}
	r.signal()
}

// settle records that n owed replies were written, or that their writes
// failed (a failed write stops the relay).
func (r *relay) settle(n int) {
	r.mu.Lock()
	r.owed -= n
	r.signal()
	r.mu.Unlock()
}

// drain waits until every reply owed to the client was written: an answer,
// or the error of a lost link. A failed write or cancellation ends it.
func (r *relay) drain(ctx context.Context) {
	for {
		r.mu.Lock()
		n, changed := r.owed, r.changed
		r.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

// Relay errors. An unsent request was never sent; an unknown outcome was
// sent and its answer lost; a fatal error stops recovery.
type (
	unsent         struct{ why error }
	unknownOutcome struct{}
	fatal          struct{ message string }
)

func (u unsent) Error() string {
	return "the Cuejack daemon cannot be reached: " + u.why.Error() + ". The request was not sent; call again later"
}

func (unknownOutcome) Error() string {
	return "the connection to the Cuejack daemon ended before the answer came. The outcome is unknown: the call may have been done. " +
		"Read the state before you call again. To retry, call again with the same key, or repeat the identical call within 10 minutes; it returns the original if this one was recorded"
}

func (f fatal) Error() string { return f.message }

// fail answers a request the daemon did not answer: a tool call with an
// unavailable tool error, anything else with a JSON-RPC error. It
// never claims success.
func (r *relay) fail(call relayCall, err error) {
	message := err.Error()
	if call.method != "tools/call" {
		r.out.respondError(call.id, RelayErrorCode, message, nil)
		return
	}
	result := map[string]any{"content": []any{map[string]any{"type": "text", "text": string(service.Unavailable) + ": " + message}},
		"isError": true, "structuredContent": map[string]any{"error": map[string]any{"code": service.Unavailable, "message": message}}}
	if call.modern {
		result["resultType"] = "complete"
	}
	r.out.respond(call.id, result)
}

// dial opens a link: the agent socket, the bootstrap, the switch to MCP
// frames. A daemon that does not serve this relay protocol is an error
// that says so; there is no fallback.
func (r *relay) dial(ctx context.Context) (*relayLink, error) {
	ctx, cancel := context.WithTimeout(ctx, relayDialWait)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", SocketPath(r.o.Dir, service.Agent))
	if err != nil {
		return nil, fmt.Errorf("the daemon is not running at %s", r.o.Dir)
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	body, _ := json.Marshal(r.o.Descriptor)
	req, _ := http.NewRequest("POST", "http://cuejack"+relayPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", relayUpgrade)
	req.Header.Set(headerRelayProtocol, strconv.Itoa(r.o.Protocol))
	br := bufio.NewReaderSize(conn, 64<<10)
	var resp *http.Response
	if err = req.Write(conn); err == nil {
		resp, err = http.ReadResponse(br, req)
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("the daemon did not answer the relay: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer conn.Close()
		var e service.Error
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusUpgradeRequired && e.Message != "":
			// The daemon is of another build: no retry cures it.
			return nil, fatal{"the Cuejack daemon refused the relay: " + e.Message}
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
			return nil, errors.New("this Cuejack daemon is older than this cuejack and serves no MCP relay. " +
				"The owner restarts the daemon with the cuejack that is installed now")
		case e.Message != "":
			return nil, fmt.Errorf("the daemon refused the relay: %s: %s", e.Code, e.Message)
		}
		return nil, fmt.Errorf("the daemon refused the relay with HTTP %d", resp.StatusCode)
	}
	_ = conn.SetDeadline(time.Time{})
	r.mu.Lock()
	r.epoch++
	epoch := r.epoch
	r.mu.Unlock()
	out := &boundedWriter{w: conn, wait: r.o.WriteWait, stop: r.stop, fail: func(error) { conn.Close() }}
	catalog := RelayCatalog{Catalog: resp.Header.Get(headerRelayCatalog), Tools: resp.Header.Get(headerRelayTools)}
	return &relayLink{conn: conn, r: br, out: out, epoch: epoch, catalog: catalog}, nil
}

// replay sends a new link the client's legacy handshake, under an id of
// the relay's own, and keeps its answer from the client. A daemon that
// refuses it, or settles another protocol version, cannot serve this
// client: recovery stops and the client must reconnect.
func (r *relay) replay(link *relayLink) error {
	r.mu.Lock()
	setup := r.setup
	r.mu.Unlock()
	if setup.params == nil {
		return nil
	}
	id := strconv.Quote(fmt.Sprintf("cuejack-relay-setup-%d", link.epoch))
	frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"initialize","params":%s}`, id, setup.params)
	if err := link.write([]byte(frame)); err != nil {
		return err
	}
	_ = link.conn.SetReadDeadline(time.Now().Add(relaySetupWait))
	for {
		line, err := readFrame(link.r)
		if err != nil {
			return fmt.Errorf("the daemon did not answer the replayed handshake: %v", err)
		}
		var e envelope
		if json.Unmarshal(line, &e) != nil || idKey(e.ID) != id || e.Method != "" {
			continue // nothing else is due before the handshake's answer
		}
		if len(e.Error) > 0 {
			return fatal{"the restarted Cuejack daemon refused this client's MCP handshake (" + string(e.Error) +
				"). Restart the MCP client to connect again"}
		}
		if protocol, _ := handshake(e.Result); protocol != setup.protocol {
			return fatal{fmt.Sprintf("the restarted Cuejack daemon cannot serve MCP protocol %s, which this client uses (it offers %s). "+
				"Restart the MCP client to connect again", setup.protocol, protocol)}
		}
		break
	}
	_ = link.conn.SetReadDeadline(time.Time{})
	if setup.initialized {
		return link.write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	}
	return nil
}

// write sends one frame to the daemon (boundedWriter). A write that fails
// closes the link, which then ends as a lost connection.
func (l *relayLink) write(line []byte) error {
	_, err := l.out.Write(frameLine(line))
	return err
}

// frameLine is line ended by one newline.
func frameLine(line []byte) []byte {
	return append(bytes.TrimRight(line, "\r\n"), '\n')
}

// lineWriter writes whole frames to the client, one at a time, through a
// boundedWriter: a write that fails or does not end in time stops the
// relay, and nothing more is written.
type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lineWriter) write(line []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.w.Write(append(bytes.TrimRight(line, "\r\n"), '\n'))
}

func (l *lineWriter) respond(id json.RawMessage, result any) {
	if id == nil {
		id = json.RawMessage("null")
	}
	b, _ := encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	l.write(b)
}

func (l *lineWriter) respondError(id json.RawMessage, code int, message string, data json.RawMessage) {
	if id == nil {
		id = json.RawMessage("null")
	}
	e := map[string]any{"code": code, "message": message}
	if data != nil {
		e["data"] = data
	}
	b, _ := encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": e})
	l.write(b)
}

// readFrame reads one newline-delimited frame of at most acp.MaxFrame bytes.
func readFrame(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > acp.MaxFrame {
			return nil, acp.ErrFrameTooLarge
		}
		line = append(line, chunk...)
		switch {
		case err == nil:
			return bytes.TrimRight(line, "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(bytes.TrimSpace(line)) > 0:
			return line, nil
		default:
			return nil, err
		}
	}
}
