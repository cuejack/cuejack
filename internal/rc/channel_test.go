package rc_test

import (
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/wire"
)

// peer is a synthetic device on a native channel: the Go side of
// protocol v2 (Noise IK and framing), with a reader of the Mac's
// messages.
type peer struct {
	t    *testing.T
	conn *relay.Conn
	id   uint64
	in   chan any
	end  chan error
}

func newPeer(t *testing.T, conn *relay.Conn) *peer {
	p := &peer{t: t, conn: conn, in: make(chan any, 64), end: make(chan error, 1)}
	go func() {
		for {
			msg, err := conn.Recv(context.Background())
			if err == nil {
				var v any
				if v, err = relay.DecodeChannelFromMac(msg); err == nil {
					p.in <- v
					continue
				}
			}
			p.end <- err
			close(p.in)
			return
		}
	}()
	t.Cleanup(func() { conn.Close(context.Background(), relay.CloseNormal) })
	return p
}

type encoder interface{ Encode() ([]byte, error) }

// send sends m. A Send that the Mac's close overtook returns that close
// (relay.Conn orders the end against completion); it is the channel's
// end, which the reader then gives to closed or recv.
func (p *peer) send(m encoder) {
	p.t.Helper()
	b, err := m.Encode()
	if err != nil {
		p.t.Fatal(err)
	}
	var ce *relay.CloseError
	if err := p.conn.Send(context.Background(), b); err != nil && !errors.As(err, &ce) {
		p.t.Fatal(err)
	}
}

// recv is the Mac's next message within d; nil when none came.
func (p *peer) recv(d time.Duration) any {
	p.t.Helper()
	select {
	case v, ok := <-p.in:
		if !ok {
			p.t.Fatalf("the channel ended: %v", <-p.end)
		}
		return v
	case <-time.After(d):
		return nil
	}
}

// callID sends a call and returns its id.
func (p *peer) callID(op, args string) uint64 {
	p.t.Helper()
	p.id++
	p.send(relay.Call{ID: p.id, Op: op, Args: []byte(args)})
	return p.id
}

// call sends a call and returns its reply; no other message may come
// first.
func (p *peer) call(op, args string) relay.Reply {
	p.t.Helper()
	id := p.callID(op, args)
	r, ok := p.recv(20 * time.Second).(relay.Reply)
	if !ok || r.ID != id {
		p.t.Fatalf("%s: %+v", op, r)
	}
	return r
}

// expect sends a call, wants its status and returns its body.
func (p *peer) expect(name, op, args string, want int) string {
	p.t.Helper()
	r := p.call(op, args)
	if r.Status != want {
		p.t.Fatalf("%s = %d, want %d: %s", name, r.Status, want, r.Body)
	}
	return string(r.Body)
}

// event waits for the next message, which must be an event of k.
func (p *peer) event(k relay.Stream) relay.Event {
	p.t.Helper()
	e, ok := p.recv(20 * time.Second).(relay.Event)
	if !ok || e.Stream != k {
		p.t.Fatalf("want an event of stream %d: %+v", k, e)
	}
	return e
}

// quiet says that no message comes within d.
func (p *peer) quiet(d time.Duration) {
	p.t.Helper()
	if v := p.recv(d); v != nil {
		p.t.Fatalf("unexpected %+v", v)
	}
}

// closed waits for the channel's end, which must be the Mac's close with
// code and the next thing the peer sees: any message before the close
// fails the test, so a caller reads expected messages first.
func (p *peer) closed(code relay.CloseCode) {
	p.t.Helper()
	select {
	case v, ok := <-p.in:
		if ok {
			p.t.Fatalf("got %T %+v before close %d", v, v, code)
		}
		var ce *relay.CloseError
		if err := <-p.end; !errors.As(err, &ce) || ce.Code != code {
			p.t.Fatalf("end = %v, want close %d", err, code)
		}
	case <-time.After(20 * time.Second):
		p.t.Fatalf("no close %d", code)
	}
}

// clientWS is a relay.Transport over the device's WebSocket.
type clientWS struct{ c *websocket.Conn }

func (t clientWS) Send(ctx context.Context, f []byte) error {
	return t.c.Write(ctx, websocket.MessageBinary, f)
}
func (t clientWS) Recv(ctx context.Context) ([]byte, error) {
	_, b, err := t.c.Read(ctx)
	return b, err
}
func (t clientWS) Close() error { return t.c.CloseNow() }

// direct opens a native channel on the direct route of the server at
// url, with host as the Host header ("" for the URL's).
func direct(url, host string, priv *ecdh.PrivateKey, mac *relay.MacKey) (*relay.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+rc.ChannelPath, &websocket.DialOptions{Host: host})
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(relay.MaxFrame)
	return relay.Dial(ctx, clientWS{ws}, relay.ClientConfig{Key: priv, MacKey: mac.Public()})
}

// route is one of the two routes to a rig's native channel.
type route struct {
	name string
	r    *rig
	open func(*ecdh.PrivateKey) (*relay.Conn, error)
}

func routes(t *testing.T, o rigOptions) []func() route {
	return []func() route{
		func() route {
			r := newRigWith(t, o)
			return route{"direct", r, func(k *ecdh.PrivateKey) (*relay.Conn, error) { return direct(r.url, "", k, r.mac) }}
		},
		func() route {
			l := newLoopWith(t, o)
			return route{"relay", l.r, func(k *ecdh.PrivateKey) (*relay.Conn, error) { return l.open(k) }}
		},
	}
}

