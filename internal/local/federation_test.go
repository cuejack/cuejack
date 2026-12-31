package local

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

// fedDaemon is one daemon of a two-machine test, in process, with its own
// temporary state. The daemons of one test share a local relay
// (devrelay), their relay setting (an owner setting, so owner sync keeps
// it the same), where each hosts its federation room; A calls B's room
// through a fault transport.
type fedDaemon struct {
	t      *testing.T
	dir    string
	opts   Options
	stop   context.CancelFunc
	done   chan error
	faults *faults
	// svc is the running daemon's service, from the MCP hook: agent calls
	// that only relays make (send, accept several) go to it directly.
	svc atomic.Pointer[service.Service]
	// relay is the test's local relay.
	relay string
	// log is the daemon's log, shown when the test fails.
	log logBuffer
}

// logBuffer is a daemon's log in memory.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newFedDaemon(t *testing.T) *fedDaemon {
	t.Helper()
	pairSlot(t)
	dir, err := os.MkdirTemp("/tmp", "cj-fed-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testenv.RemoveTree(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	freshLedger(t, dir)
	d := &fedDaemon{t: t, dir: dir, faults: &faults{}, relay: testRelay(t)}
	d.opts.FederationTransport = d.faults.wrap
	d.opts.Log = &d.log
	// Registered first, so it runs last: after the daemon stopped.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of the daemon in %s:\n%s", dir, d.log.String())
		}
	})
	d.opts.MCP = func(svc *service.Service) MCPRelay { d.svc.Store(svc); return nil }
	return d
}

// testRelays holds each test's local relay.
var testRelays sync.Map

// testRelay is t's local relay, made at its first use: devrelay behind a
// proxy that can cut every socket (dropRelay).
func testRelay(t *testing.T) string {
	return relayOf(t).url
}

func relayOf(t *testing.T) *dropProxy {
	if p, ok := testRelays.Load(t); ok {
		return p.(*dropProxy)
	}
	srv := httptest.NewServer(&devrelay.Server{})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &dropProxy{l: l, target: srv.Listener.Addr().String(), url: "ws://" + l.Addr().String(), conns: map[net.Conn]bool{}}
	go p.serve()
	testRelays.Store(t, p)
	t.Cleanup(func() { testRelays.Delete(t); l.Close(); p.drop(); srv.Close() })
	return p
}

// dropRelay cuts every socket to t's relay, the room's host sockets and
// the players' alike, as a network drop does.
func dropRelay(t *testing.T) { relayOf(t).drop() }

// dropProxy forwards TCP connections to a relay and can cut them.
type dropProxy struct {
	l      net.Listener
	target string
	url    string
	mu     sync.Mutex
	conns  map[net.Conn]bool
	// accepts counts the TCP connections it took: a socket the relay
	// closed comes back as a new one.
	accepts atomic.Int64
}

func (p *dropProxy) serve() {
	for {
		c, err := p.l.Accept()
		if err != nil {
			return
		}
		p.accepts.Add(1)
		go p.pipe(c)
	}
}

func (p *dropProxy) pipe(c net.Conn) {
	u, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.conns[c], p.conns[u] = true, true
	p.mu.Unlock()
	go func() { io.Copy(u, c); u.Close(); c.Close() }()
	io.Copy(c, u)
	c.Close()
	u.Close()
	p.mu.Lock()
	delete(p.conns, c)
	delete(p.conns, u)
	p.mu.Unlock()
}

func (p *dropProxy) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		c.Close()
	}
}

// roomURL is the daemon's federation room at its relay.
func (d *fedDaemon) roomURL() string {
	return d.relay + "/v1/table/" + federation.RoomID(d.macKey())
}

// macKey is the daemon's Mac key: its federation room's host key.
func (d *fedDaemon) macKey() *ownerrelay.MacKey {
	d.t.Helper()
	k, err := ownerrelay.LoadMacKey(d.dir)
	if err != nil {
		d.t.Fatal(err)
	}
	return k
}

// roomTransport is a transport to b's federation room at room with key, as a
// paired machine's own.
func roomTransport(t *testing.T, b *fedDaemon, room string, key *ecdh.PrivateKey) *federation.Transport {
	t.Helper()
	tr := federation.NewTransport(roomDialer(room, b.macKey().Public(), key).Dial)
	t.Cleanup(tr.CloseIdleConnections)
	return tr
}

// roomDialer is a pairing's dialer that knows no direct address.
func roomDialer(room string, host *ecdh.PublicKey, key *ecdh.PrivateKey) *federation.Dialer {
	return &federation.Dialer{Room: federation.Room{URL: room, HostKey: host, Key: key}, Addresses: &federation.Addresses{}}
}

// newKey is a static X25519 key that no grant holds.
func newKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// pairingKey is a's own key of pairing m.
func pairingKey(t *testing.T, a *fedDaemon, m service.PairedMachine) *ownerrelay.MacKey {
	t.Helper()
	k, err := ownerrelay.LoadKey(a.dir, filepath.Join("machines", m.PairingID), "key")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (d *fedDaemon) start() {
	d.t.Helper()
	if err := d.try(); err != nil {
		d.t.Fatal(err)
	}
}

// try starts the daemon and returns its error if it stops before ready.
func (d *fedDaemon) try() error {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	if d.opts.Harnesses == nil {
		d.opts.Harnesses = plugins
	}
	ready := make(chan struct{})
	var once sync.Once
	go func() {
		done <- ServeWithOptions(ctx, d.dir, writerFunc(func(p []byte) (int, error) {
			once.Do(func() { close(ready) })
			return len(p), nil
		}), d.opts)
	}()
	select {
	case <-ready:
		d.stop, d.done = stop, done
		d.t.Cleanup(d.halt)
		d.useRelay()
		d.waitRoom()
		return nil
	case err := <-done:
		stop()
		return err
	}
}

// useRelay sets the relay setting to the test's relay, through the
// owner socket, unless it is that already or the test cleared relay.
func (d *fedDaemon) useRelay() {
	d.t.Helper()
	if d.relay == "" {
		return // the test keeps the relay setting's default
	}
	ctx := context.Background()
	c := NewClient(d.dir, service.Owner)
	defer c.Close()
	st, err := c.Settings(ctx)
	if err != nil {
		d.t.Fatal(err)
	}
	if st.RelayURL == d.relay {
		return
	}
	if _, err := c.UpdateSettings(ctx, service.SettingsPatch{Revision: &st.Revision, RelayURL: &d.relay}); err != nil {
		d.t.Fatal(err)
	}
}

// waitRoom waits until the started daemon's federation room is at the
// relay, when it hosts one: a call right after a start then finds the
// room, as one a few moments later does.
func (d *fedDaemon) waitRoom() {
	d.t.Helper()
	ctx := context.Background()
	key, err := ownerrelay.LoadMacKey(d.dir)
	if err != nil {
		return // federation never made the Mac key: no room
	}
	store, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		d.t.Fatal(err)
	}
	hosted, err := store.FederationHosted(ctx, time.Now())
	store.Close()
	if err != nil {
		d.t.Fatal(err)
	}
	if !hosted {
		return
	}
	url := d.relay + "/v1/table/" + federation.RoomID(key)
	eventually(d.t, "the federation room at the relay", func() bool {
		conn, err := connector.DialRoom(ctx, connector.Player{URL: url, HostKey: key.Public(), Key: newKey(d.t), Protocol: federation.Protocol})
		if err != nil {
			return false
		}
		conn.Close(ctx, ownerrelay.CloseNormal)
		return true
	})
}

