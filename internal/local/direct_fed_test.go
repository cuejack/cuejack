package local_test

// The direct listener's two paths, served by the real rc acceptor over a
// real daemon: in this external package because internal/rc imports
// internal/local (through internal/menubar).
import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// directDaemon is a daemon whose owner web listener is rc's, as the
// composition root builds it, with a local relay.
type directDaemon struct {
	t     *testing.T
	dir   string
	url   string // the owner web listener, http://127.0.0.1:<port>
	relay string
	svc   *service.Service
	mac   *relay.MacKey
	// stop ends the daemon; its state directory stays until the test ends.
	stop func() error
}

func startDirect(t *testing.T) *directDaemon { return startDirectWith(t, directConfig{}) }

// directConfig shapes a directDaemon. The zero value is a daemon with
// its own local relay and no owner web host.
type directConfig struct {
	// relay is the relay's URL; "" makes a local relay for this daemon.
	relay string
	// hosts, when set, are the Host names the rc server gets at start,
	// as the owner web hosts setting gives them.
	hosts []string
	// set changes the daemon's options before it starts.
	set func(*local.Options)
	// dir, when set, is the state directory of an earlier daemon: the
	// daemon starts again on it.
	dir string
}

func startDirectWith(t *testing.T, cfg directConfig) *directDaemon {
	t.Helper()
	dir := cfg.dir
	if dir == "" {
		var err error
		if dir, err = os.MkdirTemp("/tmp", "cj-direct-"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.relay == "" {
		relaySrv := httptest.NewServer(&devrelay.Server{})
		t.Cleanup(relaySrv.Close)
		cfg.relay = "ws://" + relaySrv.Listener.Addr().String()
	}
	var svc atomic.Pointer[service.Service]
	opts := local.Options{OwnerWebAddr: "127.0.0.1:0",
		MCP: func(s *service.Service) local.MCPRelay { svc.Store(s); return nil },
		OwnerWeb: func(s *service.Service, port int, hosts []string, key *relay.MacKey) http.Handler {
			if cfg.hosts != nil {
				hosts = cfg.hosts
			}
			srv := rc.New(plugins, rc.OwnerService(s), port, hosts)
			srv.SetMacKey(key)
			return srv
		}}
	// No test asks a real resolver for the dial hints: every name is not
	// found unless the test gives its own lookup.
	opts.HintLookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	if cfg.set != nil {
		cfg.set(&opts)
	}
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return local.ServeWithOptions(ctx, dir, ready, opts) })
	t.Cleanup(func() { stop() })
	d := &directDaemon{t: t, dir: dir, relay: cfg.relay, svc: svc.Load(), stop: stop}
	c := d.owner()
	h, err := c.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d.url = strings.TrimSuffix(h["ownerWeb"], "/")
	st, err := c.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &st.Revision, RelayURL: &d.relay}); err != nil {
		t.Fatal(err)
	}
	if d.mac, err = relay.LoadMacKey(dir); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d *directDaemon) owner() *local.Client {
	c := local.NewClient(d.dir, service.Owner)
	d.t.Cleanup(c.Close)
	return c
}

// grant invites a machine and pairs key as it, as the room's pair route
// would: key then holds an active machine grant. It returns the code and
// the grant's id.
func (d *directDaemon) grant(key *ecdh.PrivateKey) (federation.Code, string, string) {
	d.t.Helper()
	ctx := context.Background()
	inv, err := d.owner().InviteMachine(ctx, service.InviteRequest{Name: "a", Projects: []string{d.dir}})
	if err != nil {
		d.t.Fatal(err)
	}
	code, err := federation.ParseCode(inv.Code)
	if err != nil {
		d.t.Fatal(err)
	}
	b := make([]byte, 16)
	rand.Read(b)
	source := "mch_" + hex.EncodeToString(b)
	fp := federation.Fingerprint(key.PublicKey())
	ans, err := d.svc.Pair(ctx, fp, code.MachineID, federation.PairRequest{Secret: code.Secret, PairingID: "pair_direct",
		MachineID: source, Fingerprint: fp})
	if err != nil || ans.GrantID == "" {
		d.t.Fatalf("pair: %+v %v", ans, err)
	}
	return code, source, ans.GrantID
}