func TestChannelIdentity(t *testing.T) {
	t.Parallel()
	for _, mk := range routes(t, rigOptions{}) {
		rt := mk()
		t.Run(rt.name, func(t *testing.T) {
			r := rt.r
			if _, err := rt.open(genKey(t)); !isReject(err, relay.RejectUnknownKey) {
				t.Fatalf("unknown key: %v", err)
			}
			priv := genKey(t)
			r.pairKey("phone", priv)
			conn, err := rt.open(priv)
			if err != nil {
				t.Fatal(err)
			}
			p := newPeer(t, conn)
			if resp := p.call("task.read", `{"id":"task_none"}`); resp.Status != 404 {
				t.Fatalf("read = %+v", resp)
			}
			p.send(relay.Ping{N: 7})
			if pong, ok := p.recv(5 * time.Second).(relay.Pong); !ok || pong.N != 7 {
				t.Fatalf("pong = %+v", pong)
			}
			// A key of no device while a code is live finishes the
			// handshake; it may only pair, so a read closes it with 3.
			code := r.enroll("tablet")
			tablet := genKey(t)
			stranger, err := rt.open(tablet)
			if err != nil {
				t.Fatal(err)
			}
			sp := newPeer(t, stranger)
			sp.callID("status.read", ``)
			sp.closed(relay.CloseRevoked)
			// The code is not spent: the same key pairs on a new channel,
			// which then reads and writes as the device.
			paired, err := rt.open(tablet)
			if err != nil {
				t.Fatal(err)
			}
			tp := newPeer(t, paired)
			tp.expect("pair", "pair", `{"code":"`+code+`"}`, 200)
			var v rc.View
			if body := tp.expect("status", "status.read", ``, 200); json.Unmarshal([]byte(body), &v) != nil || v.Device != "tablet" {
				t.Fatalf("status = %s", body)
			}
			user, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
			if err != nil {
				t.Fatal(err)
			}
			tp.expect("input", "agent.input", `{"handle":"`+user.Handle+`","text":"hi","key":"k1"}`, 200)

			if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, r.deviceID("phone")); err != nil {
				t.Fatal(err)
			}
			p.send(relay.Ping{N: 8})
			p.closed(relay.CloseRevoked)
			if _, err := rt.open(priv); !isReject(err, relay.RejectUnknownKey) {
				t.Fatalf("a revoked key with no live code: %v", err)
			}
		})
	}
}

// failingConversation holds a conversation read until released, then
// fails it.
type failingConversation struct {
	rc.Owner
	entered chan struct{}
	release chan struct{}
}

func (g *failingConversation) Conversation(ctx context.Context, _ service.ConversationRequest) (service.Conversation, error) {
	close(g.entered)
	select {
	case <-g.release:
	case <-ctx.Done():
		return service.Conversation{}, ctx.Err()
	}
	return service.Conversation{}, &service.Error{Code: service.NotFound, Message: "The agent is no longer available."}
}

// The device is revoked while its read waits.
func TestChannelRevokedDeviceGetsCloseNotErrorEvent(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"direct", "relay"} {
		t.Run(name, func(t *testing.T) {
			g := &failingConversation{entered: make(chan struct{}), release: make(chan struct{})}
			rt := routes(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g }})[i]()
			priv := genKey(t)
			rt.r.pairKey("phone", priv)
			conn, err := rt.open(priv)
			if err != nil {
				t.Fatal(err)
			}
			p := newPeer(t, conn)
			p.send(relay.Sub{Stream: relay.StreamConversation, Handle: "agent"})
			<-g.entered
			if _, err := rt.r.svc.RevokeDevice(context.Background(), service.Owner, rt.r.deviceID("phone")); err != nil {
				t.Fatal(err)
			}
			close(g.release)
			p.closed(relay.CloseRevoked)
		})
	}
}

func TestChannelDirectRoute(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	if _, err := direct(r.url, "evil.example", priv, r.mac); err == nil {
		t.Fatal("another host opened a channel")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.url, "http")+rc.ChannelPath,
		&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("cross-site origin = %v %v", resp, err)
	}
	if conn, err := direct(r.url, tailnetHost, priv, r.mac); err != nil {
		t.Fatalf("owner host: %v", err)
	} else {
		conn.Close(context.Background(), relay.CloseNormal)
	}

	// The listener's deadlines are held until the channel is open, then
	// armed: the proof is by order, not by a margin (heldDeadlines).
	p, held := heldChannel(t, r, priv, nil)
	time.Sleep(time.Until(held.arm()))
	if resp := p.call("status.read", ``); resp.Status != 200 {
		t.Fatalf("after the deadlines = %d %s", resp.Status, resp.Body)
	}

	// The daemon's stop closes the channel with code 4.
	life, stop := context.WithCancel(context.Background())
	srv := httptest.NewUnstartedServer(r.server)
	srv.Config.BaseContext = func(net.Listener) context.Context { return life }
	srv.Start()
	defer srv.Close()
	conn, err := direct(srv.URL, tailnetHost, priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p = newPeer(t, conn)
	p.call("task.read", `{"id":"x"}`) // the Mac serves the channel
	stop()
	p.closed(relay.CloseShutdown)
}