func (d *fedDaemon) halt() {
	if d.stop == nil {
		return
	}
	d.stop()
	if err := <-d.done; err != nil {
		d.t.Errorf("daemon stopped with %v", err)
	}
	d.stop = nil
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func (d *fedDaemon) owner() *Client {
	c := NewClient(d.dir, service.Owner)
	d.t.Cleanup(c.Close)
	return c
}

func (d *fedDaemon) list() service.MachineList {
	d.t.Helper()
	out, err := d.owner().Machines(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

// invite makes an invitation: its room is at the relay already.
func (d *fedDaemon) invite(name string) service.MachineInvitation {
	d.t.Helper()
	inv, err := d.owner().InviteMachine(context.Background(), service.InviteRequest{Name: name, Projects: []string{d.dir}})
	if err != nil {
		d.t.Fatal(err)
	}
	return inv
}

// faults is the fault transport: it can refuse a request before it is
// sent, send it and drop the reply after B committed, or hold it (before
// or after sending) until the caller gives up. With path set, only
// requests to that path meet the fault; sent counts the requests to it
// that reached B, and last is the body of the last one it saw.
type faults struct {
	mu   sync.Mutex
	mode string
	path string
	sent int
	last []byte
	held chan struct{}
	// gate releases a request that mode "delay" holds.
	gate chan struct{}
	// rewrite, when set, rewrites the body of every 200 answer on path.
	rewrite func([]byte) []byte
	// proxied reports whether it wrapped another transport than the kept
	// one, whose pools use no proxy (TestBetterRetiresChannel).
	proxied atomic.Bool
	// blind cuts the two routes by which A learns an outcome it did not read
	// in the answer: a settle, and a pull of B's stream (an import commits a
	// forward). A request on them is refused, and every answer on them that
	// arrives while it holds is dropped, also one of a pull that started
	// before it was set (wrap). A test that wants an outcome to stay unknown
	// sets it.
	blind bool
	// asked counts, by route, the requests that started under a context
	// asking marked, whatever the fault: what one call itself asked B, never
	// what a drain or a view asked meanwhile.
	asked map[string]int
	// target, when set, keeps the fault to the requests for that machine
	// id (a daemon paired with several machines).
	target string
}

// setFor is setOn for the requests to one machine only.
func (f *faults) setFor(mode, path, machineID string) {
	f.setOn(mode, path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.target = machineID
}

// askingKey marks a call's context (asking).
type askingKey struct{}

// asking marks ctx: every request that starts under it is counted.
func asking(ctx context.Context) context.Context { return context.WithValue(ctx, askingKey{}, true) }

// askedCount is the requests started under a marked context.
func (f *faults) askedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.asked {
		n += k
	}
	return n
}

// askedOn is askedCount for one route.
func (f *faults) askedOn(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked[path]
}

// setRewrite rewrites the 200 answers on path; nil stops it.
func (f *faults) setRewrite(path string, rewrite func([]byte) []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode, f.path, f.sent, f.rewrite = "", path, 0, rewrite
}

func (f *faults) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent
}

func (f *faults) set(mode string) { f.setOn(mode, "") }

func (f *faults) setOn(mode, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode, f.path, f.sent, f.held, f.gate, f.rewrite, f.blind, f.target = mode, path, 0, make(chan struct{}), make(chan struct{}), nil, false, ""
}

// setBlind is setOn with A blind to outcomes (blind).
func (f *faults) setBlind(mode, path string) {
	f.setOn(mode, path)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blind = true
}

// cut says whether blind refuses a request or answer on route now.
func (f *faults) cut(route string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blind && (route == federation.NoticesPath || strings.HasPrefix(route, federation.RequestsPath))
}

// release lets a delayed request go on, or drops a held reply.
func (f *faults) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.gate)
}

func (f *faults) body() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

type roundTrip func(*http.Request) (*http.Response, error)

// RoundTrip answers as a machine of this build when the answer names no wire
// version; a test of another build sets one.
func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := r(req)
	if res != nil {
		if res.Header == nil {
			res.Header = http.Header{}
		}
		if _, ok := res.Header[federation.HeaderAPI]; !ok {
			res.Header.Set(federation.HeaderAPI, federation.API)
		}
	}
	return res, err
}

func (f *faults) wrap(rt http.RoundTripper) http.RoundTripper {
	if _, ok := rt.(*federation.Transport); !ok {
		f.proxied.Store(true)
	}
	faulted := f.faulted(rt)
	// Blindness holds for every answer that arrives while it is set,
	// whatever the request found when it started (a long pull).
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Context().Value(askingKey{}) != nil {
			f.mu.Lock()
			if f.asked == nil {
				f.asked = map[string]int{}
			}
			f.asked[r.URL.Path]++
			f.mu.Unlock()
		}
		if f.cut(r.URL.Path) {
			return nil, errors.New("connection refused by the fault transport")
		}
		res, err := faulted.RoundTrip(r)
		if err == nil && f.cut(r.URL.Path) {
			res.Body.Close()
			return nil, errors.New("answer dropped by the fault transport")
		}
		return res, err
	})
}

