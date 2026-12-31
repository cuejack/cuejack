package local_test

// The route race between two daemons: A's kept transport dials B's direct
// listener, served by the real rc acceptor, or B's room at a local relay.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// cutProxy forwards TCP connections to a target and can cut them all,
// as a network drop does.
type cutProxy struct {
	l      net.Listener
	target string
	mu     sync.Mutex
	conns  map[net.Conn]bool
}

func newCutProxy(t *testing.T, target string) *cutProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &cutProxy{l: l, target: target, conns: map[net.Conn]bool{}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.pipe(c)
		}
	}()
	t.Cleanup(func() { l.Close(); p.cut() })
	return p
}

func (p *cutProxy) pipe(c net.Conn) {
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.conns[c], p.conns[up] = true, true
	p.mu.Unlock()
	go func() { _, _ = up.(*net.TCPConn).ReadFrom(c); up.Close(); c.Close() }()
	_, _ = c.(*net.TCPConn).ReadFrom(up)
	up.Close()
	c.Close()
}

func (p *cutProxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		c.Close()
	}
	p.conns = map[net.Conn]bool{}
}

// gate is the path from A to B's direct listener, as the owner's proxy
// is in a deployment: it maps the address's name to the loopback
// listener (TLS ends at that proxy; the test has none), and it can die
// and return.
type gate struct {
	target string
	mu     sync.Mutex
	down   bool
	conns  map[net.Conn]bool
}

// dial is the direct client's DialTLSContext: whatever the address
// names, the connection goes to the listener.
func (g *gate) dial(ctx context.Context, network, _ string) (net.Conn, error) {
	g.mu.Lock()
	down := g.down
	g.mu.Unlock()
	if down {
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("the address is down")}
	}
	c, err := (&net.Dialer{}).DialContext(ctx, network, g.target)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.conns[c] = true
	g.mu.Unlock()
	return c, nil
}

// set makes the address die (and cuts its connections) or return.
func (g *gate) set(down bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down = down
	if down {
		for c := range g.conns {
			c.Close()
		}
		g.conns = map[net.Conn]bool{}
	}
}

// syncBuffer is a daemon's log in memory.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// raceLines are the log's race lines for machine name.
func (l *syncBuffer) raceLines(name string) []string {
	var out []string
	for _, line := range strings.Split(l.String(), "\n") {
		if _, rest, ok := strings.Cut(line, "route race to machine "+name+": "); ok {
			out = append(out, rest)
		}
	}
	return out
}

// holdAfter lets one request on path reach the machine, then holds its
// answer until release and loses it: the request's outcome is unknown.
type holdAfter struct {
	path    string
	mu      sync.Mutex
	armed   bool
	held    chan struct{}
	release chan struct{}
}

func (h *holdAfter) arm() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.armed, h.held, h.release = true, make(chan struct{}), make(chan struct{})
}

func (h *holdAfter) wrap(rt http.RoundTripper) http.RoundTripper {
	return roundTripper(func(req *http.Request) (*http.Response, error) {
		res, err := rt.RoundTrip(req)
		h.mu.Lock()
		hold := h.armed && req.URL.Path == h.path && err == nil
		if hold {
			h.armed = false
		}
		held, release := h.held, h.release
		h.mu.Unlock()
		if !hold {
			return res, err
		}
		res.Body.Close()
		close(held)
		<-release
		return nil, errors.New("test: the answer was lost")
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

var routeProfile = host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
	Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}

// pairTo pairs a to b under name, as invite and add do.
func pairTo(t *testing.T, a, b *directDaemon, name string) {
	t.Helper()
	ctx := context.Background()
	inv, err := b.owner().InviteMachine(ctx, service.InviteRequest{Name: "a", Projects: []string{b.dir}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: name})
	if err != nil || m.State != "active" {
		t.Fatalf("pairing %s: %+v %v", name, m, err)
	}
}

// channelOf is a's record of its channel to machine name.
func channelOf(t *testing.T, a *directDaemon, name string) service.ChannelHealth {
	t.Helper()
	rt, err := a.owner().Runtime(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rt.Machines {
		if m.Name == name {
			return m
		}
	}
	return service.ChannelHealth{}
}

// routeRig is two paired daemons for the route race: A, and B ("b" on
// A) whose direct listener A reaches through a gate under the name
// routeName, both at one local relay behind a proxy that can cut its
// sockets. A's route memory runs on the rig's clock.
type routeRig struct {
	t     *testing.T
	a, b  *directDaemon
	gate  *gate
	relay *cutProxy
	url   string
	log   syncBuffer
	hold  *holdAfter
	mu    sync.Mutex
	now   time.Time
}

const routeName = "b.test:8443"

func newRouteRig(t *testing.T) *routeRig {
	t.Helper()
	relaySrv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(relaySrv.Close)
	r := &routeRig{t: t, now: time.Now(), hold: &holdAfter{path: federation.DelegatePath}}
	r.relay = newCutProxy(t, relaySrv.Listener.Addr().String())
	r.url = "ws://" + r.relay.l.Addr().String()
	r.b = startDirectWith(t, directConfig{relay: r.url, hosts: []string{routeName}, set: func(o *local.Options) {
		o.Config = host.ProfilesConfig(plugins, []host.Profile{routeProfile})
	}})
	r.gate = &gate{target: strings.TrimPrefix(r.b.url, "http://"), conns: map[net.Conn]bool{}}
	tr := federation.DirectTransport()
	tr.DialTLSContext = r.gate.dial
	r.a = startDirectWith(t, directConfig{relay: r.url, set: func(o *local.Options) {
		o.FederationRoutes = route.NewMemoryAt(func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now })
		o.FederationDirect = federation.DirectClient(tr)
		o.FederationTransport = r.hold.wrap
		o.Log = &r.log
	}})
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of A:\n%s", r.log.String())
		}
	})
	pairTo(t, r.a, r.b, "b")
	// A learns the address from b's health.
	testenv.Eventually(t, "a health read of b", 30*time.Second, func() bool { return channelOf(t, r.a, "b").Calls > 0 })
	return r
}