func TestChannelDirectLog(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var log lockedLog
	r.server.SetLog(&log)
	priv := genKey(t)
	r.pairKey("phone", priv)
	conn, err := direct(r.url, tailnetHost, priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	newPeer(t, conn).call("status.read", ``)
	conn.Close(context.Background(), relay.CloseNormal)
	fp := relay.Fingerprint(priv.PublicKey().Bytes())
	opened := regexp.MustCompile(`(?m)^rc: direct channel opened at \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z: device key ` + fp + `; suppressed 0$`)
	ended := regexp.MustCompile(`(?m)^rc: direct channel ended at \d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z after [^:]+: device key ` + fp + `, cause=peer_close code=0; suppressed 0$`)
	deadline := time.Now().Add(5 * time.Second)
	for !ended.MatchString(log.String()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	out := log.String()
	if !opened.MatchString(out) || !ended.MatchString(out) || strings.Contains(out, hex.EncodeToString(priv.PublicKey().Bytes())) {
		t.Fatalf("log:\n%s", out)
	}
}

// heldChannel opens a direct channel through a listener that has 100 ms
// read and write timeouts and holds them (heldDeadlines), and makes one
// call: the upgrade hijacked the connection. pause, when set, runs for
// each deadline but a clear before the listener classifies it.
func heldChannel(t *testing.T, r *rig, priv *ecdh.PrivateKey, pause func(time.Time)) (*peer, *heldDeadlines) {
	t.Helper()
	srv := httptest.NewUnstartedServer(r.server)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 100*time.Millisecond, 100*time.Millisecond
	held := &heldDeadlines{Listener: srv.Listener, pause: pause}
	srv.Listener = held
	srv.Start()
	t.Cleanup(srv.Close)
	conn, err := direct(srv.URL, tailnetHost, priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.call("status.read", ``)
	return p, held
}

func TestChannelHeldDeadlineAgedBeforeHold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	p, held := heldChannel(t, r, priv, func(d time.Time) { time.Sleep(time.Until(d) + 10*time.Millisecond) })
	time.Sleep(time.Until(held.arm()))
	if resp := p.call("status.read", ``); resp.Status != 200 {
		t.Fatalf("after the deadlines = %d %s", resp.Status, resp.Body)
	}
}

// With the clears skipped, arm ends the channel. This is the check that
// TestChannelDirectRoute can fail.
func TestChannelHeldDeadlineKeptEndsChannel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	p, held := heldChannel(t, r, priv, nil)
	held.skipClears()
	held.arm()
	select {
	case v, ok := <-p.in:
		if ok {
			t.Fatalf("got %T %+v, want the channel's end", v, v)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a kept deadline did not end the channel")
	}
}

// heldDeadlines is a listener whose connections hold every ordinary
// deadline that the server sets until arm, even one that already
// expired. Only a clear (zero time) and net/http's forced read abort
// (its aLongTimeAgo, time.Unix(1, 0)) apply at once, and each replaces
// the held one as on a plain connection. A connection whose deadlines
// were cleared has nothing to arm.
type heldDeadlines struct {
	net.Listener
	pause func(time.Time) // before a deadline but a clear is classified; nil: none
	mu    sync.Mutex
	conns []*heldConn
	last  time.Time
}

type heldConn struct {
	net.Conn
	l           *heldDeadlines
	read, write time.Time // held; zero after a clear
	keptRead    time.Time // the last ordinary deadline, clears ignored
	keptWrite   time.Time
}

// readAbort is the deadline net/http sets to end its background read at
// once (net/http aLongTimeAgo).
var readAbort = time.Unix(1, 0)

func (l *heldDeadlines) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	h := &heldConn{Conn: c, l: l}
	l.mu.Lock()
	l.conns = append(l.conns, h)
	l.mu.Unlock()
	return h, nil
}

// skipClears undoes every clear: each connection holds its last
// ordinary deadlines again, as one whose clears were skipped.
func (l *heldDeadlines) skipClears() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.read, c.write = c.keptRead, c.keptWrite
	}
}

// arm applies every held deadline and returns the latest ordinary
// deadline that the server ever set.
func (l *heldDeadlines) arm() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		if !c.read.IsZero() {
			c.Conn.SetReadDeadline(c.read)
		}
		if !c.write.IsZero() {
			c.Conn.SetWriteDeadline(c.write)
		}
	}
	return l.last
}

func (c *heldConn) hold(t time.Time, slot, kept *time.Time, set func(time.Time) error) error {
	if c.l.pause != nil && !t.IsZero() {
		c.l.pause(t) // before the deadline is classified
	}
	c.l.mu.Lock()
	defer c.l.mu.Unlock()
	if t.IsZero() || t.Equal(readAbort) {
		*slot = time.Time{}
		return set(t)
	}
	*slot, *kept = t, t
	if t.After(c.l.last) {
		c.l.last = t
	}
	return nil
}

func (c *heldConn) SetReadDeadline(t time.Time) error {
	return c.hold(t, &c.read, &c.keptRead, c.Conn.SetReadDeadline)
}

func (c *heldConn) SetWriteDeadline(t time.Time) error {
	return c.hold(t, &c.write, &c.keptWrite, c.Conn.SetWriteDeadline)
}