// faulted applies the selected fault on its path to rt's requests.
func (f *faults) faulted(rt http.RoundTripper) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		mode, path, held, gate, target := f.mode, f.path, f.held, f.gate, f.target
		other := target != "" && r.Header.Get(federation.HeaderTargetMachine) != target
		if mode == "delay" && (path == "" || r.URL.Path == path) && !other {
			// Only the first request waits; later ones pass.
			f.mode = ""
		}
		f.mu.Unlock()
		// hold-refuse holds only a request of a call marked asking.
		unmarked := mode == "hold-refuse" && r.Context().Value(askingKey{}) == nil
		if path != "" && r.URL.Path != path || other || unmarked {
			return rt.RoundTrip(r)
		}
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			f.mu.Lock()
			f.last = b
			f.mu.Unlock()
		}
		send := func() error {
			res, err := rt.RoundTrip(r)
			if err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				f.mu.Lock()
				f.sent++
				f.mu.Unlock()
			}
			return err
		}
		hold := func() error {
			close(held)
			select {
			case <-r.Context().Done():
				return r.Context().Err()
			case <-gate:
				return errors.New("held reply dropped by the fault transport")
			}
		}
		switch mode {
		case "delay":
			// A delayed request: it reaches B once released.
			close(held)
			select {
			case <-gate:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		case "safe500", "reflect500", "stale-receipt":
			// A synthetic answer of B: a 500 whose message is fixed or
			// reflects the request's text, or a committed task receipt of a
			// history A does not accept.
			var in struct{ Key, Text, Brief string }
			_ = json.Unmarshal(f.body(), &in)
			status, payload := 500, any(nil)
			switch mode {
			case "safe500":
				payload = map[string]any{"error": federation.Refusal{Code: "unavailable", Message: "temporary remote failure"}}
			case "reflect500":
				payload = map[string]any{"error": federation.Refusal{Code: "unavailable", Message: in.Text + in.Brief}}
			default:
				status = 200
				payload = federation.Receipt{Key: in.Key, Epoch: "hep_00000000000000000000000000000000", Outcome: federation.Committed,
					Task: &federation.Task{TaskID: "task_stale", ContextID: "ctx_stale", Version: 1, Detail: json.RawMessage("{}")}}
			}
			b, _ := json.Marshal(payload)
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
		case "files-missing":
			// B's typed refusal of a request whose files it does not
			// hold: nothing of the request reached it.
			b, _ := json.Marshal(map[string]any{"error": federation.Refusal{Code: "conflict", Message: "files missing"}, "reason": federation.ReasonFilesMissing})
			return &http.Response{StatusCode: http.StatusConflict, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
		case "refuse":
			return nil, errors.New("connection refused by the fault transport")
		case "hold-refuse":
			// Held until released, then refused: a failure that ends
			// after calls that started later.
			close(held)
			select {
			case <-gate:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return nil, errors.New("connection refused by the fault transport")
		case "drop-reply":
			send()
			return nil, errors.New("reply dropped by the fault transport")
		case "other-version", "426-no-version", "426-cut":
			// B ran the request (it committed); its answer names another wire
			// version: a 200 of version 1, a 426 with a version code and no
			// version, or a 426 of a newer version whose body is cut after
			// its first document. None is proof that nothing ran.
			res, err := rt.RoundTrip(r)
			if err != nil {
				return res, err
			}
			f.mu.Lock()
			f.sent++
			f.mu.Unlock()
			refusal := `{"error":{"code":"version","message":"another version"}}`
			switch mode {
			case "other-version":
				res.Header.Set(federation.HeaderAPI, "1")
				return res, nil
			case "426-no-version":
				res.Body.Close()
				return &http.Response{StatusCode: http.StatusUpgradeRequired, Header: http.Header{federation.HeaderAPI: {""}},
					Body: io.NopCloser(strings.NewReader(refusal))}, nil
			}
			res.Body.Close()
			return &http.Response{StatusCode: http.StatusUpgradeRequired, Header: http.Header{federation.HeaderAPI: {strconv.Itoa(wire.Version + 1)}},
				Body: io.NopCloser(io.MultiReader(strings.NewReader(refusal), iotest.ErrReader(io.ErrUnexpectedEOF)))}, nil
		case "hold-before":
			return nil, hold()
		case "hold-after":
			send()
			return nil, hold()
		case "repeat":
			// The request arrives twice; the caller sees the second answer.
			first := r.Clone(r.Context())
			if b := f.body(); b != nil {
				first.Body = io.NopCloser(bytes.NewReader(b))
			}
			if res, err := rt.RoundTrip(first); err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
			if b := f.body(); b != nil {
				r.Body = io.NopCloser(bytes.NewReader(b))
			}
		}
		res, err := rt.RoundTrip(r)
		if err == nil && path != "" {
			f.mu.Lock()
			f.sent++
			f.mu.Unlock()
		}
		// The rewrite in force when the answer arrives applies (a long
		// pull may have started before it was set).
		f.mu.Lock()
		rewrite := f.rewrite
		if f.path != r.URL.Path {
			rewrite = nil
		}
		f.mu.Unlock()
		if err == nil && rewrite != nil && res.StatusCode == http.StatusOK {
			b, rerr := io.ReadAll(res.Body)
			res.Body.Close()
			if rerr != nil {
				return nil, rerr
			}
			b = rewrite(b)
			res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			res.Header.Del("Content-Length")
		}
		return res, err
	})
}

// untilKnown makes call again while it answers that its outcome is not known
// yet and to make the same call again to read it: the forward is still being
// sent, or A's call to B ended at its bound (remoteWait, 8 s), which a loaded
// machine can pass before B answers. Any other answer ends it, as the call
// answered it.
func untilKnown(t *testing.T, what string, call func() error) {
	t.Helper()
	eventually(t, what+" with a known outcome", func() bool {
		err := call()
		return service.CodeOf(err) != service.Unavailable || !strings.Contains(err.Error(), "again with the same arguments")
	})
}

// pair runs invite on b and add on a, and returns a's pairing.
func pairMachines(t *testing.T, a, b *fedDaemon) service.PairedMachine {
	t.Helper()
	inv := b.invite("mini")
	m, err := a.owner().AddMachine(context.Background(), service.AddMachineRequest{Code: inv.Code, Name: "b"})
	if err != nil || m.State != "active" {
		t.Fatalf("pairing: %+v %v", m, err)
	}
	return m
}

// linkClient is a federation client with a's credential of pairing m,
// to b's room.
func linkClient(t *testing.T, a, b *fedDaemon, m service.PairedMachine) *federation.Client {
	t.Helper()
	return federation.NewClient(roomTransport(t, b, m.Address, pairingKey(t, a, m).Private()), m.MachineID, a.list().Identity.MachineID)
}

func status(err error) int {
	var se *federation.StatusError
	var ae *federation.AnswerError
	switch {
	case errors.As(err, &se):
		return se.Status
	case errors.As(err, &ae):
		// The listener's mux answers an unknown route in plain text.
		return ae.Status
	}
	return 0
}

