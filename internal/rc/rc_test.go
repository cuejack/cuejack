package rc_test

import (
	"context"
	"crypto/ecdh"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// rig is the owner web handler over a real service and ledger in temporary
// state, served on a loopback port with the Mac key, so devices reach it
// on the direct route's native channel.
type rig struct {
	t   *testing.T
	svc *service.Service
	st  *task.Store
	db  *sql.DB
	// journal is each session's next journal offset (writes_test.go).
	journal map[string]int64
	url     string
	// server is the handler behind url; the relay connector shares it.
	server *rc.Server
	// mac is the server's Mac key, for the native channel of both routes.
	mac *relay.MacKey
}

// rigOptions change a rig before it serves: owner wraps its rc.Owner,
// silence replaces rc.ChannelSilence.
type rigOptions struct {
	owner   func(rc.Owner) rc.Owner
	silence time.Duration
	// call replaces rc.CallTimeout.
	call time.Duration
	// replySent runs after each reply's send (rc.SetReplySent).
	replySent func()
	// tables runs a Tables runtime for the rig's service (tables_test.go).
	tables  bool
	plugins *harness.Registry
	// routes are the machine's advertised routes (rc.SetAdvertisedRoutes).
	routes []string
	// defaultRelay is the ledger's relay setting default
	// (task.Store.SetDefaultRelay); "" is task.DefaultRelayURL.
	defaultRelay string
}

const tailnetHost = "mac.tail.ts.net"

// rigHosts are the owner hosts of every rig: a proxy name, one written
// with the default port, and one with another port.
var rigHosts = []string{tailnetHost, "other.tail.ts.net:443", "rc.example.dev:8443"}

func newRig(t *testing.T) *rig { return newRigWith(t, rigOptions{}) }

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

func newRigWith(t *testing.T, o rigOptions) *rig {
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.CopyLedger(t, path)
	st, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.SetDefaultRelay(o.defaultRelay)
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc := service.New(st, host.ProfilesConfig(plugins, []host.Profile{rigProfile}), o.plugins)
	running, err := svc.Settings(context.Background(), service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetRunningSettings(running)
	if o.tables {
		startTables(t, svc, st)
	}
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	owner := rc.OwnerService(svc)
	if o.owner != nil {
		owner = o.owner(owner)
	}
	server := rc.New(plugins, owner, port, rigHosts)
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	server.SetMacKey(mac)
	if o.routes != nil {
		server.SetAdvertisedRoutes(o.routes)
	}
	if o.silence != 0 {
		rc.SetChannelSilence(server, o.silence)
	}
	if o.call != 0 {
		rc.SetCallTimeout(server, o.call)
	}
	if o.replySent != nil {
		rc.SetReplySent(server, o.replySent)
	}
	srv.Config.Handler = server
	srv.Start()
	t.Cleanup(srv.Close)
	return &rig{t: t, svc: svc, st: st, db: db, journal: map[string]int64{}, url: srv.URL, server: server, mac: mac}
}

func (r *rig) enroll(name string) string {
	r.t.Helper()
	e, err := r.svc.EnrollDevice(context.Background(), service.Owner, service.EnrollRequest{Name: name})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Code
}

// connect opens a native channel with priv on the rig's direct route.
func (r *rig) connect(priv *ecdh.PrivateKey) *peer {
	r.t.Helper()
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		r.t.Fatal(err)
	}
	return newPeer(r.t, conn)
}

// device pairs a new device over its own channel: a fresh key, a code of
// name, the pair call with the name. It returns the channel, which is
// the device's from the reply on, and the key.
func (r *rig) device(name string) (*peer, *ecdh.PrivateKey) {
	r.t.Helper()
	code := r.enroll(name)
	priv := genKey(r.t)
	p := r.connect(priv)
	p.expect("pair "+name, "pair", `{"code":"`+code+`","name":"`+name+`"}`, 200)
	return p, priv
}

// pairKey pairs key priv as device name in the service, with no channel.
func (r *rig) pairKey(name string, priv *ecdh.PrivateKey) {
	r.t.Helper()
	if _, err := r.svc.PairDevice(context.Background(), service.Owner, service.PairRequest{Code: r.enroll(name),
		Key: hex.EncodeToString(priv.PublicKey().Bytes()), Name: name}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) devices() int {
	r.t.Helper()
	var n int
	if err := r.db.QueryRow(`SELECT count(*) FROM devices`).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// get sends a plain request with Host host ("" for the URL's) and returns
// its status.
func (r *rig) get(method, path, host string) int {
	r.t.Helper()
	hr, err := http.NewRequest(method, r.url+path, strings.NewReader(`{}`))
	if err != nil {
		r.t.Fatal(err)
	}
	if host != "" {
		hr.Host = host
	}
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		r.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// upgrade asks for the native channel with Host host ("" for the URL's)
// and Origin origin ("" for none), and returns the status: 101 when the
// upgrade succeeded.
func upgrade(t *testing.T, url, host, origin string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	if origin != "" {
		h.Set("Origin", origin)
	}
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+rc.ChannelPath, &websocket.DialOptions{Host: host, HTTPHeader: h})
	if err == nil {
		ws.CloseNow()
		return http.StatusSwitchingProtocols
	}
	if resp == nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestPairAndRead(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for _, p := range []string{"/", "/api/status", "/api/pair", "/app.js", "/manifest.webmanifest", "/apple-touch-icon.png"} {
		if got := r.get("GET", p, ""); got != 404 {
			t.Fatalf("%s = %d", p, got)
		}
	}
	code := r.enroll("phone")
	priv := genKey(t)
	p := r.connect(priv)
	var answer struct {
		Device              string          `json:"device"`
		RelayKeyFingerprint string          `json:"relayKeyFingerprint"`
		Relay               json.RawMessage `json:"relay"`
	}
	body := p.expect("pair", "pair", `{"code":"`+strings.ToLower(code)+`"}`, 200)
	key := hex.EncodeToString(priv.PublicKey().Bytes())
	if json.Unmarshal([]byte(body), &answer) != nil || answer.Device != "phone" || answer.RelayKeyFingerprint != relay.Fingerprint(priv.PublicKey().Bytes()) ||
		answer.Relay != nil {
		t.Fatalf("pair = %s", body)
	}
	if got := r.column(`SELECT relay_key FROM devices`); got != key {
		t.Fatalf("stored key = %q", got)
	}
	var v rc.View
	if body := p.expect("status", "status.read", ``, 200); json.Unmarshal([]byte(body), &v) != nil || v.Device != "phone" || v.Epoch == "" ||
		v.Revision == "" || len(v.Devices) != 1 || v.Devices[0].Name != "phone" || v.Repos == nil {
		t.Fatalf("status = %s", body)
	}
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, phone := r.device("phone")

	// Host: only the loopback authority and the owner's names.
	for host, want := range map[string]int{"evil.example": 403, "evil.example:443": 403, tailnetHost: 101, strings.ToUpper(tailnetHost): 101} {
		if got := upgrade(t, r.url, host, ""); got != want {
			t.Fatalf("Host %s = %d, want %d", host, got, want)
		}
	}
	// A browser's Origin must be the host's own.
	loopback := "http://" + strings.TrimPrefix(r.url, "http://")
	for origin, want := range map[string]int{"https://evil.example": 403, "null": 403, strings.Replace(loopback, "http:", "https:", 1): 403, loopback: 101} {
		if got := upgrade(t, r.url, "", origin); got != want {
			t.Fatalf("Origin %s = %d, want %d", origin, got, want)
		}
	}
	if got := upgrade(t, r.url, tailnetHost, "http://"+tailnetHost); got != 403 {
		t.Fatalf("http origin on an owner host = %d", got)
	}

	// Nothing but the channel exists here: no socket route, no MCP
	// endpoint, no page, no earlier API.
	for _, q := range [][2]string{
		{"GET", "/v1/status"}, {"GET", "/v1/devices"}, {"POST", "/v1/devices"}, {"POST", "/mcp"}, {"GET", "/mcp"},
		{"GET", "/api/status"}, {"POST", "/api/pair"}, {"POST", "/api/relay/key"}, {"GET", "/api/relay/ticket"},
		{"POST", "/api/tasks/task_x/cancel"}, {"GET", "/index.html"}, {"GET", "/v1/channel/x"},
	} {
		if got := r.get(q[0], q[1], ""); got != 404 {
			t.Fatalf("%s %s = %d", q[0], q[1], got)
		}
	}
	if got := r.get("GET", "/api/status", "evil.example"); got != 403 {
		t.Fatalf("wrong host = %d", got)
	}

	// An idle device and a revoked one are refused in the handshake.
	_, idle := r.device("idle")
	if _, err := r.db.Exec(`UPDATE devices SET used_at='2026-01-01T00:00:00Z' WHERE name='idle'`); err != nil {
		t.Fatal(err)
	}
	if _, err := direct(r.url, "", idle, r.mac); !isReject(err, relay.RejectUnknownKey) {
		t.Fatalf("idle device: %v", err)
	}
	list, err := r.svc.Devices(context.Background(), service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list.Devices {
		if d.Name == "idle" && !d.Expired {
			t.Fatalf("idle not expired: %+v", d)
		}
	}
	if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, r.deviceID("phone")); err != nil {
		t.Fatal(err)
	}
	if _, err := direct(r.url, "", phone, r.mac); !isReject(err, relay.RejectUnknownKey) {
		t.Fatalf("revoked device: %v", err)
	}
	if n := r.devices(); n != 2 {
		t.Fatalf("devices = %d", n)
	}
}

// blocking is an Owner whose status reads wait until released; every key
// is the device phone, and it has no other operation and no machine list.
type blocking struct {
	rc.Owner
	entered chan struct{}
	release chan struct{}
	revoked *atomic.Bool
}

func (b blocking) Status(ctx context.Context, _ service.StatusRequest) (service.Status, error) {
	b.entered <- struct{}{}
	<-b.release
	return service.Status{Revision: "r"}, nil
}
func (blocking) Pair(context.Context, service.PairRequest) (service.Device, error) {
	return service.Device{}, service.ErrDeviceUnknown
}
func (b blocking) RelayPeer(context.Context, string) (service.RelayPeer, error) {
	if b.revoked != nil && b.revoked.Load() {
		return service.RelayPeer{}, service.ErrDeviceUnknown
	}
	return service.RelayPeer{Device: &service.Device{ID: "dev_x", Name: "phone"}}, nil
}

// holdSlots serves b with mac on a new listener and holds its 16 slots
// with status reads, four on each of four channels. It returns the
// listener's URL and the channels; close b.release to answer them.
func holdSlots(t *testing.T, b blocking, mac *relay.MacKey) (string, []*peer) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	server := rc.New(plugins, b, srv.Listener.Addr().(*net.TCPAddr).Port, nil)
	server.SetMacKey(mac)
	srv.Config.Handler = server
	srv.Start()
	t.Cleanup(srv.Close)
	var peers []*peer
	for range 4 {
		conn, err := direct(srv.URL, "", genKey(t), mac)
		if err != nil {
			t.Fatal(err)
		}
		p := newPeer(t, conn)
		for range 4 {
			p.callID("status.read", ``)
		}
		peers = append(peers, p)
	}
	for range 16 {
		<-b.entered
	}
	return srv.URL, peers
}

func TestConcurrencyBound(t *testing.T) {
	t.Parallel()
	b := blocking{entered: make(chan struct{}, 32), release: make(chan struct{})}
	url, peers := holdSlots(t, b, newMacKey(t))
	code := upgrade(t, url, "", "")
	close(b.release)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade with every slot held = %d", code)
	}
	for _, p := range peers {
		for range 4 {
			if r, ok := p.recv(10 * time.Second).(relay.Reply); !ok || r.Status != 200 {
				t.Fatalf("held = %+v", r)
			}
		}
	}
}

func TestHTTPSProxyHosts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	for host, want := range map[string]int{
		tailnetHost: 101, tailnetHost + ":443": 101, "MAC.tail.ts.net:443": 101,
		"other.tail.ts.net": 101, "other.tail.ts.net:443": 101,
		"rc.example.dev:8443": 101, "rc.example.dev": 403, "rc.example.dev:443": 403, tailnetHost + ":8443": 403,
		"127.0.0.1:443": 403, "127.0.0.1": 403, "localhost": 403,
	} {
		if got := upgrade(t, r.url, host, ""); got != want {
			t.Fatalf("Host %s = %d, want %d", host, got, want)
		}
	}
	// Only an https host loses :443; the loopback authority keeps its port.
	if got := upgrade(t, r.url, strings.TrimPrefix(r.url, "http://")+":443", ""); got == 101 {
		t.Fatal("the loopback authority with :443 was accepted")
	}
	// A browser leaves :443 out of Origin.
	for _, c := range []struct {
		host, origin string
		want         int
	}{
		{tailnetHost + ":443", "https://" + tailnetHost, 101},
		{"other.tail.ts.net", "https://other.tail.ts.net", 101},
		{"rc.example.dev:8443", "https://rc.example.dev:8443", 101},
		{"rc.example.dev:8443", "https://rc.example.dev", 403},
		{tailnetHost, "https://" + tailnetHost + ":8443", 403},
	} {
		if got := upgrade(t, r.url, c.host, c.origin); got != c.want {
			t.Fatalf("Host %s Origin %s = %d, want %d", c.host, c.origin, got, c.want)
		}
	}
}

func TestLostPairingReply(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	code := r.enroll("phone")
	p := r.connect(genKey(t))
	p.callID("pair", `{"code":"`+code+`"}`)
	deadline := time.Now().Add(10 * time.Second)
	for r.devices() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	// The channel ends before the device reads the reply.
	p.conn.Close(context.Background(), relay.CloseNormal)
	r.enroll("live") // a live code admits the handshake
	q := r.connect(genKey(t))
	q.expect("the code again", "pair", `{"code":"`+code+`"}`, 401)
	q.closed(relay.CloseNormal)
	list, err := r.svc.Devices(context.Background(), service.Owner)
	if err != nil || len(list.Devices) != 1 || !list.Devices[0].New || list.Devices[0].Name != "phone" {
		t.Fatalf("list = %+v %v", list, err)
	}
	if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, list.Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	again, _ := r.device("phone")
	again.expect("status", "status.read", ``, 200)
	if n := r.devices(); n != 2 {
		t.Fatalf("devices = %d", n)
	}
}

func TestCredentialsStayOut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	code := r.enroll("phone")
	p := r.connect(genKey(t))
	normal := strings.ReplaceAll(code, "-", "")
	bodies := []string{p.expect("pair", "pair", `{"code":"`+code+`"}`, 200), p.expect("status", "status.read", ``, 200)}
	var v rc.View
	if err := json.Unmarshal([]byte(bodies[1]), &v); err != nil {
		t.Fatal(err)
	}
	list, _ := r.svc.Devices(context.Background(), service.Owner)
	if v.DeviceID == "" || v.DeviceID != list.Devices[0].ID {
		t.Fatalf("view device = %q", v.DeviceID)
	}
	listed, _ := json.Marshal(list)
	bodies = append(bodies, string(listed))
	for _, body := range bodies {
		if strings.Contains(body, normal) || strings.Contains(body, code) {
			t.Fatalf("the code in %q", body)
		}
	}
	// Every text value of every ledger row.
	tables, err := r.db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	for _, n := range names {
		rows, err := r.db.Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, val := range vals {
				var s string
				switch x := val.(type) {
				case string:
					s = x
				case []byte:
					s = string(x)
				}
				if s != "" && strings.Contains(s, normal) {
					t.Fatalf("the code in %s.%s", n, cols[i])
				}
			}
		}
		rows.Close()
	}
}