func (c *heldConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

// lockedLog is a log sink for one test, safe for the server's goroutines.
type lockedLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestChannelCalls(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	tk, ses, a := r.work("k1")
	executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
	r.observe(ses,
		task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: approvalOptions}},
		task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?",
			Request: formRequest}},
		line(t, task.ObsActivity, "tool: ls", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Title: "ls", Status: "completed",
			Input: "command: ls", Output: "a.go"}}))
	approval := r.column(`SELECT id FROM approvals WHERE host_id='apr_1'`)
	question := r.column(`SELECT id FROM questions WHERE host_id='que_1'`)
	user, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	var tail service.Conversation
	if err := json.Unmarshal([]byte(p.expect("tail", "conversation.read", `{"handle":"`+executor+`"}`, 200)), &tail); err != nil {
		t.Fatal(err)
	}
	tool := tail.Items[len(tail.Items)-1].ID
	cases := []struct {
		name, op, args string
		status         int
		has            string
	}{
		{"task", "task.read", `{"id":"` + tk.ID + `"}`, 200, `"taskId":"` + tk.ID + `"`},
		// The Now lines, a tool call's neutral label without its title.
		{"task now", "task.read", `{"id":"` + tk.ID + `"}`, 200, `"text":"Using a tool"`},
		{"task card", "task.read", `{"id":"` + tk.ID + `"}`, 200, `"card":{"face":"`},
		{"task executor", "task.read", `{"id":"` + tk.ID + `"}`, 200, `"executor":"` + executor + `"`},
		{"unknown task", "task.read", `{"id":"task_none"}`, 404, `"error"`},
		{"approval", "approval.read", `{"id":"` + approval + `"}`, 200, `"allow_always"`},
		{"question", "question.read", `{"id":"` + question + `"}`, 200, `"name":"color"`},
		{"persistent option", "approval.decide", `{"id":"` + approval + `","option":"always"}`, 403, `"error"`},
		{"unknown field", "approval.decide", `{"id":"` + approval + `","option":"allow","reason":"x"}`, 400, `"error"`},
		{"decide", "approval.decide", `{"id":"` + approval + `","option":"allow"}`, 200, `"decision":"allow"`},
		{"answer", "question.answer", `{"id":"` + question + `","content":{"color":"red"}}`, 200, `"action":"accept"`},
		{"no generation", "task.cancel", `{"id":"` + tk.ID + `","attemptId":"x"}`, 400, `"error"`},
		{"cancel", "task.cancel", `{"id":"` + tk.ID + `","attemptId":"` + a.ID + `","generation":0}`, 200, `"cancelRequested":true`},
		{"executor input", "agent.input", `{"handle":"` + executor + `","text":"hi","key":"k1"}`, 400, "view-only"},
		{"input", "agent.input", `{"handle":"` + user.Handle + `","text":"hi","key":"k1"}`, 200, `"state"`},
		{"input repeat", "agent.input", `{"handle":"` + user.Handle + `","text":"hi","key":"k1"}`, 200, `"deduplicated":true`},
		{"unknown stop", "agent.stop", `{"handle":"nobody","turnId":"t","key":"s1"}`, 404, `"error"`},
		{"conversation", "conversation.read", `{"handle":"` + executor + `"}`, 200, `"items"`},
		{"bad cursor", "conversation.read", `{"handle":"` + executor + `","before":"zz"}`, 400, `"error"`},
		{"item", "conversation.item", `{"handle":"` + executor + `","id":"` + tool + `"}`, 200, `"output":"a.go"`},
		{"no room", "relay.room", ``, 404, "no room"},
		{"status", "status.read", `{}`, 200, `"device":"phone"`},
		{"pair on a device's channel", "pair", `{"code":"x"}`, 401, "not valid"},
		{"an op outside the list", "nothing", `{}`, 404, "does not exist"},
		{"an unknown field", "task.read", `{"id":"x","deviceId":"d"}`, 400, `"error"`},
	}
	for _, c := range cases {
		if body := p.expect(c.name, c.op, c.args, c.status); !strings.Contains(body, c.has) {
			t.Fatalf("%s: %s", c.name, body)
		}
	}
	if n := r.count(`SELECT count(*) FROM owner_inputs`); n != 1 {
		t.Fatalf("inputs = %d", n)
	}
}

// gatedPair holds each pairing while hold is set, until it is closed.
type gatedPair struct {
	rc.Owner
	entered chan struct{}
	hold    atomic.Pointer[chan struct{}]
}

func (g *gatedPair) Pair(ctx context.Context, in service.PairRequest) (service.Device, error) {
	if c := g.hold.Load(); c != nil {
		g.entered <- struct{}{}
		select {
		case <-*c:
		case <-ctx.Done():
		}
	}
	return g.Owner.Pair(ctx, in)
}

func TestChannelPair(t *testing.T) {
	t.Parallel()
	for _, mk := range routes(t, rigOptions{}) {
		rt := mk()
		t.Run(rt.name, func(t *testing.T) {
			r := rt.r
			priv := genKey(t)
			if _, err := rt.open(priv); !isReject(err, relay.RejectUnknownKey) {
				t.Fatalf("no live code: %v", err)
			}
			code := r.enroll("")
			conn, err := rt.open(priv)
			if err != nil {
				t.Fatal(err)
			}
			p := newPeer(t, conn)
			p.send(relay.Ping{N: 1})
			if pong, ok := p.recv(5 * time.Second).(relay.Pong); !ok || pong.N != 1 {
				t.Fatalf("pong while pairing = %+v", pong)
			}
			var answer struct {
				Device              string          `json:"device"`
				RelayKeyFingerprint string          `json:"relayKeyFingerprint"`
				Relay               json.RawMessage `json:"relay"`
			}
			body := p.expect("pair", "pair", `{"code":"`+code+`","name":"Robin's iPhone"}`, 200)
			if json.Unmarshal([]byte(body), &answer) != nil || answer.Device != "Robin's iPhone" ||
				answer.RelayKeyFingerprint != relay.Fingerprint(priv.PublicKey().Bytes()) || answer.Relay != nil {
				t.Fatalf("pair = %s", body)
			}
			if list, err := r.svc.RelayKeyRequests(context.Background(), service.Owner); err != nil || len(list) != 0 {
				t.Fatalf("waiting = %+v %v", list, err)
			}
			var v rc.View
			if body := p.expect("status", "status.read", ``, 200); json.Unmarshal([]byte(body), &v) != nil || v.Device != "Robin's iPhone" {
				t.Fatalf("status = %s", body)
			}
			p.send(relay.Sub{Stream: relay.StreamStatus})
			if e := p.event(relay.StreamStatus); !e.Answer || e.Status != 200 {
				t.Fatalf("event = %+v", e)
			}
			// The key is a device's now: a new channel needs no code.
			p.conn.Close(context.Background(), relay.CloseNormal)
			again, err := rt.open(priv)
			if err != nil {
				t.Fatal(err)
			}
			newPeer(t, again).expect("status again", "status.read", ``, 200)
		})
	}
}