// Pairing: a lost reply after B committed repeats into the same grant; a
// pairing left by a refused send is tried again at A's start; a
// credential directory without a pairing is deleted at start, never used;
// a wrong secret is 401 and makes the pairing fail; no secret or key is in
// a listing or the ledger.
func TestFederationPairRecovery(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()

	// The reply is lost after B committed: the pairing stays, B has a grant.
	inv := b.invite("mini")
	a.faults.set("drop-reply")
	_, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"})
	if service.CodeOf(err) != service.Unavailable || a.faults.count() != 1 {
		t.Fatalf("lost reply: %v (sent %d)", err, a.faults.count())
	}
	paired := a.list().Paired
	if len(paired) != 1 || paired[0].State != "pairing" || paired[0].LastError == "" {
		t.Fatalf("after a lost reply: %+v", paired)
	}
	granted := b.list().Granted
	if len(granted) != 1 {
		t.Fatalf("B's grants: %+v", granted)
	}
	// The same code again finds the pairing and gets the same grant.
	a.faults.set("")
	m, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"})
	if err != nil || m.State != "active" || m.GrantID != granted[0].ID || m.PairingID != paired[0].PairingID {
		t.Fatalf("repeat: %+v %v", m, err)
	}
	if g := b.list().Granted; len(g) != 1 || g[0].MachineID != a.list().Identity.MachineID || g[0].PairingID != m.PairingID || g[0].Name != "mini" {
		t.Fatalf("B's grants after the repeat: %+v", g)
	}
	if m.AcceptedEpoch != b.list().Identity.Epoch {
		t.Fatalf("accepted epoch %q", m.AcceptedEpoch)
	}
	if _, err := os.Stat(filepath.Join(a.dir, "machines", m.PairingID, "code")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the code stays after pairing: %v", err)
	}
	// An active pairing's code again returns it as it is.
	if again, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code}); err != nil || again.GrantID != m.GrantID {
		t.Fatalf("add after active: %+v %v", again, err)
	}

	key, _ := os.ReadFile(filepath.Join(a.dir, "machines", m.PairingID, "key"))
	// Both ways first: the pairing loop writes into the credential's
	// directory until then.
	a.waitWhy(t, "b", "both", "")
	if _, err := a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}

	// A wrong secret: 401 with no reason, and the pairing fails.
	inv3 := b.invite("mini3")
	code, err := federation.ParseCode(inv3.Code)
	if err != nil {
		t.Fatal(err)
	}
	code.Secret = federation.SecretPrefix + strings.Repeat("A", 43)
	m3, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: code.String(), Name: "b3"})
	if err != nil || m3.State != "failed" || m3.Reason != "refused" {
		t.Fatalf("wrong secret: %+v %v", m3, err)
	}
	if len(b.list().Granted) != 1 {
		t.Fatal("a wrong secret made a grant")
	}
	// Remove deletes the credential; the pairing is kept as removed.
	if r, err := a.owner().RemoveMachine(ctx, "b3"); err != nil || r.State != "removed" {
		t.Fatalf("remove: %+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(a.dir, "machines", m3.PairingID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential kept after remove: %v", err)
	}

	// A crashes after committing the pairing, before anything reached B
	// (the fault transport refuses the send): the start tries it again.
	inv2 := b.invite("mini2")
	a.faults.set("refuse")
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv2.Code, Name: "b2"}); service.CodeOf(err) != service.Unavailable {
		t.Fatalf("refused send: %v", err)
	}
	if len(b.list().Granted) != 1 {
		t.Fatal("a refused send reached B")
	}
	// A credential directory without a pairing (A crashed before its row).
	orphan := filepath.Join(a.dir, "machines", "pai_orphan")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	a.halt()
	a.faults.set("")
	a.start()
	deadline := time.Now().Add(testenv.Scale(10 * time.Second))
	for {
		var state string
		for _, p := range a.list().Paired {
			if p.Name == "b2" {
				state = p.State
			}
		}
		if state == "active" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the start did not pair again: %+v", a.list().Paired)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan credential kept: %v", err)
	}
	if len(b.list().Granted) != 2 {
		t.Fatalf("B's grants: %+v", b.list().Granted)
	}

	// No secret or key in a listing or a ledger.
	secret, _ := federation.ParseCode(inv.Code)
	a.halt()
	b.halt()
	for _, d := range []*fedDaemon{a, b} {
		for _, name := range []string{"tasks.db", "tasks.db-wal"} {
			data, _ := os.ReadFile(filepath.Join(d.dir, name))
			if len(key) != 32 || strings.Contains(string(data), secret.Secret) || bytes.Contains(data, key) {
				t.Fatalf("a credential is in %s", name)
			}
		}
	}
}

func TestFederationSourceAdmission(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	m := pairMachines(t, a, b)
	if a.faults.proxied.Load() {
		t.Fatal("the federation transport would use a proxy")
	}
	bid := b.list().Identity
	c := linkClient(t, a, b, m)

	h, err := c.Health(ctx)
	if err != nil || h.MachineID != bid.MachineID || h.Epoch != bid.Epoch || !strings.HasPrefix(h.RuntimeID, "run_") || h.API != federation.API {
		t.Fatalf("health: %+v %v", h, err)
	}
	// Past admission an unknown route is 404; admission runs first.
	call := func(c *federation.Client, method, runtime, epoch string) error {
		return c.Call(ctx, method, federation.PathPrefix+"none", runtime, epoch, nil, nil)
	}
	if err := call(c, "GET", h.RuntimeID, ""); status(err) != http.StatusNotFound {
		t.Fatalf("admitted read: %v", err)
	}
	for _, tc := range []struct {
		name            string
		method, runtime string
		epoch           string
		want            int
	}{
		{"no runtime", "GET", "", "", http.StatusConflict},
		{"wrong runtime", "GET", "run_00000000000000000000000000000000", "", http.StatusConflict},
		{"change without epoch", "POST", h.RuntimeID, "", http.StatusConflict},
		{"change with another epoch", "POST", h.RuntimeID, "hep_00000000000000000000000000000000", http.StatusConflict},
		{"change with the epoch", "POST", h.RuntimeID, h.Epoch, http.StatusNotFound},
	} {
		if err := call(c, tc.method, tc.runtime, tc.epoch); status(err) != tc.want {
			t.Errorf("%s: %v, want %d", tc.name, err, tc.want)
		}
	}

	// Another target machine id, before any handler.
	key := pairingKey(t, a, m).Private()
	tr := roomTransport(t, b, m.Address, key)
	other := federation.NewClient(tr, "mch_00000000000000000000000000000000", a.list().Identity.MachineID)
	if err := call(other, "GET", h.RuntimeID, ""); status(err) != http.StatusConflict {
		t.Fatalf("wrong target: %v", err)
	}
	// A forged source label: the grant's key with another machine id.
	forged := federation.NewClient(tr, bid.MachineID, "mch_11111111111111111111111111111111")
	if _, err := forged.Health(ctx); status(err) != http.StatusForbidden {
		t.Fatalf("forged label: %v", err)
	}
	// A key without a grant completes the handshake but reaches nothing
	// but pair.
	stranger := newKey(t)
	sc := federation.NewClient(roomTransport(t, b, m.Address, stranger), bid.MachineID, a.list().Identity.MachineID)
	if _, err := sc.Health(ctx); status(err) != http.StatusUnauthorized {
		t.Fatalf("stranger: %v", err)
	}
	// The pair body must name the channel's key.
	inv, _ := federation.ParseCode(b.invite("x").Code)
	if _, err := sc.Pair(ctx, federation.PairRequest{Secret: inv.Secret, PairingID: "pai_x", MachineID: "mch_22222222222222222222222222222222",
		Fingerprint: federation.Fingerprint(key.PublicKey())}); status(err) != http.StatusUnauthorized {
		t.Fatalf("pair with another key's fingerprint: %v", err)
	}
	// A pairing that names another target machine is refused and spends
	// nothing: the same request to this machine pairs.
	strangerPair := federation.PairRequest{Secret: inv.Secret, PairingID: "pai_stranger", MachineID: "mch_22222222222222222222222222222222",
		Fingerprint: federation.Fingerprint(stranger.PublicKey())}
	misdirected := federation.NewClient(roomTransport(t, b, m.Address, stranger), "mch_00000000000000000000000000000000", strangerPair.MachineID)
	if _, err := misdirected.Pair(ctx, strangerPair); status(err) != http.StatusConflict {
		t.Fatalf("pair with another target: %v", err)
	}
	if ans, err := sc.Pair(ctx, strangerPair); err != nil || ans.GrantID == "" || ans.MachineID != bid.MachineID {
		t.Fatalf("pair after a misdirected one: %+v %v", ans, err)
	}
	// A wrong pin: the handshake fails before anything is sent.
	wrong := federation.NewClient(federation.NewTransport(roomDialer(m.Address, newKey(t).PublicKey(), key).Dial),
		bid.MachineID, a.list().Identity.MachineID)
	if _, err := wrong.Health(ctx); err == nil || status(err) != 0 {
		t.Fatalf("wrong pin: %v", err)
	}
	// A channel of another protocol label (a table's) never completes.
	host, _ := ecdh.X25519().NewPublicKey(b.macKey().Public().Bytes())
	if _, err := connector.DialRoom(ctx, connector.Player{URL: m.Address, HostKey: host, Key: key, Protocol: "cuejack-table/v1"}); err == nil {
		t.Fatal("a table channel opened in the federation room")
	}
	// A browser's Origin is refused.
	req, _ := http.NewRequest("GET", "http://federation"+federation.HealthPath, nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set(federation.HeaderAPI, federation.API)
	req.Header.Set(federation.HeaderTargetMachine, bid.MachineID)
	req.Header.Set(federation.HeaderSourceMachine, a.list().Identity.MachineID)
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("origin: %v %v", res, err)
	}
	res.Body.Close()

	// Revocation applies to the next request on a kept channel.
	var reused atomic.Bool
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused.Store(i.Reused) }})
	if _, err := c.Health(traced); err != nil {
		t.Fatal(err)
	}
	if _, err := b.owner().RevokeMachine(ctx, "mini"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Health(traced); status(err) != http.StatusUnauthorized || !reused.Load() {
		t.Fatalf("after revocation: %v (reused %v)", err, reused.Load())
	}
	if g := b.list().Granted; g[0].RevokedAt == "" {
		t.Fatalf("not revoked: %+v", g)
	}
}