// upgrade opens path; nil and the status when it is refused.
func (d *directDaemon) upgrade(path string) (*websocket.Conn, int) {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(d.url, "http")+path, nil)
	if err != nil {
		if resp == nil {
			d.t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	ws.SetReadLimit(relay.MaxFrame)
	d.t.Cleanup(func() { ws.CloseNow() })
	return ws, http.StatusSwitchingProtocols
}

// open runs the handshake with key on path, with the path's own label.
func (d *directDaemon) open(path string, key *ecdh.PrivateKey) (*relay.Conn, error) {
	d.t.Helper()
	ws, code := d.upgrade(path)
	if ws == nil {
		d.t.Fatalf("%s: upgrade = %d", path, code)
	}
	label := relay.ProtocolV2
	if path == federation.DirectPath {
		label = federation.Protocol
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return relay.Dial(ctx, wsTransport{ws}, relay.ClientConfig{Key: key, MacKey: d.mac.Public(), Protocol: label})
}

// waitOpen waits until the federation path serves: the room is needed.
func (d *directDaemon) waitOpen() {
	d.t.Helper()
	d.firstOpen().CloseNow()
}

// firstOpen is the first socket that the federation path takes, still open:
// one that the test closed can hold its count a moment longer.
func (d *directDaemon) firstOpen() (ws *websocket.Conn) {
	d.t.Helper()
	testenv.Eventually(d.t, "the federation path", 30*time.Second, func() bool {
		ws, _ = d.upgrade(federation.DirectPath)
		return ws != nil
	})
	return ws
}

type wsTransport struct{ c *websocket.Conn }

func (t wsTransport) Send(ctx context.Context, f []byte) error {
	return t.c.Write(ctx, websocket.MessageBinary, f)
}
func (t wsTransport) Recv(ctx context.Context) ([]byte, error) {
	_, b, err := t.c.Read(ctx)
	return b, err
}
func (t wsTransport) Close() error { return t.c.CloseNow() }

func newX25519(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func rejected(err error) bool {
	var r *relay.RejectError
	return errors.As(err, &r)
}

// call sends one call on conn and returns the next message, or the
// channel's end.
func call(conn *relay.Conn, op, args string) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := relay.Call{ID: 1, Op: op, Args: []byte(args)}.Encode()
	if err != nil {
		return nil, err
	}
	if err := conn.Send(ctx, b); err != nil {
		return nil, err
	}
	msg, err := conn.Recv(ctx)
	if err != nil {
		return nil, err
	}
	return relay.DecodeChannelFromMac(msg)
}

func TestFederationDirectGrantOnly(t *testing.T) {
	t.Parallel()
	d := startDirect(t)
	ctx := context.Background()
	if _, code := d.upgrade(federation.DirectPath); code != http.StatusNotFound {
		t.Fatalf("no room hosted = %d", code)
	}
	key := newX25519(t)
	code, source, grantID := d.grant(key)
	d.waitOpen()
	if _, err := d.open(federation.DirectPath, newX25519(t)); !rejected(err) {
		t.Fatalf("self-made key: %v", err)
	}
	conn, err := d.open(federation.DirectPath, key)
	if err != nil {
		t.Fatalf("granted key: %v", err)
	}
	// The federation server answers on it, admitting the request as the
	// room's.
	carrier := federation.NewCarrier(conn)
	tr := federation.NewTransport(func(context.Context) (net.Conn, error) { return carrier, nil })
	defer tr.CloseIdleConnections()
	if h, err := federation.NewClient(tr, code.MachineID, source).Health(ctx); err != nil || h.MachineID != code.MachineID {
		t.Fatalf("health over the direct path: %+v %v", h, err)
	}
	// 8 channels per key, shared with the room: the direct one above and
	// 7 more; a ninth is busy on either path, and a close frees one.
	var held []*relay.Conn
	for range 7 {
		c, err := d.open(federation.DirectPath, key)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	if _, err := d.open(federation.DirectPath, key); !rejected(err) {
		t.Fatalf("ninth direct: %v", err)
	}
	room := code.RoomURL()
	testenv.Eventually(t, "the room at the relay", 30*time.Second, func() bool {
		c, err := connector.DialRoom(ctx, connector.Player{URL: room, HostKey: d.mac.Public(), Key: newX25519(t), Protocol: federation.Protocol})
		if err != nil {
			return false
		}
		c.Close(ctx, relay.CloseNormal)
		return true
	})
	if _, err := connector.DialRoom(ctx, connector.Player{URL: room, HostKey: d.mac.Public(), Key: key, Protocol: federation.Protocol}); !rejected(err) {
		t.Fatalf("ninth through the room: %v", err)
	}
	held[0].Close(ctx, relay.CloseNormal)
	testenv.Eventually(t, "a freed place for the key", 10*time.Second, func() bool {
		c, err := connector.DialRoom(ctx, connector.Player{URL: room, HostKey: d.mac.Public(), Key: key, Protocol: federation.Protocol})
		if err != nil {
			return false
		}
		c.Close(ctx, relay.CloseNormal)
		return true
	})
	// A revoked grant's key is refused at the handshake.
	if _, err := d.owner().RevokeMachine(ctx, grantID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.open(federation.DirectPath, newX25519(t)); !rejected(err) {
		t.Fatalf("self-made key after revoke: %v", err)
	}
	if _, err := d.open(federation.DirectPath, key); !rejected(err) {
		t.Fatalf("revoked key: %v", err)
	}
}

func TestAcceptorRoleByTable(t *testing.T) {
	t.Parallel()
	d := startDirect(t)
	ctx := context.Background()
	machine := newX25519(t)
	d.grant(machine)
	d.waitOpen()
	// A device pairs on its channel.
	enroll := func() string {
		e, err := d.owner().EnrollDevice(ctx, service.EnrollRequest{Name: "phone"})
		if err != nil {
			t.Fatal(err)
		}
		return e.Code
	}
	device := newX25519(t)
	args, _ := json.Marshal(map[string]string{"code": enroll(), "name": "phone"})
	conn, err := d.open(rc.ChannelPath, device)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := call(conn, "pair", string(args)); err != nil || r.(relay.Reply).Status != 200 {
		t.Fatalf("pair: %+v %v", r, err)
	}
	conn.Close(ctx, relay.CloseNormal)
	if _, err := d.open(federation.DirectPath, device); !rejected(err) {
		t.Fatalf("device key on the federation path: %v", err)
	}
	if _, err := d.open(rc.ChannelPath, machine); !rejected(err) {
		t.Fatalf("machine key on the channel: %v", err)
	}
	enroll()
	conn, err = d.open(rc.ChannelPath, machine)
	if err != nil {
		t.Fatalf("machine key with a live code: %v", err)
	}
	var ce *relay.CloseError
	if _, err := call(conn, "status.read", ``); !errors.As(err, &ce) || ce.Code != relay.CloseRevoked {
		t.Fatalf("a read by a key of no device = %v", err)
	}
}

func TestFederationDirectBudget(t *testing.T) {
	t.Parallel()
	d := startDirect(t)
	d.grant(newX25519(t))
	held := []*websocket.Conn{d.firstOpen()}
	for range 47 {
		ws, code := d.upgrade(federation.DirectPath)
		if ws == nil {
			t.Fatalf("upgrade %d = %d", len(held)+1, code)
		}
		held = append(held, ws)
	}
	if _, code := d.upgrade(federation.DirectPath); code != http.StatusServiceUnavailable {
		t.Fatalf("49th = %d", code)
	}
	// The native channel's budget is its own.
	if ws, code := d.upgrade(rc.ChannelPath); ws == nil {
		t.Fatalf("the channel path = %d", code)
	}
	held[0].CloseNow()
	testenv.Eventually(t, "a freed count", 10*time.Second, func() bool {
		ws, _ := d.upgrade(federation.DirectPath)
		if ws != nil {
			ws.CloseNow()
		}
		return ws != nil
	})
}