func TestChannelPairRefusals(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"direct", "relay"} {
		t.Run(name, func(t *testing.T) {
			g := &gatedPair{entered: make(chan struct{}, 1)}
			rt := routes(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g }})[i]()
			r := rt.r
			code := r.enroll("")
			// The relay socket holds two channels; one that just ended may
			// still count until its goroutines exit.
			channelOf := func(k *ecdh.PrivateKey) *peer {
				t.Helper()
				for range 100 {
					conn, err := rt.open(k)
					if isReject(err, relay.RejectBusy) {
						time.Sleep(20 * time.Millisecond)
						continue
					}
					if err != nil {
						t.Fatal(err)
					}
					return newPeer(t, conn)
				}
				t.Fatal("busy")
				return nil
			}
			channel := func() *peer { t.Helper(); return channelOf(genKey(t)) }
			p := channel()
			p.callID("task.read", `{"id":"x"}`)
			p.closed(relay.CloseRevoked)
			p = channel()
			p.send(relay.Sub{Stream: relay.StreamStatus})
			p.closed(relay.CloseRevoked)

			refused := func(what, args string, want int) {
				t.Helper()
				p := channel()
				p.expect(what, "pair", args, want)
				p.closed(relay.CloseNormal)
			}
			refused("unknown code", `{"code":"AAAAA-AAAAA-AAAAA-AAAAA-AAAAA-A"}`, 401)
			refused("short code", `{"code":"x"}`, 401)
			refused("bad name", `{"code":"`+code+`","name":"a\nb"}`, 400)
			refused("long name", `{"code":"`+code+`","name":"`+strings.Repeat("n", 129)+`"}`, 400)
			refused("a key field", `{"code":"`+code+`","key":"`+strings.Repeat("a", 64)+`"}`, 400)
			if n := r.devices(); n != 0 {
				t.Fatalf("a refused pairing made a device: %d", n)
			}

			// A second pair call while the first runs is read only once the
			// first reply is decided: the channel is then the device's, so
			// it is a device's pair call (its code is spent: 401) and the
			// channel stays.
			second := r.enroll("")
			release := make(chan struct{})
			g.hold.Store(&release)
			p = channel()
			first := p.callID("pair", `{"code":"`+second+`"}`)
			<-g.entered
			again := p.callID("pair", `{"code":"`+second+`"}`)
			p.quiet(200 * time.Millisecond)
			g.hold.Store(nil)
			close(release)
			for _, want := range []struct {
				id     uint64
				status int
			}{{first, 200}, {again, 401}} {
				if rep, ok := p.recv(5 * time.Second).(relay.Reply); !ok || rep.ID != want.id || rep.Status != want.status {
					t.Fatalf("reply = %+v, want %d %d", rep, want.id, want.status)
				}
			}
			p.expect("paired by the first", "status.read", ``, 200)
			p.conn.Close(context.Background(), relay.CloseNormal)

			// A key of a waiting key request: the owner has not confirmed it.
			dev, _ := r.device("phone")
			waiting := genKey(t)
			dev.expect("key request", "relay.key", `{"key":"`+hex.EncodeToString(waiting.PublicKey().Bytes())+`"}`, 200)
			code = r.enroll("")
			wp := channelOf(waiting)
			wp.expect("waiting key", "pair", `{"code":"`+code+`"}`, 409)
			wp.closed(relay.CloseNormal)
			// A device's own key with a live code pairs again, and the
			// channel stays: it is the new device's.
			_, phone := r.device("tablet")
			own := channelOf(phone)
			own.expect("own key", "pair", `{"code":"`+r.enroll("")+`","name":"tablet 2"}`, 200)
			if body := own.expect("the new device", "status.read", ``, 200); !strings.Contains(body, `"device":"tablet 2"`) {
				t.Fatalf("the device after pairing again: %.200s", body)
			}
			own.conn.Close(context.Background(), relay.CloseNormal)
			after := channel()
			after.expect("the code after", "pair", `{"code":"`+code+`"}`, 200)
			after.conn.Close(context.Background(), relay.CloseNormal)

			// An expired code.
			late := r.enroll("late")
			if _, err := r.db.Exec(`UPDATE enrollments SET expires_at='2026-01-01T00:00:00Z' WHERE used_at IS NULL`); err != nil {
				t.Fatal(err)
			}
			r.enroll("live") // a live code admits the handshake
			refused("expired code", `{"code":"`+late+`"}`, 401)
			refused("spent code", `{"code":"`+code+`"}`, 401)

			// A revoked key, with a live code: worth a new key, no more. It
			// reads nothing, and the code pairs it as a new device.
			if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, r.deviceID("tablet 2")); err != nil {
				t.Fatal(err)
			}
			rp := channelOf(phone)
			rp.callID("status.read", ``)
			rp.closed(relay.CloseRevoked)
			rp = channelOf(phone)
			rp.expect("revoked phone pairs again", "pair", `{"code":"`+r.enroll("tablet 3")+`"}`, 200)
			if body := rp.expect("as a new device", "status.read", ``, 200); !strings.Contains(body, `"device":"tablet 3"`) {
				t.Fatalf("the device after a revocation: %.200s", body)
			}
		})
	}
}