// A declared restore puts federation in quarantine with a new history
// epoch: health and owner views work, changes and pairings are refused,
// and after the release a change of the old history is still refused. An
// undeclared older ledger refuses to start; a whole-state copy is not
// detected (the stated limit).
func TestFederationRestoreQuarantineAndLimit(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	m := pairMachines(t, a, b)
	old := b.list().Identity
	b.halt()
	// The test copies the ledger file alone, as a person may: that holds
	// only when the stopped daemon left no WAL beside it. A WAL left there
	// would be replayed onto the copy put back, and the gate would see the
	// newer count.
	noWAL := func() {
		t.Helper()
		if _, err := os.Stat(filepath.Join(b.dir, "tasks.db-wal")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the stopped daemon left a WAL: %v", err)
		}
	}
	noWAL()
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := copyFile(filepath.Join(b.dir, "tasks.db"), backup); err != nil {
		t.Fatal(err)
	}
	whole := t.TempDir()
	for _, name := range []string{"tasks.db", startFile} {
		if err := copyFile(filepath.Join(b.dir, name), filepath.Join(whole, name)); err != nil {
			t.Fatal(err)
		}
	}
	b.start()
	b.halt()
	noWAL()

	// The backup put back by hand is older than the last start.
	ledger := filepath.Join(b.dir, "tasks.db")
	os.Remove(ledger)
	if err := copyFile(backup, ledger); err != nil {
		t.Fatal(err)
	}
	if err := b.try(); err == nil || !errors.Is(err, task.ErrLedgerBehind) || !strings.Contains(err.Error(), "admin restore --declare") {
		t.Fatalf("an older ledger started: %v", err)
	}
	id, err := DeclareRestore(ctx, b.dir)
	if err != nil || id.Epoch == old.Epoch || !id.Restored() || id.MachineID != old.MachineID {
		t.Fatalf("declare: %+v %v", id, err)
	}
	b.start()
	c := linkClient(t, a, b, m)
	h, err := c.Health(ctx)
	if err != nil || !h.Restored || h.Epoch != id.Epoch {
		t.Fatalf("health in quarantine: %+v %v", h, err)
	}
	if l := b.list(); l.Identity.RestoredAt == "" || len(l.Granted) != 1 {
		t.Fatalf("owner view in quarantine: %+v", l)
	}
	for _, epoch := range []string{old.Epoch, h.Epoch} {
		if err := c.Call(ctx, "POST", federation.PathPrefix+"none", h.RuntimeID, epoch, nil, nil); status(err) != http.StatusServiceUnavailable {
			t.Fatalf("a change in quarantine (%s): %v", epoch, err)
		}
	}
	// A pairing is a change too.
	third := newFedDaemon(t)
	third.start()
	inv := b.invite("late")
	if _, err := third.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "late"}); service.CodeOf(err) != service.Unavailable {
		t.Fatalf("pairing in quarantine: %v", err)
	}
	// Release: the new history admits changes, the old one never again.
	if _, err := b.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, "POST", federation.PathPrefix+"none", h.RuntimeID, old.Epoch, nil, nil); status(err) != http.StatusConflict {
		t.Fatalf("old history after release: %v", err)
	}
	if err := c.Call(ctx, "POST", federation.PathPrefix+"none", h.RuntimeID, h.Epoch, nil, nil); status(err) != http.StatusNotFound {
		t.Fatalf("new history after release: %v", err)
	}
	b.halt()

	// admin restore BACKUP: the current ledger is kept aside, the backup
	// goes in with quarantine and another epoch.
	restored, err := Restore(ctx, b.dir, backup)
	if err != nil || !restored.Restored() || restored.Epoch == old.Epoch || restored.Epoch == id.Epoch {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	if aside, _ := filepath.Glob(filepath.Join(b.dir, "replaced", "*", "tasks.db")); len(aside) != 1 {
		t.Fatalf("the replaced ledger was not kept: %v", aside)
	}
	b.start()
	if l := b.list(); l.Identity.Epoch != restored.Epoch || l.Identity.RestoredAt == "" {
		t.Fatalf("after restore: %+v", l.Identity)
	}
	b.halt()

	// The limit: a copy of the whole state (ledger and start file
	// together) is not detected; it starts without quarantine.
	for _, name := range []string{"tasks.db", startFile} {
		os.Remove(filepath.Join(b.dir, name))
		if err := copyFile(filepath.Join(whole, name), filepath.Join(b.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	os.Remove(ledger + "-wal")
	os.Remove(ledger + "-shm")
	b.start()
	if l := b.list(); l.Identity.RestoredAt != "" || l.Identity.Epoch != old.Epoch {
		t.Fatalf("a whole-state copy: %+v", l.Identity)
	}
}

// The start gate: every start counts in the ledger and then the start
// file; an unreadable start file stops the start; a declare raises the
// count so the next start passes.
func TestFederationStartGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newFedDaemon(t)
	d.start()
	d.halt()
	d.start()
	d.halt()
	if n, err := readStartFile(d.dir); err != nil || n != 2 {
		t.Fatalf("start file: %d %v", n, err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, startFile), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.try(); err == nil || !strings.Contains(err.Error(), "not a start count") {
		t.Fatalf("a bad start file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, startFile), []byte("9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.try(); !errors.Is(err, task.ErrLedgerBehind) {
		t.Fatalf("behind: %v", err)
	}
	if _, err := DeclareRestore(ctx, d.dir); err != nil {
		t.Fatal(err)
	}
	d.start()
	if n, _ := readStartFile(d.dir); n != 10 {
		t.Fatalf("start file after declare: %d", n)
	}
	// Declaring needs the daemon stopped.
	if _, err := DeclareRestore(ctx, d.dir); err == nil || !strings.Contains(err.Error(), "stop the daemon") {
		t.Fatalf("declare while running: %v", err)
	}
}

// A daemon that starts while Rehearse reads the state never makes the ledger
// look older than the start file: a start between the two reads passes.
func TestRehearseBesideAStart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := newFedDaemon(t)
	d.start()
	d.halt()
	// The start file is a pipe: its read waits for the start between the two.
	path := filepath.Join(d.dir, startFile)
	if err := errors.Join(os.Remove(path), syscall.Mkfifo(path, 0o600)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Rehearse(ctx, d.dir, d.opts) }()
	var pipe *os.File
	testenv.Eventually(t, "Rehearse to read the start file", 30*time.Second, func() bool {
		var err error
		pipe, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		return err == nil
	})
	store, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CountStart(ctx, 1)
	if err := errors.Join(err, store.Close()); err != nil || id.StartCount != 2 {
		t.Fatal(id.StartCount, err)
	}
	if _, err := pipe.WriteString("2\n"); err != nil {
		t.Fatal(err)
	}
	pipe.Close()
	if err := testenv.Await(t, "Rehearse", 30*time.Second, done); err != nil {
		t.Fatal(err)
	}
}

// The Mac key is made at federation's first use, here an invitation.
func TestFederationKeyIsNeverRemade(t *testing.T) {
	t.Parallel()
	d := newFedDaemon(t)
	d.start()
	if d.list().Identity.Pin != "" {
		t.Fatal("a Mac key was recorded before federation used it")
	}
	d.invite("x")
	pin := d.list().Identity.Pin
	if pin != federation.Fingerprint(d.macKey().Public()) {
		t.Fatalf("pin %q", pin)
	}
	d.halt()
	path := filepath.Join(d.dir, ownerrelay.MacKeyDir, "mac.key")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(path)
	if err := d.try(); err == nil || !strings.Contains(err.Error(), "Put the key back") {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a missing key was made again")
	}
	os.WriteFile(path, []byte("not a key"), 0o600)
	if err := d.try(); err == nil {
		t.Fatal("a malformed key started")
	}
	os.Remove(path)
	if _, err := ownerrelay.LoadOrCreateMacKey(d.dir); err != nil {
		t.Fatal(err)
	}
	if err := d.try(); !errors.Is(err, task.ErrKeyChanged) {
		t.Fatalf("another key: %v", err)
	}
	os.Remove(path)
	os.WriteFile(path, good, 0o600)
	d.start()
	if d.list().Identity.Pin != pin {
		t.Fatal("the pin changed")
	}
}

// Too many pairings with an unknown secret are 429 for a while.
func TestFederationPairLimit(t *testing.T) {
	t.Parallel()
	b := newFedDaemon(t)
	b.start()
	bid := b.list().Identity
	code, err := federation.ParseCode(b.invite("x").Code)
	if err != nil {
		t.Fatal(err)
	}
	key := newKey(t)
	c := federation.NewClient(roomTransport(t, b, code.RoomURL(), key), bid.MachineID, "mch_22222222222222222222222222222222")
	in := federation.PairRequest{Secret: federation.SecretPrefix + strings.Repeat("B", 43), PairingID: "pai_1",
		MachineID: "mch_22222222222222222222222222222222", Fingerprint: federation.Fingerprint(key.PublicKey())}
	for i := 0; i < pairFailures; i++ {
		if _, err := c.Pair(context.Background(), in); status(err) != http.StatusUnauthorized {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	if _, err := c.Pair(context.Background(), in); status(err) != http.StatusTooManyRequests {
		t.Fatalf("after %d failures: %v", pairFailures, err)
	}
}

// fakeMachine hosts a federation room at its own local relay with
// handler as its federation API, and gives the code fields that reach it.
func fakeMachine(t *testing.T, handler http.Handler) federation.Code {
	t.Helper()
	srv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(srv.Close)
	base := "ws" + strings.TrimPrefix(srv.URL, "http")
	key, err := ownerrelay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := newFedListener()
	up := make(chan struct{})
	var once sync.Once
	done := make(chan struct{})
	go func() {
		defer close(done)
		connector.KeepRoom(ctx, connector.Host{URL: func(context.Context) (string, error) { return base, nil },
			Key: func() (*ownerrelay.MacKey, error) { return key, nil }, Label: federation.RoomLabel,
			Room:  connector.Room{Protocol: federation.Protocol, MaxChannels: 4, Handler: &fedChannels{l: l, perKey: map[string]int{}}},
			State: func(connected bool, _ error) { once.Do(func() { close(up) }) }})
	}()
	hs := federationServer(ctx, handler, nil)
	go hs.Serve(l)
	t.Cleanup(func() { hs.Close(); cancel(); <-done })
	<-up
	return federation.Code{Relay: base, Room: federation.RoomID(key), Key: hex.EncodeToString(key.Public().Bytes())}
}

// A pairing answer that names another machine than the code is no answer:
// the pairing stays in progress with the error.
func TestFederationPairChecksMachineID(t *testing.T) {
	t.Parallel()
	a := newFedDaemon(t)
	a.start()
	code := fakeMachine(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, federation.PairAnswer{GrantID: "grant_x", MachineID: "mch_99999999999999999999999999999999",
			Epoch: "hep_99999999999999999999999999999999", Scopes: federation.Scopes{Projects: []string{"/w"}}})
	}))
	code.MachineID, code.Name, code.Secret, code.Projects = "mch_"+strings.Repeat("a", 32), "mini", federation.SecretPrefix+strings.Repeat("C", 43), []string{"/w"}
	_, err := a.owner().AddMachine(context.Background(), service.AddMachineRequest{Code: code.String()})
	p := a.list().Paired
	if service.CodeOf(err) != service.Unavailable || len(p) != 1 || p[0].State != "pairing" || !strings.Contains(p[0].LastError, "another machine id") {
		t.Fatalf("%v %+v", err, p)
	}
}

// admin restore refuses a backup that is not an existing Cuejack ledger
// (missing, empty, not SQLite, an empty SQLite database) before it touches the
// current ledger, which stays byte for byte.
func TestFederationRestoreRefusesInvalidBackup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newFedDaemon(t)
	d.start()
	d.halt()
	ledger := filepath.Join(d.dir, "tasks.db")
	original, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"empty": {}, "malformed": []byte("not a SQLite ledger"), "missing": nil} {
		backup := filepath.Join(dir, name+".db")
		if data != nil {
			if err := os.WriteFile(backup, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Restore(ctx, d.dir, backup); err == nil {
			t.Errorf("%s backup restored", name)
		}
		if after, _ := os.ReadFile(ledger); string(after) != string(original) {
			t.Fatalf("%s backup changed the ledger", name)
		}
	}
	if _, err := os.Stat(filepath.Join(d.dir, "replaced")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused restore moved the ledger: %v", err)
	}
	if _, err := Restore(ctx, d.dir, filepath.Join(dir, "empty.db")); !errors.Is(err, task.ErrNotLedger) {
		t.Fatalf("empty: %v", err)
	}
	// A valid but empty SQLite database in WAL mode is no Cuejack backup.
	empty := filepath.Join(dir, "empty-wal.db")
	db, err := testenv.OpenLedger(empty)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE x(a); DROP TABLE x`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Restore(ctx, d.dir, empty); !errors.Is(err, task.ErrNotLedger) || !strings.Contains(err.Error(), "is not a Cuejack ledger") {
		t.Fatalf("empty WAL database: %v", err)
	}
	if after, _ := os.ReadFile(ledger); string(after) != string(original) {
		t.Fatal("an empty WAL database changed the ledger")
	}
	if _, err := os.Stat(filepath.Join(d.dir, "replaced")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused restore moved the ledger: %v", err)
	}
}

func TestFederationRestoreRefusesAnOlderBackup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newFedDaemon(t)
	d.start()
	d.halt()
	ledger := filepath.Join(d.dir, "tasks.db")
	original, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "older.db")
	if err := os.WriteFile(backup, original, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := testenv.OpenLedger(backup)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=78`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	older, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(d.dir)
	if _, err := Restore(ctx, d.dir, backup); !errors.Is(err, task.ErrNotLedger) || !strings.Contains(err.Error(), "older Cuejack") {
		t.Fatalf("restore = %v", err)
	}
	if after, _ := os.ReadFile(ledger); string(after) != string(original) {
		t.Fatal("an older backup changed the ledger")
	}
	if after, _ := os.ReadFile(backup); string(after) != string(older) {
		t.Fatal("the backup was changed")
	}
	if now, _ := os.ReadDir(d.dir); len(now) != len(entries) {
		t.Fatalf("the state directory changed: %d entries, then %d", len(entries), len(now))
	}
}

// Orphan credentials are deleted before the owner socket serves, so the
// cleanup never meets an add writing its credential.
func TestFederationCleanupBeforeServing(t *testing.T) {
	t.Parallel()
	d := newFedDaemon(t)
	for i := 0; i < 500; i++ {
		orphan := filepath.Join(d.dir, "machines", fmt.Sprintf("pai_orphan%04d", i))
		if err := os.MkdirAll(orphan, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(orphan, "key"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.start()
	if left, _ := os.ReadDir(filepath.Join(d.dir, "machines")); len(left) != 0 {
		t.Fatalf("%d orphan credentials remain when the daemon is ready", len(left))
	}
}

// A pending pairing whose key file was replaced by another valid key is never
// paired with it: the add and the start's retry refuse before any call, and
// the pairing and its code stay.
func TestFederationPendingPairingReplacedKey(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	inv := b.invite("a")
	a.faults.set("refuse")
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"}); service.CodeOf(err) != service.Unavailable {
		t.Fatal(err)
	}
	pending := a.list().Paired[0]
	dir := filepath.Join(a.dir, "machines", pending.PairingID)
	original, err := os.ReadFile(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if _, err := ownerrelay.LoadOrCreateKey(other, "k", "key"); err != nil {
		t.Fatal(err)
	}
	replaced, _ := os.ReadFile(filepath.Join(other, "k", "key"))
	if err := os.WriteFile(filepath.Join(dir, "key"), replaced, 0o600); err != nil {
		t.Fatal(err)
	}
	a.faults.set("")
	check := func(what string) {
		t.Helper()
		p := a.list().Paired
		if len(p) != 1 || p[0].State != "pairing" || !strings.Contains(p[0].LastError, "not the key it was made with") || len(b.list().Granted) != 0 {
			t.Fatalf("%s: %+v; B grants %+v", what, p, b.list().Granted)
		}
		if _, err := os.Stat(filepath.Join(dir, "code")); err != nil {
			t.Fatalf("%s: the code is gone: %v", what, err)
		}
	}
	if _, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"}); service.CodeOf(err) != service.Conflict {
		t.Fatalf("add with a replaced key: %v", err)
	}
	check("add")
	before := a.list().Paired[0].UpdatedAt
	a.halt()
	a.start()
	// Wait for the start's retry to record its refusal.
	for deadline := time.Now().Add(testenv.Scale(10 * time.Second)); a.list().Paired[0].UpdatedAt == before; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the start did not retry the pairing")
		}
	}
	check("retry at start")
	// The original key back: the same code pairs.
	a.halt()
	if err := os.WriteFile(filepath.Join(dir, "key"), original, 0o600); err != nil {
		t.Fatal(err)
	}
	a.start()
	if m, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"}); err != nil || m.State != "active" {
		t.Fatalf("original key: %+v %v", m, err)
	}
}

func TestMachineListClearsTheErrorAfterASuccess(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	lastError := func() string {
		t.Helper()
		l, err := r.a.owner().Machines(ctx)
		if err != nil || len(l.Paired) != 1 {
			t.Fatalf("machines: %+v %v", l, err)
		}
		return l.Paired[0].LastError
	}
	r.a.faults.set("refuse")
	if _, err := r.a.agent().Delegate(ctx, r.request("k1", "one")); err == nil {
		t.Fatal("a delegate through a refused link")
	}
	if lastError() == "" {
		t.Fatal("no last error after a failed call")
	}
	r.a.faults.set("")
	if _, err := r.a.agent().Delegate(ctx, r.request("k2", "two")); err != nil {
		t.Fatal(err)
	}
	if e := lastError(); e != "" {
		t.Fatalf("last error after a success: %q", e)
	}
}

// A success clears only the error its call read: a call that fails the same way
// while the success is in flight leaves its error. The newer error is written
// while B's health answer is on its way, with the same text.
func TestMachineListKeepsANewerSameError(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	lastError := func() string {
		t.Helper()
		l, err := r.a.owner().Machines(ctx)
		if err != nil || len(l.Paired) != 1 {
			t.Fatalf("machines: %+v %v", l, err)
		}
		return l.Paired[0].LastError
	}
	r.a.faults.set("refuse")
	if _, err := r.a.agent().Delegate(ctx, r.request("k1", "one")); err == nil {
		t.Fatal("a delegate through a refused link")
	}
	refused := lastError()
	if refused == "" {
		t.Fatal("no last error after a failed call")
	}
	store, err := task.Open(filepath.Join(r.a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// Every health answer while k2 runs, also one of a background call,
	// records the error; hooked, under hookMu, ends that before k3, so no
	// write of the hook lands after k3's success.
	var hookMu sync.Mutex
	hooked := true
	r.a.faults.setRewrite(federation.HealthPath, func(body []byte) []byte {
		hookMu.Lock()
		defer hookMu.Unlock()
		if !hooked {
			return body
		}
		if _, err := store.MachineError(ctx, r.m.PairingID, r.m.State, refused); err != nil {
			t.Error(err)
		}
		return body
	})
	// The call can end at A's bound under load; its answer says to call
	// again (untilKnown).
	untilKnown(t, "delegate k2", func() error { _, err = r.a.agent().Delegate(ctx, r.request("k2", "two")); return err })
	if err != nil {
		t.Fatal(err)
	}
	if e := lastError(); e != refused {
		t.Fatalf("a newer identical error was cleared: %q", e)
	}
	hookMu.Lock()
	hooked = false
	hookMu.Unlock()
	r.a.faults.setRewrite("", nil)
	// The call can end at A's bound under load; its answer says to call
	// again (untilKnown).
	untilKnown(t, "delegate k3", func() error { _, err = r.a.agent().Delegate(ctx, r.request("k3", "three")); return err })
	if err != nil {
		t.Fatal(err)
	}
	if e := lastError(); e != "" {
		t.Fatalf("last error after a success: %q", e)
	}
}

func TestLinkErrorOlderThanASuccessIsNotRecorded(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	r.a.faults.setOn("hold-refuse", federation.HealthPath)
	r.a.faults.mu.Lock()
	held, gate := r.a.faults.held, r.a.faults.gate
	r.a.faults.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := r.a.svc.Load().MachineProviders(asking(ctx), service.Agent, r.m.Name)
		done <- err
	}()
	<-held
	// The call can end at A's bound under load; its answer says to call
	// again (untilKnown).
	var err error
	untilKnown(t, "delegate k1", func() error { _, err = r.a.agent().Delegate(ctx, r.request("k1", "one")); return err })
	if err != nil {
		t.Fatal(err)
	}
	close(gate)
	if err := <-done; err == nil {
		t.Fatal("providers through a refused health answered")
	}
	l, err := r.a.owner().Machines(ctx)
	if err != nil || len(l.Paired) != 1 {
		t.Fatalf("machines: %+v %v", l, err)
	}
	if e := l.Paired[0].LastError; e != "" {
		t.Fatalf("an error older than a success was recorded: %q", e)
	}
}

// A slow initial pairing call ends after a repeat activated the same pairing
// and a link health succeeded.
func TestPairErrorCannotOverwriteANewerLinkSuccess(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.start()
	b.start()
	inv := b.invite("mini")
	a.faults.setOn("hold-refuse", federation.PairPath)
	a.faults.mu.Lock()
	held, gate := a.faults.held, a.faults.gate
	a.faults.mu.Unlock()
	done := make(chan error, 1)
	req := service.AddMachineRequest{Code: inv.Code, Name: "b"}
	go func() { _, err := a.svc.Load().AddMachine(asking(ctx), service.Owner, req); done <- err }()
	<-held
	m, err := a.svc.Load().AddMachine(ctx, service.Owner, req)
	if err != nil || m.State != "active" {
		t.Fatalf("repeat: %+v %v", m, err)
	}
	if _, err := a.svc.Load().MachineProviders(ctx, service.Agent, m.Name); err != nil {
		t.Fatal(err)
	}
	close(gate)
	if err := <-done; err == nil {
		t.Fatal("the held pairing call answered")
	}
	for _, p := range a.list().Paired {
		if p.PairingID == m.PairingID && p.LastError != "" {
			t.Fatalf("an old pairing error overwrote a newer link success: %q", p.LastError)
		}
	}
}

func TestDeclareRestoreRefusesAnOlderLedgerWithoutAWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, mode := range []string{"DELETE", "crash-wal"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			live := filepath.Join(t.TempDir(), "live.db")
			fresh.CopyLedger(t, live)
			db, err := testenv.OpenLedger(live)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			// The older step stays in the WAL: the header still has this
			// build's.
			setup := `PRAGMA wal_autocheckpoint=0; PRAGMA user_version=78`
			if mode == "DELETE" {
				setup += `; PRAGMA journal_mode=DELETE`
			}
			if _, err := db.Exec(setup); err != nil {
				t.Fatal(err)
			}
			if mode == "DELETE" {
				db.Close()
			}
			// A crash-leftover WAL: the files copied while the writer is open.
			ledger := filepath.Join(dir, "tasks.db")
			for _, suffix := range []string{"", "-wal", "-shm"} {
				b, err := os.ReadFile(live + suffix)
				if errors.Is(err, os.ErrNotExist) && (mode == "DELETE" || suffix == "-shm") {
					continue
				}
				if err != nil {
					t.Fatal(suffix, err)
				}
				if err := os.WriteFile(ledger+suffix, b, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			files := func() map[string]string {
				out := map[string]string{}
				for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
					if b, err := os.ReadFile(ledger + suffix); err == nil {
						out[suffix] = string(b)
					}
				}
				return out
			}
			before := files()
			if mode == "crash-wal" && len(before["-wal"]) == 0 {
				t.Fatal("no WAL in the fixture")
			}
			if _, err := DeclareRestore(ctx, dir); !errors.Is(err, task.ErrNotLedger) || !strings.Contains(err.Error(), "older Cuejack") {
				t.Fatalf("declare = %v", err)
			}
			after := files()
			if len(after) != len(before) {
				t.Fatalf("files %d, then %d", len(before), len(after))
			}
			for k, v := range before {
				if after[k] != v {
					t.Fatalf("tasks.db%s was changed", k)
				}
			}
		})
	}
}

// The blind fault drops the answer of a notice pull that started before
// it was set, under no selected path.
func TestBlindDropsAPredatingPull(t *testing.T) {
	t.Parallel()
	var f faults // as newFedDaemon starts: no path selected
	entered, release := make(chan struct{}), make(chan struct{})
	closed := make(chan struct{})
	wrapped := f.wrap(roundTrip(func(*http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: closeNotifier{strings.NewReader("{}"), closed}}, nil
	}))
	req, _ := http.NewRequest(http.MethodGet, "http://synthetic"+federation.NoticesPath, nil)
	done := make(chan error, 1)
	go func() {
		res, err := wrapped.RoundTrip(req)
		if res != nil {
			res.Body.Close()
		}
		done <- err
	}()
	<-entered
	f.setBlind("drop-reply", federation.SendPath)
	close(release)
	if err := <-done; err == nil {
		t.Fatal("a notice pull started before setBlind returned its answer while blind")
	}
	select {
	case <-closed:
	default:
		t.Fatal("the dropped answer's body was not closed")
	}
}