// advance moves the route memory's clock.
func (r *routeRig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

// channel waits until A's channel to b is on route. A race runs only when
// a channel is needed, so while a live channel is on the other route it
// cuts the relay's sockets: a relay channel ends, and the next race
// decides again.
func (r *routeRig) channel(route string) service.ChannelHealth {
	r.t.Helper()
	var m service.ChannelHealth
	testenv.Eventually(r.t, "a "+route+" channel to b", 60*time.Second, func() bool {
		m = channelOf(r.t, r.a, "b")
		live := !m.Connected.IsZero() && m.Ended.IsZero()
		if live && m.Route != route {
			r.relay.cut()
			time.Sleep(300 * time.Millisecond)
		}
		return live && m.Route == route
	})
	return m
}

// lastRace is the newest race line of b.
func (r *routeRig) lastRace() string {
	r.t.Helper()
	lines := r.log.raceLines("b")
	if len(lines) == 0 {
		r.t.Fatal("no race line of b")
	}
	return lines[len(lines)-1]
}

// Routes between two daemons, end to end.
func TestFederationRoutesEndToEnd(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t)
	a := r.a

	// No address: the relay, and races of one attempt.
	plain := startDirectWith(t, directConfig{relay: r.url})
	pairTo(t, a, plain, "plain")
	testenv.Eventually(t, "a channel to the machine without an address", 30*time.Second, func() bool {
		return !channelOf(t, a, "plain").Connected.IsZero()
	})
	if m := channelOf(t, a, "plain"); m.Route != "relay" || m.Host != "" {
		t.Fatalf("no address: %+v", m)
	}
	for _, line := range r.log.raceLines("plain") {
		if !strings.HasPrefix(line, "winner relay in ") || strings.Contains(line, "direct") {
			t.Fatalf("a race for a machine without an address: %s", line)
		}
	}

	// A good address: the next channel is direct.
	if m := r.channel("direct"); m.Host != routeName {
		t.Fatalf("a good address: %+v", m)
	}
	if last := r.lastRace(); !strings.HasPrefix(last, "winner direct "+routeName+" in ") || !strings.Contains(last, "direct "+routeName+" won handshake ") {
		t.Fatalf("race line: %s", last)
	}
	testenv.Eventually(t, "a call on the direct channel", 30*time.Second, func() bool {
		m := channelOf(t, a, "b")
		return m.Route == "direct" && m.Calls > 0
	})

	// The address dies: the next channel is the relay, and the address
	// is in cooldown, because its channel died young: the race does not
	// start it while the relay answers.
	r.gate.set(true)
	if m := r.channel("relay"); m.Host != "" {
		t.Fatalf("after the address died: %+v", m)
	}
	if !slices.ContainsFunc(r.log.raceLines("b"), func(l string) bool {
		return strings.HasPrefix(l, "winner relay") && strings.Contains(l, "direct "+routeName+" not started (in cooldown)")
	}) {
		t.Fatalf("no race shows the cooldown:\n%s", strings.Join(r.log.raceLines("b"), "\n"))
	}
	testenv.Eventually(t, "one window per route kind", 30*time.Second, func() bool {
		m := channelOf(t, a, "b")
		return m.Calls > 0 && m.Other != nil && m.Other.Route == "direct" && m.Other.Calls > 0
	})

	// The address returns; after the cooldown it races again and wins.
	r.gate.set(false)
	r.advance(route.MaxCooldown + time.Second)
	if m := r.channel("direct"); m.Host != routeName {
		t.Fatalf("after the cooldown: %+v", m)
	}
	if last := r.lastRace(); !strings.Contains(last, "direct "+routeName+" won handshake ") || strings.Contains(last, "(in cooldown)") {
		t.Fatalf("the race after the cooldown: %s", last)
	}
	if testing.Verbose() {
		t.Logf("race lines of b:\n%s", strings.Join(r.log.raceLines("b"), "\n"))
	}
}