func TestChannelStatusStream(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.send(relay.Sub{Stream: relay.StreamStatus})
	first := p.event(relay.StreamStatus)
	var v rc.View
	if !first.Answer || !first.Reset || first.Status != 200 || json.Unmarshal(first.Body, &v) != nil || v.Revision != first.Cursor ||
		first.Epoch != v.Epoch || v.Device != "phone" {
		t.Fatalf("first = %+v %s", first, first.Body)
	}
	// Not acked: a change waits.
	r.work("k1")
	p.quiet(time.Second)
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: first.Seq})
	second := p.event(relay.StreamStatus)
	if second.Answer || second.Reset || second.Seq != first.Seq+1 || second.Cursor == first.Cursor || json.Unmarshal(second.Body, &v) != nil ||
		v.Revision != second.Cursor {
		t.Fatalf("second = %+v", second)
	}
	// Two changes while the event waits: one event after the ack, with
	// the latest status.
	r.work("k2")
	time.Sleep(600 * time.Millisecond)
	r.work("k3")
	time.Sleep(600 * time.Millisecond)
	p.quiet(200 * time.Millisecond)
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: second.Seq})
	third := p.event(relay.StreamStatus)
	st, err := r.svc.Status(context.Background(), service.Owner, service.StatusRequest{})
	if err != nil || third.Cursor != st.Revision {
		t.Fatalf("third = %s, now %s", third.Cursor, st.Revision)
	}
	// An ack of an event never sent breaks the protocol.
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: third.Seq + 1})
	p.closed(relay.CloseProtocol)
}

func TestChannelResume(t *testing.T) {
	t.Parallel()
	for _, mk := range routes(t, rigOptions{}) {
		rt := mk()
		t.Run(rt.name, func(t *testing.T) {
			r := rt.r
			priv := genKey(t)
			r.pairKey("phone", priv)
			_, ses, _ := r.work("k1")
			executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
			r.observe(ses, line(t, task.ObsActivity, "message: hi", host.Entry{Kind: "message", Text: "hello"}))
			connect := func() *peer {
				conn, err := rt.open(priv)
				if err != nil {
					t.Fatal(err)
				}
				return newPeer(t, conn)
			}
			p := connect()
			p.send(relay.Sub{Stream: relay.StreamStatus})
			p.send(relay.Sub{Stream: relay.StreamConversation, Handle: executor})
			var status, conv relay.Event
			for range 2 {
				e, _ := p.recv(20 * time.Second).(relay.Event)
				if e.Stream == relay.StreamStatus {
					status = e
				} else {
					conv = e
				}
			}
			var c service.Conversation
			if !conv.Answer || !conv.Reset || json.Unmarshal(conv.Body, &c) != nil || !c.Tail || c.After != conv.Cursor || conv.Cursor == "" {
				t.Fatalf("conversation = %+v", conv)
			}
			p.conn.Close(context.Background(), relay.CloseNormal)

			// Same epoch and revision: the cursor, no body.
			p = connect()
			p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: status.Epoch, Cursor: status.Cursor})
			if e := p.event(relay.StreamStatus); !e.Answer || e.Reset || e.Cursor != status.Cursor || e.Epoch != status.Epoch || len(e.Body) != 0 {
				t.Fatalf("current = %+v", e)
			}
			// Behind: the snapshot. Another epoch: a reset.
			p.conn.Close(context.Background(), relay.CloseNormal)
			r.work("k2")
			p = connect()
			p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: status.Epoch, Cursor: status.Cursor})
			if e := p.event(relay.StreamStatus); !e.Answer || e.Reset || e.Cursor == status.Cursor || len(e.Body) == 0 {
				t.Fatalf("behind = %+v", e)
			}
			p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: "old", Cursor: status.Cursor})
			if e := p.event(relay.StreamStatus); !e.Answer || !e.Reset || e.Epoch != status.Epoch || len(e.Body) == 0 {
				t.Fatalf("other epoch = %+v", e)
			}

			// The conversation after its cursor: only what came since.
			r.observe(ses, line(t, task.ObsActivity, "message: more", host.Entry{Kind: "message", Text: "more"}))
			p.send(relay.Sub{Stream: relay.StreamConversation, Epoch: conv.Epoch, Cursor: conv.Cursor, Handle: executor})
			e := p.event(relay.StreamConversation)
			var after service.Conversation
			if !e.Answer || e.Reset || json.Unmarshal(e.Body, &after) != nil || len(after.Items) != 1 || after.Items[0].Text != "more" {
				t.Fatalf("resume = %+v %s", e, e.Body)
			}
			// A new item is pushed after the ack.
			p.send(relay.Ack{Stream: relay.StreamConversation, Seq: e.Seq})
			r.observe(ses, line(t, task.ObsActivity, "message: last", host.Entry{Kind: "message", Text: "last"}))
			e = p.event(relay.StreamConversation)
			if e.Answer || json.Unmarshal(e.Body, &after) != nil || len(after.Items) != 1 || after.Items[0].Text != "last" {
				t.Fatalf("push = %+v %s", e, e.Body)
			}
			p.send(relay.Sub{Stream: relay.StreamConversation, Epoch: "old", Cursor: conv.Cursor, Handle: executor})
			if e := p.event(relay.StreamConversation); !e.Answer || !e.Reset || json.Unmarshal(e.Body, &after) != nil || len(after.Items) != len(c.Items)+2 {
				t.Fatalf("other epoch = %+v", e)
			}
		})
	}
}