// closeNotifier is a body that tells when it is closed.
type closeNotifier struct {
	io.Reader
	closed chan struct{}
}

func (c closeNotifier) Close() error { close(c.closed); return nil }

// The tie itself is federation's TestCallBoundBelowStreamLimits.
func TestFederationServerBounds(t *testing.T) {
	t.Parallel()
	srv := federationServer(context.Background(), http.NotFoundHandler(), nil)
	if srv.HTTP2 == nil || srv.HTTP2.MaxConcurrentStreams != federation.MaxStreams {
		t.Fatalf("the server's HTTP/2 config: %+v", srv.HTTP2)
	}
	h := newFederationHandler(nil).(*fedHandler)
	if cap(h.slots) != federation.MaxWork || federation.MaxCalls > cap(h.slots) {
		t.Fatalf("%d work slots, MaxWork %d, MaxCalls %d", cap(h.slots), federation.MaxWork, federation.MaxCalls)
	}
}

// pairParallel runs t, a test whose machines call each other, in
// parallel with the package's other tests, but under -race serially: all
// of them at once starved their daemons under -race (views, sends and
// calls passed their bounds, one test took 193 s), and two at a time
// beside the other tests took the package from 447 s to 1034 s.
func pairParallel(t *testing.T) {
	if !testenv.Race {
		t.Parallel()
	}
}

// pairSlots bounds the tests whose daemons (newFedDaemon) run at one
// time without -race; the package's other tests run beside them.
var pairSlots = make(chan struct{}, 2)

// pairHolders are the names of the tests that hold a pair slot.
var pairHolders sync.Map

// pairSlot holds one of pairSlots until t ends, unless t or a test it
// runs in holds one: its subtests share their parent's slot.
func pairSlot(t *testing.T) {
	t.Helper()
	for n := t.Name(); ; n = n[:strings.LastIndex(n, "/")] {
		if _, ok := pairHolders.Load(n); ok {
			return
		}
		if !strings.Contains(n, "/") {
			break
		}
	}
	pairSlots <- struct{}{}
	pairHolders.Store(t.Name(), true)
	t.Cleanup(func() {
		pairHolders.Delete(t.Name())
		<-pairSlots
	})
}