// The native app reads these fields of the status answer's repositories
// tree: a change to one of them is a contract change.
func TestStatusTreeFieldsForApp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tk, ses, a := r.work("tree-1")
	// The turn ends without a report: the task waits with reason no-report.
	r.observe(ses, task.Observation{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"}, task.Observation{Kind: task.ObsIdle, AttemptID: a.ID})
	p, _ := r.device("phone")
	body := p.expect("status", "status.read", ``, 200)
	var v struct {
		Repositories []map[string]json.RawMessage `json:"repositories"`
		Other        json.RawMessage              `json:"other"`
		Connected    json.RawMessage              `json:"connected"`
	}
	if json.Unmarshal([]byte(body), &v) != nil || len(v.Repositories) == 0 {
		t.Fatalf("status = %s", body)
	}
	// The Other and Connected agents sections are lists, never null.
	if !strings.HasPrefix(string(v.Other), "[") || !strings.HasPrefix(string(v.Connected), "[") {
		t.Fatalf("other = %s, connected = %s", v.Other, v.Connected)
	}
	need := func(where string, m map[string]json.RawMessage, keys ...string) {
		t.Helper()
		for _, k := range keys {
			if _, ok := m[k]; !ok {
				t.Fatalf("%s has no %q: %v", where, k, m)
			}
		}
	}
	var found map[string]json.RawMessage
	for _, repo := range v.Repositories {
		need("repository", repo, "name", "workspaces")
		var ws []map[string]json.RawMessage
		_ = json.Unmarshal(repo["workspaces"], &ws)
		for _, w := range ws {
			need("workspace", w, "identity", "label", "agents")
			var agents []map[string]json.RawMessage
			_ = json.Unmarshal(w["agents"], &agents)
			for _, a := range agents {
				need("agent", a, "handle", "name", "kind", "status", "label", "displayState", "tasks")
				var tasks []map[string]json.RawMessage
				_ = json.Unmarshal(a["tasks"], &tasks)
				for _, x := range tasks {
					if string(x["taskId"]) == `"`+tk.ID+`"` {
						found = x
					}
				}
			}
		}
	}
	if found == nil {
		t.Fatalf("task %s not in the tree: %s", tk.ID, body)
	}
	// The state is a display word; the reason is the ledger's.
	need("task", found, "taskId", "state", "reason", "title", "updatedAt")
	if string(found["reason"]) != `"no-report"` {
		t.Fatalf("reason = %s", found["reason"])
	}
}

func (blocking) Settings(context.Context) (service.SettingsView, error) {
	return service.SettingsView{}, nil
}
func (blocking) UpdateSettings(context.Context, service.SettingsPatch) (service.Settings, error) {
	return service.Settings{}, nil
}