// The silence runs from the last ping, so the least time to the end is counted
// from before that ping: a pause that lasts longer under load is inside it.
func TestChannelSilence(t *testing.T) {
	r := newRigWith(t, rigOptions{silence: 400 * time.Millisecond})
	priv := genKey(t)
	r.pairKey("phone", priv)
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	var last time.Time
	for i := range 8 {
		last = time.Now()
		p.send(relay.Ping{N: uint64(i)})
		if pong, ok := p.recv(time.Second).(relay.Pong); !ok || pong.N != uint64(i) {
			t.Fatalf("pong %d = %+v", i, pong)
		}
		time.Sleep(150 * time.Millisecond)
	}
	p.closed(relay.CloseNormal)
	if d := time.Since(last); d < 400*time.Millisecond || d > 2*time.Second {
		t.Fatalf("ended %s after the last ping", d)
	}
}

func TestChannelBound(t *testing.T) {
	t.Parallel()
	l := newLoop(t)
	r := l.r
	keys := make([]*ecdh.PrivateKey, 5)
	peers := make([]*peer, 4)
	for i := range keys {
		keys[i] = genKey(t)
		r.pairKey("device"+string(rune('a'+i)), keys[i])
	}
	for i := range 4 {
		var conn *relay.Conn
		var err error
		if i < 2 {
			conn, err = l.open(keys[i])
		} else {
			conn, err = direct(r.url, "", keys[i], r.mac)
		}
		if err != nil {
			t.Fatal(i, err)
		}
		peers[i] = newPeer(t, conn)
		if resp := peers[i].call("task.read", `{"id":"x"}`); resp.Status != 404 {
			t.Fatal(i, resp.Status)
		}
	}
	if _, err := direct(r.url, "", keys[4], r.mac); !isReject(err, relay.RejectBusy) {
		t.Fatalf("a fifth key: %v", err)
	}
	// The relay channel of key 0 moves to the direct route.
	conn, err := direct(r.url, "", keys[0], r.mac)
	if err != nil {
		t.Fatal(err)
	}
	peers[0].closed(relay.CloseNormal)
	if resp := newPeer(t, conn).call("task.read", `{"id":"x"}`); resp.Status != 404 {
		t.Fatal(resp.Status)
	}
	if resp := peers[1].call("task.read", `{"id":"x"}`); resp.Status != 404 {
		t.Fatal("another key's channel ended")
	}
	if _, err := direct(r.url, "", keys[4], r.mac); !isReject(err, relay.RejectBusy) {
		t.Fatalf("a fifth key after the move: %v", err)
	}
}

// gated holds each input's answer, after the input is recorded, until
// release or the call's end.
type gated struct {
	rc.Owner
	entered chan struct{}
	release chan struct{}
	calls   *atomic.Int32
}

func (g *gated) Input(ctx context.Context, deviceID string, in service.InputRequest) (service.InputView, error) {
	v, err := g.Owner.Input(ctx, deviceID, in)
	g.calls.Add(1)
	g.entered <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return v, err
}

// The 4 calls after a reply open while the Mac's writer is still in that
// reply's send.
func TestChannelWrites(t *testing.T) {
	t.Parallel()
	g := &gated{entered: make(chan struct{}, 8), release: make(chan struct{}), calls: new(atomic.Int32)}
	// hold, when armed, keeps the writer in the send of the next reply.
	var armed atomic.Bool
	hold := make(chan struct{})
	free := sync.OnceFunc(func() { close(hold) })
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g },
		replySent: func() {
			if armed.CompareAndSwap(true, false) {
				<-hold
			}
		}})
	t.Cleanup(free) // before the rig's server waits for the channel
	priv := genKey(t)
	r.pairKey("phone", priv)
	user, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	input := `{"handle":"` + user.Handle + `","text":"hi","key":"k1"}`
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	// entered waits for an input call to reach the owner; the channel's
	// end or any message first fails the test.
	entered := func(what string) {
		t.Helper()
		select {
		case <-g.entered:
		case v, ok := <-p.in:
			if !ok {
				t.Fatalf("%s: the channel ended: %v", what, <-p.end)
			}
			t.Fatalf("%s: got %T %+v", what, v, v)
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: no call reached the owner", what)
		}
	}
	p.callID("agent.input", input)
	entered("first input")
	p.conn.Close(context.Background(), relay.CloseNormal)

	conn, err = direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p = newPeer(t, conn)
	p.quiet(500 * time.Millisecond)
	if n := r.count(`SELECT count(*) FROM owner_inputs`); n != 1 || g.calls.Load() != 1 {
		t.Fatalf("inputs = %d, calls %d", n, g.calls.Load())
	}
	close(g.release)
	armed.Store(true)
	var v service.InputView
	if resp := p.call("agent.input", input); resp.Status != 200 || json.Unmarshal(resp.Body, &v) != nil || !v.Deduplicated {
		t.Fatalf("repeat = %d %s", resp.Status, resp.Body)
	}
	entered("the repeat")
	if n := r.count(`SELECT count(*) FROM owner_inputs`); n != 1 {
		t.Fatalf("inputs after the repeat = %d", n)
	}

	// The writer is still in the repeat's send: four calls open; a fifth
	// is over the limit.
	g.release = make(chan struct{})
	for i := range 4 {
		p.callID("agent.input", `{"handle":"`+user.Handle+`","text":"hi","key":"b`+string(rune('0'+i))+`"}`)
	}
	for i := range 4 {
		entered(fmt.Sprintf("call b%d", i))
	}
	free()
	p.callID("task.read", `{"id":"x"}`)
	p.closed(relay.CloseLimit)
	close(g.release)
}