// A keyed write across a route switch settles once: the address dies
// before the direct answer, the repeat settles by its key on the relay,
// and b has one task.
func TestFederationRouteSwitchSettles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRouteRig(t)
	r.channel("direct")
	proj, err := filepath.EvalSymlinks(r.b.dir)
	if err != nil {
		t.Fatal(err)
	}
	proj = filepath.Join(proj, "proj")
	if err := os.Mkdir(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	off := false
	req := service.DelegateRequest{Originator: "o1", Key: "k1", Machine: "b", Profile: "fake", Cwd: proj, Brief: "work", Worktree: &off}
	agent := local.NewClient(r.a.dir, service.Agent)
	t.Cleanup(agent.Close)
	r.hold.arm()
	errc := make(chan error, 1)
	go func() {
		_, err := agent.Delegate(ctx, req)
		errc <- err
	}()
	select {
	case <-r.hold.held:
	case <-time.After(testenv.Scale(30 * time.Second)):
		t.Fatal("the delegate never reached b")
	}
	if m := channelOf(t, r.a, "b"); m.Route != "direct" {
		t.Fatalf("the delegate did not go on the direct channel: %+v", m)
	}
	r.gate.set(true)
	close(r.hold.release)
	if err := <-errc; service.CodeOf(err) != service.Unavailable {
		t.Fatalf("a delegate whose answer was lost: %v", err)
	}
	var tk service.Task
	testenv.Eventually(t, "the repeat to settle on the relay", 60*time.Second, func() bool {
		got, err := agent.Delegate(ctx, req)
		tk = got
		return err == nil
	})
	if m := channelOf(t, r.a, "b"); m.Route != "relay" {
		t.Fatalf("the repeat did not settle on the relay: %+v", m)
	}
	page, err := r.b.owner().Tasks(ctx, service.TasksQuery{All: true})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != tk.ID {
		t.Fatalf("after the route switch: %+v, b has %+v (%v)", tk, page.Tasks, err)
	}
}