// A new call reaches an active status subscription and a resumed cursor.
func TestChannelConnectedLastRequest(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := context.Background()
	g, err := r.svc.CreateGrant(ctx, service.Owner, service.GrantRequest{Name: "ChatGPT"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.svc.Join(ctx, service.Agent, service.JoinRequest{Client: "chatgpt", Surface: service.SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k", Name: "ChatGPT"}); err != nil {
		t.Fatal(err)
	}
	used := func(at time.Time) {
		t.Helper()
		if _, err := r.db.Exec(`UPDATE agents SET contact_at=? WHERE grant_id=?`, task.Stamp(at), g.ID); err != nil {
			t.Fatal(err)
		}
	}
	line := func(what string, e relay.Event) string {
		t.Helper()
		var v rc.View
		if json.Unmarshal(e.Body, &v) != nil || len(v.Connected) != 1 || v.Connected[0].Label != "ChatGPT" {
			t.Fatalf("%s = %+v %s", what, e, e.Body)
		}
		return v.Connected[0].Line
	}
	used(time.Now().Add(-49 * time.Hour))
	priv := genKey(t)
	r.pairKey("phone", priv)
	open := func() *peer {
		conn, err := direct(r.url, "", priv, r.mac)
		if err != nil {
			t.Fatal(err)
		}
		return newPeer(t, conn)
	}
	p := open()
	p.send(relay.Sub{Stream: relay.StreamStatus})
	first := p.event(relay.StreamStatus)
	if l := line("first", first); l == "" || strings.Contains(l, "Idle") || l == "just now" {
		t.Fatalf("first line %q", l)
	}
	// A new request: the active subscription gets the row.
	used(time.Now())
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: first.Seq})
	second := p.event(relay.StreamStatus)
	if l := line("second", second); l != "just now" || second.Cursor == first.Cursor {
		t.Fatalf("second line %q, cursor %s", l, second.Cursor)
	}
	p.conn.Close(ctx, relay.CloseNormal)
	// A device that resumes from the first cursor gets it too.
	p = open()
	p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: first.Epoch, Cursor: first.Cursor})
	if e := p.event(relay.StreamStatus); line("resumed", e) != "just now" {
		t.Fatalf("resumed = %+v", e)
	}
}

func TestDeviceChannelRecord(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	if got := r.server.DeviceChannels(); len(got) != 0 {
		t.Fatalf("before any channel: %+v", got)
	}
	conn, err := direct(r.url, tailnetHost, priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	newPeer(t, conn).call("status.read", ``)
	got := r.server.DeviceChannels()
	if len(got) != 1 || got[0].Route != "direct" || got[0].Opened.IsZero() || !got[0].Ended.IsZero() {
		t.Fatalf("live channel: %+v", got)
	}
	conn.Close(context.Background(), relay.CloseNormal)
	deadline := time.Now().Add(5 * time.Second)
	for r.server.DeviceChannels()[0].Ended.IsZero() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c := r.server.DeviceChannels()[0]; c.Ended.Before(c.Opened) {
		t.Fatalf("ended channel: %+v", c)
	}
}

func TestChannelWireVersion(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, rigOptions{})
	for _, c := range []struct {
		wire int
		want string
	}{{1, "Update the app: this Mac runs a newer Cuejack."}, {wire.Version - 1, "Update the app: this Mac runs a newer Cuejack."}, {wire.Version + 1, "This Mac needs a newer Cuejack: update Cuejack on this Mac."}} {
		priv := genKey(t)
		r.pairKey(fmt.Sprintf("phone-%d", c.wire), priv)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.url, "http")+rc.ChannelPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		ws.SetReadLimit(relay.MaxFrame)
		conn, err := relay.Dial(ctx, clientWS{ws}, relay.ClientConfig{Key: priv, MacKey: r.mac.Public(), Wire: c.wire})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		p := newPeer(t, conn)
		if body := p.expect("status", "status.read", ``, 426); !strings.Contains(body, c.want) {
			t.Fatalf("wire %d: %s", c.wire, body)
		}
		p.send(relay.Sub{Stream: relay.StreamStatus})
		if e, ok := p.recv(5 * time.Second).(relay.Event); !ok || e.Status != 426 || !e.Answer || !strings.Contains(string(e.Body), c.want) {
			t.Fatalf("wire %d: the status stream's answer = %+v", c.wire, e)
		}
	}
	// A pairing of an app of another version spends no code.
	code := r.enroll("tablet")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.url, "http")+rc.ChannelPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(relay.MaxFrame)
	tablet := genKey(t)
	conn, err := relay.Dial(ctx, clientWS{ws}, relay.ClientConfig{Key: tablet, MacKey: r.mac.Public(), Wire: 1})
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.expect("pair", "pair", `{"code":"`+code+`"}`, 426)
	paired, err := direct(r.url, "", tablet, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	newPeer(t, paired).expect("pair", "pair", `{"code":"`+code+`"}`, 200)
}