// B advertises what its running listener accepts.
func TestRoutesFromRunningListener(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var hosts []string
	for i := range 14 {
		hosts = append(hosts, "h"+string(rune('a'+i))+".example")
	}
	// 16 names, as the setting allows: a loopback name and a repeat.
	hosts = slices.Insert(hosts, 1, "localhost:8443", "HA.example:443")
	var log syncBuffer
	d := startDirectWith(t, directConfig{hosts: hosts, set: func(o *local.Options) { o.Log = &log }})
	// reader opens one federation channel on d's direct path and returns
	// a read of d's advertised routes on it.
	reader := func(d *directDaemon) func() []string {
		t.Helper()
		key := newX25519(t)
		code, source, _ := d.grant(key)
		d.waitOpen()
		conn, err := d.open(federation.DirectPath, key)
		if err != nil {
			t.Fatal(err)
		}
		carrier := federation.NewCarrier(conn)
		tr := federation.NewTransport(func(context.Context) (net.Conn, error) { return carrier, nil })
		t.Cleanup(tr.CloseIdleConnections)
		client := federation.NewClient(tr, code.MachineID, source)
		return func() []string {
			t.Helper()
			h, err := client.Health(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return h.Routes
		}
	}
	routes := reader(d)
	want := []string{"wss://ha.example", "wss://hb.example", "wss://hc.example", "wss://hd.example",
		"wss://he.example", "wss://hf.example", "wss://hg.example", "wss://hh.example"}
	if got := routes(); !slices.Equal(got, want) {
		t.Fatalf("routes = %v", got)
	}
	if !strings.Contains(log.String(), "8 direct addresses are advertised to paired machines; 6 more owner web hosts are not") {
		t.Fatalf("no line about the cut:\n%s", log.String())
	}
	// The setting changes; the running listener and its routes do not.
	st, err := d.owner().Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other := []string{"later.example"}
	if _, err := d.owner().UpdateSettings(ctx, service.SettingsPatch{Revision: &st.Revision, OwnerWebHosts: &other}); err != nil {
		t.Fatal(err)
	}
	if got := routes(); !slices.Equal(got, want) {
		t.Fatalf("routes after a settings change = %v", got)
	}
	// One source: a paired phone's status answer names the same
	// value, also after the settings change.
	device := newX25519(t)
	e, err := d.owner().EnrollDevice(ctx, service.EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := d.open(rc.ChannelPath, device)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx, relay.CloseNormal)
	args, _ := json.Marshal(map[string]string{"code": e.Code, "name": "phone"})
	if r, err := call(conn, "pair", string(args)); err != nil || r.(relay.Reply).Status != 200 {
		t.Fatalf("pair: %+v %v", r, err)
	}
	sub, _ := relay.Sub{Stream: relay.StreamStatus}.Encode()
	if err := conn.Send(ctx, sub); err != nil {
		t.Fatal(err)
	}
	msg, err := conn.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m, err := relay.DecodeChannelFromMac(msg)
	ev, ok := m.(relay.Event)
	var view struct {
		Routes []string `json:"routes"`
	}
	if err != nil || !ok || !ev.Answer || json.Unmarshal(ev.Body, &view) != nil || !slices.Equal(view.Routes, want) {
		t.Fatalf("the phone's status answer names %v (%v), want %v", view.Routes, err, want)
	}
	if got := reader(startDirect(t))(); len(got) != 0 {
		t.Fatalf("a listener without a host advertises %v", got)
	}
}

// silentDirect opens a federation channel on d's direct path with a
// granted key and then reads nothing: no pong reaches d.
func silentDirect(t *testing.T, d *directDaemon) *websocket.Conn {
	t.Helper()
	key := newX25519(t)
	d.grant(key)
	d.waitOpen()
	ws, code := d.upgrade(federation.DirectPath)
	if ws == nil {
		t.Fatalf("upgrade = %d", code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := relay.Dial(ctx, wsTransport{ws}, relay.ClientConfig{Key: key, MacKey: d.mac.Public(), Protocol: federation.Protocol}); err != nil {
		t.Fatal(err)
	}
	return ws
}

// ended says whether the machine closed ws: a read ends at once.
func ended(ws *websocket.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := ws.Read(ctx); err != nil {
			return ctx.Err() == nil
		}
	}
}

// The owner's usage reads go over the pairing's kept channel: four reads
// on a healthy direct channel open no new channel and start no route race.
func TestUsageReadsKeepTheChannel(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t)
	c := local.NewClient(r.a.dir, service.Owner)
	defer c.Close()
	before := r.channel("direct")
	races := len(r.log.raceLines("b"))
	for range 4 {
		got, err := c.Usage(context.Background(), service.UsageQuery{Machines: true})
		if err != nil || len(got.Machines) != 2 || got.Machines[1].State != service.UsageAnswered {
			t.Fatalf("usage read: %+v %v", got.Machines, err)
		}
	}
	after := channelOf(t, r.a, "b")
	if after.Connects != before.Connects || after.Route != "direct" || len(r.log.raceLines("b")) != races {
		t.Fatalf("four usage reads: connects %d -> %d, route %s, %d new races", before.Connects, after.Connects, after.Route, len(r.log.raceLines("b"))-races)
	}
}

// After a wake, B ends a direct federation socket that answers nothing in
// 2 s. Not parallel: the wake is the process's.
func TestDirectWakeProbe(t *testing.T) {
	ws := silentDirect(t, startDirect(t))
	time.Sleep(300 * time.Millisecond)
	connector.Wake()
	time.Sleep(4 * time.Second)
	if !ended(ws) {
		t.Fatal("the machine kept a direct socket that did not answer after a wake")
	}
}

// A restarted A takes the direct route back, with no cut of the relay. b
// keeps running.
func TestDirectAfterRestart(t *testing.T) {
	t.Parallel()
	r := newRouteRig(t)
	first := r.log.raceLines("b")
	if len(first) == 0 || !strings.HasPrefix(first[0], "winner relay in ") || strings.Contains(first[0], "direct") {
		t.Fatalf("the first race of a fresh daemon: %v", first)
	}
	var m service.ChannelHealth
	testenv.Eventually(t, "the direct channel without a cut", 30*time.Second, func() bool {
		m = channelOf(t, r.a, "b")
		return m.Route == "direct" && m.Ended.IsZero()
	})
	if m.Host != routeName || m.Connects != 2 {
		t.Fatalf("after the upgrade: %+v\n%s", m, strings.Join(r.log.raceLines("b"), "\n"))
	}
	// The relay channel drains; its end line says so.
	testenv.Eventually(t, "the relay channel's end", 30*time.Second, func() bool {
		return strings.Contains(r.log.String(), "the channel to machine b ended: relay, age ")
	})
	if testing.Verbose() {
		t.Logf("log of A:\n%s", r.log.String())
	}
}
