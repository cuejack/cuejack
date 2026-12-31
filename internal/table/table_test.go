package table

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMain(m *testing.M) {
	// No test reaches the public relay, the default.
	task.DefaultRelayURL = "ws://127.0.0.1:1"
	testenv.Main(m)
}

// fresh is a migrated ledger, built once per test process.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

func openLedger(t *testing.T, dir string) *task.Store {
	t.Helper()
	path := filepath.Join(dir, "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// clock is a wall clock that tests move.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// line stands in for the network between the Cuejacks and the relay: it
// forwards each TCP connection to the local relay (devrelay), and drop
// cuts every forwarded connection.
type line struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (f *line) drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.Close()
	}
	f.conns = nil
}

func startLine(t *testing.T, target string) *line {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &line{ln: ln}
	t.Cleanup(func() { ln.Close(); f.drop() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				in.Close()
				continue
			}
			f.mu.Lock()
			f.conns = append(f.conns, in, out)
			f.mu.Unlock()
			go func() { io.Copy(out, in); out.Close() }()
			go func() { io.Copy(in, out); in.Close() }()
		}
	}()
	return f
}

// startRelay runs a local relay behind a line; it gives the relay URL.
// While mute is set, the relay drops every frame toward the players.
func startRelay(t *testing.T, mute *atomic.Bool) (*line, string) {
	t.Helper()
	srv := httptest.NewServer(&devrelay.Server{Tamper: func(toMac bool, f []byte) [][]byte {
		if !toMac && mute.Load() {
			return nil
		}
		return [][]byte{f}
	}})
	t.Cleanup(srv.Close)
	l := startLine(t, srv.Listener.Addr().String())
	return l, "ws://" + l.ln.Addr().String()
}

// cuejack is one owner's Cuejack: its state directory, ledger and
// Tables runtime.
type cuejack struct {
	dir   string
	store *task.Store
	rt    *Runtime
	stop  func()
	log   *logBuffer
}

// logBuffer is a Runtime's log that tests read.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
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

// newCuejack starts a Cuejack whose relay setting is relayURL ("" is
// none).
func newCuejack(t *testing.T, c *clock, relayURL string) *cuejack {
	t.Helper()
	return newCuejackWith(t, c, relayURL, "")
}

// newCuejackWith is newCuejack whose ledger has defaultRelay as the relay
// setting's default ("" is task.DefaultRelayURL).
func newCuejackWith(t *testing.T, c *clock, relayURL, defaultRelay string) *cuejack {
	t.Helper()
	dir := t.TempDir()
	store := openLedger(t, dir)
	store.SetDefaultRelay(defaultRelay)
	if relayURL != "" {
		setRelay(t, store, relayURL)
	}
	log := &logBuffer{}
	rt := New(Options{Store: store, StateDir: dir, Now: c.now, Log: log})
	rt.manualSweep = true
	ctx, cancel := context.WithCancel(context.Background())
	wait := rt.Start(ctx)
	q := &cuejack{dir: dir, store: store, rt: rt, log: log}
	q.stop = func() { cancel(); wait() }
	t.Cleanup(func() { q.stop(); store.Close() })
	return q
}

func setRelay(t *testing.T, store *task.Store, relayURL string) {
	t.Helper()
	s, _ := store.Settings(context.Background())
	if _, err := store.UpdateSettings(context.Background(), task.SettingsPatch{Revision: &s.Revision, RelayURL: &relayURL}); err != nil {
		t.Fatal(err)
	}
}

// world is a host and two players, all with the same relay.
type world struct {
	clock   *clock
	host    *cuejack
	line    *line
	relay   string
	mute    atomic.Bool
	players []*cuejack
}

func newWorld(t *testing.T) *world {
	t.Helper()
	c := &clock{at: time.Now()}
	w := &world{clock: c}
	w.line, w.relay = startRelay(t, &w.mute)
	w.host = newCuejack(t, c, w.relay)
	w.players = []*cuejack{newCuejack(t, c, w.relay), newCuejack(t, c, w.relay)}
	return w
}

// room is the URL of a hosted table's room.
func (w *world) room(t *testing.T, id string) string {
	k, err := w.host.rt.ownerKey()
	if err != nil {
		t.Fatal(err)
	}
	return connector.RoomURL(w.relay, connector.RoomID(roomSecret(k, id)))
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting: %s", what)
}

func refusal(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Message
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func (q *cuejack) show(t *testing.T, ref string) View {
	t.Helper()
	v, err := q.rt.Show(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (q *cuejack) gone(ref string) bool {
	_, err := q.rt.Show(context.Background(), ref)
	var e *Error
	return errors.As(err, &e) && e.Kind == NotFound
}

func connected(v View, name string) bool {
	for _, p := range v.Players {
		if p.Name == name {
			return p.Connected
		}
	}
	return false
}

func TestOwnerKeyFile(t *testing.T) {
	dir := t.TempDir()
	store := openLedger(t, dir)
	defer store.Close()
	rt := New(Options{Store: store, StateDir: dir})
	// The status's overview without a table is no use.
	if o, err := rt.Overview(context.Background(), 5); err != nil || len(o.Tables) != 0 || o.Identity.Key != "" {
		t.Fatalf("overview %+v %v", o, err)
	}
	if _, err := os.Stat(filepath.Join(dir, keyDir)); !os.IsNotExist(err) {
		t.Fatal("the owner key was made before its first use")
	}
	id, err := rt.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, keyDir, keyName))
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 32 {
		t.Fatalf("owner key file: %v %v", info, err)
	}
	again, _ := New(Options{Store: store, StateDir: dir}).Identity(context.Background())
	if again.Key != id.Key || id.Fingerprint != Fingerprint(id.Key) || len(id.Fingerprint) != 16 || id.Relay != task.DefaultRelayURL {
		t.Fatalf("identity %+v, again %+v", id, again)
	}
}

func TestRoomSecret(t *testing.T) {
	a, _ := relay.LoadOrCreateKey(t.TempDir(), keyDir, keyName)
	b, _ := relay.LoadOrCreateKey(t.TempDir(), keyDir, keyName)
	id, other := "tbl_"+strings.Repeat("1", 32), "tbl_"+strings.Repeat("2", 32)
	s := roomSecret(a, id)
	if s != roomSecret(a, id) || s == roomSecret(a, other) || s == roomSecret(b, id) || len(s) != 43 {
		t.Fatalf("room secrets: %q", s)
	}
	if connector.RoomID(s) != devrelay.RoomOf(s) || connector.RoomID(s) == connector.RoomID(roomSecret(a, other)) {
		t.Fatalf("room id %s, the relay's %s", connector.RoomID(s), devrelay.RoomOf(s))
	}
}

func TestDefaultRelay(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	lone := newCuejackWith(t, w.clock, "", w.relay)
	if id, _ := lone.rt.Identity(ctx); id.Relay != w.relay {
		t.Fatalf("identity %+v", id)
	}
	tbl, err := lone.rt.Create(ctx, CreateRequest{Name: "solo", As: "Lone"})
	if err != nil || !tbl.Link.Connected {
		t.Fatalf("create through the default relay: %+v %v", tbl, err)
	}
	inv, err := lone.rt.Invite(ctx, tbl.ID, InviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := ParseCode(inv.Code); c.Relay != w.relay {
		t.Fatalf("code relay %q", c.Relay)
	}
	player := newCuejack(t, w.clock, "")
	if _, err := player.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Player"}); err != nil {
		t.Fatalf("join without a relay setting: %v", err)
	}
	// The setting replaces the default at the next use.
	var mute atomic.Bool
	_, other := startRelay(t, &mute)
	setRelay(t, lone.store, other)
	if inv, err := lone.rt.Invite(ctx, tbl.ID, InviteRequest{}); err != nil {
		t.Fatal(err)
	} else if c, _ := ParseCode(inv.Code); c.Relay != other {
		t.Fatalf("code relay %q", c.Relay)
	}
}

func TestInvitationCode(t *testing.T) {
	c := Code{Relay: "wss://relay.example.dev", Room: strings.Repeat("cd", 32), Key: strings.Repeat("ab", 32), Secret: strings.Repeat("A", 43), Expires: task.Stamp(time.Now())}
	got, err := ParseCode(" " + c.String() + "\n")
	if err != nil || got != c {
		t.Fatalf("round trip %+v %v", got, err)
	}
	if c.RoomURL() != "wss://relay.example.dev/v1/table/"+c.Room {
		t.Fatal(c.RoomURL())
	}
	// A code of the Funnel transport is refused.
	funnel := "cjt1." + base64.RawURLEncoding.EncodeToString([]byte(`{"a":"mini.tail1234.ts.net:8443","k":"`+c.Key+`","s":"`+c.Secret+`","e":"`+c.Expires+`"}`))
	http := c
	http.Relay = "https://relay.example.dev"
	long := c
	long.Relay = "wss://relay.example.dev/" + strings.Repeat("p", maxRelayURL)
	for _, bad := range []string{"cjt1.!!", funnel, "cjm1." + strings.TrimPrefix(c.String(), CodePrefix), CodePrefix + "e30", http.String(), long.String()} {
		if _, err := ParseCode(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}

func TestCreateInviteJoin(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	alice, bob := w.players[0], w.players[1]
	if _, err := w.host.rt.Create(ctx, CreateRequest{Name: "review", As: "Robin", ExpiresSeconds: 60}); refusal(err) != "a temporary table lasts 1 hour to 30 days" {
		t.Fatalf("short table: %v", err)
	}
	tbl, err := w.host.rt.Create(ctx, CreateRequest{Name: "review", As: "Robin", ExpiresSeconds: 3600})
	if err != nil || tbl.Role != "host" || tbl.ExpiresAt == "" {
		t.Fatalf("create %+v %v", tbl, err)
	}
	once, err := w.host.rt.Invite(ctx, "review", InviteRequest{})
	if err != nil || once.Reusable || once.ExpiresAt != tbl.ExpiresAt {
		t.Fatalf("invite %+v %v (an invitation ends no later than its table)", once, err)
	}
	preview, err := alice.rt.Preview(ctx, once.Code)
	hostID, _ := w.host.rt.Identity(ctx)
	if err != nil || preview.Name != "review" || preview.Host.Fingerprint != hostID.Fingerprint || preview.Host.Name != "Robin" || len(preview.Players) != 0 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if !alice.gone(tbl.ID) {
		t.Fatal("a preview joined")
	}
	joined, err := alice.rt.Join(ctx, JoinRequest{Code: once.Code, As: "Alice"})
	if err != nil || joined.Role != "player" || joined.ID != tbl.ID || joined.Link == nil || !joined.Link.Connected || joined.ExpiresAt != tbl.ExpiresAt {
		t.Fatalf("join %+v %v", joined, err)
	}
	eventually(t, "the host sees Alice connected", func() bool { return connected(w.host.show(t, tbl.ID), "Alice") })
	eventually(t, "Alice sees herself in the roster", func() bool { return connected(alice.show(t, tbl.ID), "Alice") })
	// A one-time invitation is used up.
	if _, err := bob.rt.Join(ctx, JoinRequest{Code: once.Code, As: "Bob"}); !strings.Contains(refusal(err), "unknown or used up") {
		t.Fatalf("second use of a one-time code: %v", err)
	}
	// A changed secret is refused, and a key-mismatched host never answers.
	code, _ := ParseCode(once.Code)
	code.Secret = strings.Repeat("x", 43)
	if _, err := bob.rt.Join(ctx, JoinRequest{Code: code.String(), As: "Bob"}); !strings.Contains(refusal(err), "unknown or used up") {
		t.Fatalf("wrong secret: %v", err)
	}
	code.Key = hostKeyOf(t, bob)
	if _, err := alice.rt.Preview(ctx, code.String()); !strings.Contains(refusal(err), "cannot reach the host") {
		t.Fatalf("another host key: %v", err)
	}
	// A reusable invitation admits several players.
	reusable, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	if err != nil || !reusable.Reusable {
		t.Fatal(err)
	}
	if _, err := bob.rt.Join(ctx, JoinRequest{Code: reusable.Code, As: "Bob"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Alice sees Bob", func() bool { return connected(alice.show(t, tbl.ID), "Bob") })
	v := w.host.show(t, tbl.ID)
	if len(v.Players) != 2 || len(v.Invitations) != 1 || v.Invitations[0].Uses != 1 {
		t.Fatalf("host view %+v", v)
	}
	// The host cannot join its own table, nor a player leave one it hosts.
	if _, err := w.host.rt.Join(ctx, JoinRequest{Code: reusable.Code, As: "Robin"}); !strings.Contains(refusal(err), "a table you host") {
		t.Fatalf("join own table: %v", err)
	}
	if _, err := w.host.rt.Leave(ctx, tbl.ID); !strings.Contains(refusal(err), "close it") {
		t.Fatalf("host leave: %v", err)
	}
	// An invitation past its end is refused by the code's own end, and
	// by the host's check when the code claims a later one.
	long, _ := w.host.rt.Create(ctx, CreateRequest{Name: "long", As: "Robin"})
	short, _ := w.host.rt.Invite(ctx, long.ID, InviteRequest{ExpiresSeconds: 3600})
	w.clock.add(time.Hour)
	if _, err := alice.rt.Preview(ctx, short.Code); !strings.Contains(refusal(err), "the invitation expired at") {
		t.Fatalf("expired code: %v", err)
	}
	code, _ = ParseCode(short.Code)
	code.Expires = task.Stamp(w.clock.now().Add(time.Hour))
	if _, err := alice.rt.Preview(ctx, code.String()); refusal(err) != "the host refused: the invitation expired" {
		t.Fatalf("host check of an expired invitation: %v", err)
	}
}

func hostKeyOf(t *testing.T, q *cuejack) string {
	id, err := q.rt.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return id.Key
}

// gather makes a durable table with Alice and Bob joined and connected.
func gather(t *testing.T, w *world, expires int64) View {
	t.Helper()
	return gatherAs(t, w, expires, "Alice", "Bob")
}

// gatherAs is gather with the players' names.
func gatherAs(t *testing.T, w *world, expires int64, alice, bob string) View {
	t.Helper()
	ctx := context.Background()
	tbl, err := w.host.rt.Create(ctx, CreateRequest{Name: "pair", As: "Robin", ExpiresSeconds: expires})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{alice, bob} {
		if _, err := w.players[i].rt.Join(ctx, JoinRequest{Code: inv.Code, As: name}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "both connected", func() bool {
		v := w.host.show(t, tbl.ID)
		return connected(v, alice) && connected(v, bob)
	})
	return tbl
}

func ledgerEmpty(t *testing.T, q *cuejack, id string) {
	t.Helper()
	ctx := context.Background()
	if _, err := q.store.Table(ctx, id); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("table row stays: %v", err)
	}
	players, _ := q.store.TablePlayers(ctx, id)
	invs, _ := q.store.TableInvitations(ctx, id)
	if len(players)+len(invs) != 0 {
		t.Fatalf("records stay: %v %v", players, invs)
	}
	if n := kickedKeys(t, q, id); n != 0 {
		t.Fatalf("kicked keys stay: %d", n)
	}
}

func TestKickAndLeave(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	alice, bob := w.players[0], w.players[1]
	if _, err := w.host.rt.Kick(ctx, tbl.ID, "Alice"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "Alice's copy is deleted", func() bool { return alice.gone(tbl.ID) })
	ledgerEmpty(t, alice, tbl.ID)
	eventually(t, "Bob sees Alice gone", func() bool {
		v := bob.show(t, tbl.ID)
		return len(v.Players) == 1 && v.Players[0].Name == "Bob"
	})
	// Bob leaves: the host is told and the copy is deleted.
	out, err := bob.rt.Leave(ctx, "pair")
	if err != nil || !out.Told {
		t.Fatalf("leave %+v %v", out, err)
	}
	ledgerEmpty(t, bob, tbl.ID)
	if v := w.host.show(t, tbl.ID); len(v.Players) != 0 {
		t.Fatalf("host roster after kick and leave: %+v", v.Players)
	}
	// A kicked player's key is not at the table: its hello is refused.
	if _, err := w.host.store.TableMember(ctx, tbl.ID, hostKeyOf(t, alice), w.clock.now); !errors.Is(err, task.ErrNotAtTable) {
		t.Fatal(err)
	}
	// No invitation admits the kicked key again, a reusable one made before
	// or after the kick included; another key with the same code is admitted,
	// and the code still works.
	fresh, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	once, _ := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{})
	for _, code := range []string{fresh.Code, once.Code} {
		if _, err := alice.rt.Join(ctx, JoinRequest{Code: code, As: "Alice"}); refusal(err) != "the host refused: you were removed from this table" {
			t.Fatalf("kicked key rejoins: %v", err)
		}
	}
	if _, err := bob.rt.Join(ctx, JoinRequest{Code: fresh.Code, As: "Bob"}); err != nil {
		t.Fatalf("another key with the same code: %v", err)
	}
	if _, err := w.players[1].rt.Preview(ctx, once.Code); err != nil {
		t.Fatalf("the one-time code was used up by a refused join: %v", err)
	}
	if alice.gone(tbl.ID) == false {
		t.Fatal("a refused join kept a copy")
	}
	if v := w.host.show(t, tbl.ID); len(v.Players) != 1 || v.Players[0].Name != "Bob" {
		t.Fatalf("roster after the refused rejoin: %+v", v.Players)
	}
}

func TestCloseDeletesRecordsOnBothSides(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	if _, err := w.host.rt.Kick(ctx, tbl.ID, "Bob"); err != nil {
		t.Fatal(err)
	}
	if n := kickedKeys(t, w.host, tbl.ID); n != 1 {
		t.Fatalf("kicked keys: %d", n)
	}
	if _, err := w.host.rt.Close(ctx, "pair"); err != nil {
		t.Fatal(err)
	}
	ledgerEmpty(t, w.host, tbl.ID)
	for _, p := range w.players {
		eventually(t, "the player's copy is deleted", func() bool { return p.gone(tbl.ID) })
		ledgerEmpty(t, p, tbl.ID)
	}
}

func TestExpiryDuringAConnection(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 3600)
	w.clock.add(time.Hour)
	// The next request on a link already sees the end, before any sweep.
	if _, err := w.host.store.TableMember(ctx, tbl.ID, hostKeyOf(t, w.players[0]), w.clock.now); !errors.Is(err, task.ErrTableExpired) {
		t.Fatalf("member at the end: %v", err)
	}
	w.host.rt.sweep(ctx)
	ledgerEmpty(t, w.host, tbl.ID)
	for _, p := range w.players {
		eventually(t, "the player's copy is deleted", func() bool { return p.gone(tbl.ID) })
		ledgerEmpty(t, p, tbl.ID)
	}
}

func TestExpiryAtAdmission(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl, err := w.host.rt.Create(ctx, CreateRequest{Name: "brief", As: "Robin", ExpiresSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	// Neither side swept: the code's own end and the host's check refuse.
	w.clock.add(time.Hour)
	if _, err := w.players[0].rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"}); !strings.Contains(refusal(err), "expired") {
		t.Fatalf("join after the end: %v", err)
	}
	code, _ := ParseCode(inv.Code)
	code.Expires = task.Stamp(w.clock.now().Add(time.Hour))
	if _, err := w.players[0].rt.Join(ctx, JoinRequest{Code: code.String(), As: "Alice"}); !strings.Contains(refusal(err), "the table expired") {
		t.Fatalf("host admission after the end: %v", err)
	}
}

func TestPlayerEndsATableItsHostCannotTell(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 3600)
	w.host.stop()
	w.line.drop()
	w.clock.add(time.Hour)
	w.players[0].rt.sweep(ctx)
	ledgerEmpty(t, w.players[0], tbl.ID)
}

func TestReconnectAfterADrop(t *testing.T) {
	w := newWorld(t)
	tbl := gather(t, w, 0)
	w.line.drop()
	eventually(t, "the host sees the drop", func() bool { return !connected(w.host.show(t, tbl.ID), "Alice") })
	eventually(t, "Alice reconnects", func() bool {
		v := w.players[0].show(t, tbl.ID)
		return v.Link.Connected && connected(w.host.show(t, tbl.ID), "Alice")
	})
	// A restarted player reconnects from its copy.
	w.players[1].stop()
	eventually(t, "the host sees Bob gone", func() bool { return !connected(w.host.show(t, tbl.ID), "Bob") })
	bob := w.players[1]
	rt := New(bob.rt.opts)
	ctx, cancel := context.WithCancel(context.Background())
	wait := rt.Start(ctx)
	defer func() { cancel(); wait() }()
	eventually(t, "Bob reconnects after a restart", func() bool { return connected(w.host.show(t, tbl.ID), "Bob") })
}

func TestRoomBounds(t *testing.T) {
	saved := admitTimeout
	admitTimeout = 300 * time.Millisecond
	defer func() { admitTimeout = saved }()
	w := newWorld(t)
	tbl, _ := w.host.rt.Create(context.Background(), CreateRequest{Name: "bounds", As: "Host"})
	eventually(t, "the room opens", func() bool { return w.host.show(t, tbl.ID).Link.Connected })
	room := w.room(t, tbl.ID)
	c, err := w.players[0].rt.dial(context.Background(), room, hostKeyOf(t, w.host))
	if err != nil {
		t.Fatal(err)
	}
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.Recv(rctx); err == nil || rctx.Err() != nil {
		t.Fatalf("a silent channel stays: %v", err)
	}
	if maxChannels != devrelay.RoomMaxPlayers {
		t.Fatalf("the host carries %d channels, the relay admits %d sockets", maxChannels, devrelay.RoomMaxPlayers)
	}
	var held []*websocket.Conn
	defer func() {
		for _, ws := range held {
			ws.CloseNow()
		}
	}()
	eventually(t, "the silent socket is gone", func() bool {
		ws, _, err := websocket.Dial(context.Background(), room, nil)
		if err == nil {
			ws.CloseNow()
		}
		return err == nil
	})
	for range maxChannels {
		ws, _, err := websocket.Dial(context.Background(), room, nil)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, ws)
	}
	_, err = w.players[0].rt.dial(context.Background(), room, hostKeyOf(t, w.host))
	var full *connector.RoomError
	if !errors.As(err, &full) || full.Status != 503 || full.Reason != "room full" {
		t.Fatalf("over the room's bound: %v", err)
	}
}

// Reservations count before the handshake sends its reply. In particular,
// concurrent hellos cannot all pass while none has reached ServeChannel.
func TestPerKeyHandshakeReservations(t *testing.T) {
	r := New(Options{})
	h := hostChannels{r, &room{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	key := make([]byte, 32)
	var releases []func()
	releaseAll := func() {
		for _, release := range releases {
			release()
		}
		releases = nil
	}
	defer releaseAll()
	reserve := func() {
		t.Helper()
		for range maxPerKey {
			release, err := h.AuthorizeRelay(ctx, key)
			if err != nil || release == nil {
				t.Fatal("missing reservation:", err)
			}
			releases = append(releases, release)
		}
	}
	reserve()
	// Cancellation requests a stop; it does not prove the handler ended.
	cancel()
	if release, err := h.AuthorizeRelay(ctx, key); !errors.Is(err, relay.ErrBusy) {
		if release != nil {
			release()
		}
		t.Fatalf("pending handshakes exceeded the per-key limit: %v", err)
	}
	// A failed handshake, or a handler that finished its close, releases
	// the reservation through the connector's exit path.
	releaseAll()
	ctx = context.Background()
	reserve()
}

func TestPerKeyLimit(t *testing.T) {
	w := newWorld(t)
	read, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	w.host.rt.firstHook = func(op string) {
		if op == opPreview {
			read <- struct{}{}
			<-release
		}
	}
	tbl := gather(t, w, 0)
	alice := w.players[0]
	hostKey := hostKeyOf(t, w.host)
	var conns []*relay.Conn
	defer func() {
		for _, c := range conns {
			c.Close(context.Background(), relay.CloseNormal)
		}
	}()
	// Alice's link holds one; she may open maxPerKey-1 more.
	for range maxPerKey - 1 {
		c, err := alice.rt.dial(context.Background(), w.room(t, tbl.ID), hostKey)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		// Hold a first request after the host read it. Silent channels
		// would instead expire on the admission timer under enough load.
		if err := c.Send(context.Background(), encode(frame{Op: opPreview})); err != nil {
			t.Fatal(err)
		}
		<-read
	}
	var reject *relay.RejectError
	if _, err := alice.rt.dial(context.Background(), w.room(t, tbl.ID), hostKey); !errors.As(err, &reject) || reject.Code != relay.RejectBusy {
		t.Fatalf("over the per-key limit: %v", err)
	}
	// Another key is not limited by Alice's.
	c, err := w.players[1].rt.dial(context.Background(), w.room(t, tbl.ID), hostKey)
	if err != nil {
		t.Fatal(err)
	}
	conns = append(conns, c)
}

func TestProtocolLabel(t *testing.T) {
	w := newWorld(t)
	tbl, _ := w.host.rt.Create(context.Background(), CreateRequest{Name: "label", As: "Host"})
	eventually(t, "the room opens", func() bool { return w.host.show(t, tbl.ID).Link.Connected })
	hostKey, _ := w.host.rt.ownerKey()
	k, _ := w.players[0].rt.ownerKey()
	ws, _, err := websocket.Dial(context.Background(), w.room(t, tbl.ID), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := relay.Dial(context.Background(), connector.NewPlayerSocket(ws), relay.ClientConfig{Key: k.Private(), MacKey: hostKey.Public()}); err == nil {
		t.Fatal("an owner relay handshake opened a table channel")
	}
}

// rawSQL runs a statement on a Cuejack's ledger outside the store.
// The shared helper applies the store's connection policy, so a fixture
// mutation waits for a runtime write instead of failing at once.
func rawSQL(t *testing.T, q *cuejack, query string, args ...any) {
	t.Helper()
	db, err := testenv.OpenLedger(filepath.Join(q.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// kickedKeys counts a hosted table's kicked keys in the ledger.
func kickedKeys(t *testing.T, q *cuejack, id string) int {
	t.Helper()
	db, err := testenv.OpenLedgerReadOnly(filepath.Join(q.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM table_kicked WHERE table_id=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestJoinRefusesAnotherHostsTableID(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	alice := w.players[0]
	ta, err := w.host.rt.Create(ctx, CreateRequest{Name: "trusted", As: "Host A"})
	if err != nil {
		t.Fatal(err)
	}
	ia, _ := w.host.rt.Invite(ctx, ta.ID, InviteRequest{Reusable: true})
	if _, err := alice.rt.Join(ctx, JoinRequest{Code: ia.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	b := newCuejack(t, w.clock, w.relay)
	tb, _ := b.rt.Create(ctx, CreateRequest{Name: "other", As: "Host B"})
	rawSQL(t, b, "UPDATE tables SET id=? WHERE id=?", ta.ID, tb.ID)
	// Host B's room of the reused id opens once its daemon starts again.
	b.stop()
	b.rt = New(b.rt.opts)
	b.rt.manualSweep = true
	bctx, bcancel := context.WithCancel(context.Background())
	bwait := b.rt.Start(bctx)
	defer func() { bcancel(); bwait() }()
	eventually(t, "host B's room opens", func() bool {
		v, err := b.rt.Show(ctx, ta.ID)
		return err == nil && v.Link != nil && v.Link.Connected
	})
	ib, err := b.rt.Invite(ctx, ta.ID, InviteRequest{Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = alice.rt.Join(ctx, JoinRequest{Code: ib.Code, As: "Alice"})
	if !strings.Contains(refusal(err), "from another host") || !strings.Contains(refusal(err), "left the table again") {
		t.Fatalf("join of a reused id: %v", err)
	}
	stored, err := alice.store.Table(ctx, ta.ID)
	if err != nil || stored.HostKey != ta.Host.Key || stored.Name != "trusted" || stored.Address != w.room(t, ta.ID) {
		t.Fatalf("the copy changed: %+v %v", stored, err)
	}
	if v := alice.show(t, ta.ID); !v.Link.Connected || !connected(w.host.show(t, ta.ID), "Alice") {
		t.Fatalf("the first host's link was stopped: %+v", v.Link)
	}
	eventually(t, "host B's roster is empty again", func() bool {
		players, _ := b.store.TablePlayers(ctx, ta.ID)
		return len(players) == 0
	})
}

// An end passes while the admission waits for the ledger's write lock.
func TestExpiryWhileWaitingForTheLedger(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "expiry", As: "Host"})
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{ExpiresSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	w.clock.add(3599 * time.Second)
	db, err := testenv.OpenLedger(filepath.Join(w.host.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lock, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	var once sync.Once
	w.host.rt.firstHook = func(string) { once.Do(func() { close(read) }) }
	joined := make(chan error, 1)
	go func() {
		_, err := w.players[0].rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"})
		joined <- err
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		lock.ExecContext(ctx, "ROLLBACK")
		t.Fatal("the host read no first message")
	}
	// The admission now waits for the lock; the end passes meanwhile.
	time.Sleep(200 * time.Millisecond)
	w.clock.add(2 * time.Second)
	if _, err := lock.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-joined; refusal(err) != "the host refused: the invitation expired" {
		t.Fatalf("join across the end: %v", err)
	}
	if players, _ := w.host.store.TablePlayers(ctx, tbl.ID); len(players) != 0 {
		t.Fatalf("admitted after the end: %+v", players)
	}
}

func TestCloseReportsAFailedDelete(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	rawSQL(t, w.host, "CREATE TRIGGER deny_table_delete BEFORE DELETE ON tables BEGIN SELECT RAISE(ABORT,'injected storage failure'); END")
	w.host.rt.mu.Lock()
	var links []*hostLink
	for _, link := range w.host.rt.hosted[tbl.ID] {
		links = append(links, link)
	}
	w.host.rt.mu.Unlock()
	_, err := w.host.rt.Close(ctx, tbl.ID)
	if e, ok := err.(*Error); !ok || e.Kind != Unavailable || !strings.Contains(e.Message, "is not closed") {
		t.Fatalf("close with a failed delete: %v", err)
	}
	if _, err := w.host.store.Table(ctx, tbl.ID); err != nil {
		t.Fatal(err)
	}
	// finish closes done before it sends an end, so the returned failure
	// must leave every link's stop event unset, without a timing window.
	for _, link := range links {
		select {
		case <-link.done:
			t.Fatal("a failed delete ended a player's link")
		default:
		}
	}
	if v := w.host.show(t, tbl.ID); !connected(v, "Alice") || w.players[0].gone(tbl.ID) {
		t.Fatal("players were told of a break-up that did not happen")
	}
	rawSQL(t, w.host, "DROP TRIGGER deny_table_delete")
	if _, err := w.host.rt.Close(ctx, tbl.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the player's copy is deleted", func() bool { return w.players[0].gone(tbl.ID) })
}

func TestLocalLimitBeforeTheJoin(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := w.players[0]
	for i := range task.MaxJoinedTables {
		row := task.Table{ID: fmt.Sprintf("tbl_%032x", i), Name: "saved", HostKey: hostKeyOf(t, w.host), HostName: "Host",
			Address: w.room(t, "tbl_"+strings.Repeat("0", 32)), SelfName: "Alice"}
		if err := p.store.SaveJoinedTable(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "one more", As: "Host"})
	inv, _ := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{})
	_, err := p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"})
	if !strings.Contains(refusal(err), "Nothing was sent") {
		t.Fatalf("join over the local bound: %v", err)
	}
	players, _ := w.host.store.TablePlayers(ctx, tbl.ID)
	invs, _ := w.host.store.TableInvitations(ctx, tbl.ID)
	if len(players) != 0 || len(invs) != 1 {
		t.Fatalf("the host admitted %d, %d invitations left", len(players), len(invs))
	}
}

func TestFailedRejoinKeepsPriorMembership(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := w.players[0]
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "existing", As: "Host"})
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, p, "CREATE TRIGGER deny_table_insert BEFORE INSERT ON tables BEGIN SELECT RAISE(ABORT,'injected save failure'); END")
	_, err = p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"})
	if !strings.Contains(refusal(err), "you stay at the table") {
		t.Fatalf("failed rejoin: %v", err)
	}
	if players, _ := w.host.store.TablePlayers(ctx, tbl.ID); len(players) != 1 {
		t.Fatalf("the failed rejoin removed the membership: %d players", len(players))
	}
	if _, err := p.store.Table(ctx, tbl.ID); err != nil {
		t.Fatalf("the copy is gone: %v", err)
	}
	eventually(t, "the prior link reconnects", func() bool {
		return p.show(t, tbl.ID).Link.Connected && connected(w.host.show(t, tbl.ID), "Alice")
	})
}

func TestFailedNewJoinLeavesTheHost(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := w.players[0]
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "new", As: "Host"})
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rawSQL(t, p, "CREATE TRIGGER deny_table_insert BEFORE INSERT ON tables BEGIN SELECT RAISE(ABORT,'injected save failure'); END")
	if _, err := p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"}); !strings.Contains(refusal(err), "left the table again") {
		t.Fatalf("new join failure: %v", err)
	}
	if players, _ := w.host.store.TablePlayers(ctx, tbl.ID); len(players) != 0 {
		t.Fatalf("the new membership stays: %d", len(players))
	}
	if invs, _ := w.host.store.TableInvitations(ctx, tbl.ID); len(invs) != 0 {
		t.Fatalf("the one-time code is not spent: %d", len(invs))
	}
	if _, err := p.store.Table(ctx, tbl.ID); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("a copy stays: %v", err)
	}
}

// A rejoin whose later local writes fail on its deadline while the ledger is
// busy.
func TestFailedLocalReadAfterTheJoinKeepsTheMembership(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := w.players[0]
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "existing", As: "Host"})
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{Reusable: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"}); err != nil {
		t.Fatal(err)
	}
	held, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	// Hold the player's ledger after its read before the join and
	// before the host's welcome arrives.
	w.host.rt.firstHook = func(op string) {
		if op != opJoin {
			return
		}
		once.Do(func() {
			go func() {
				defer close(finished)
				p.store.TableMember(ctx, tbl.ID, hostKeyOf(t, p), func() time.Time {
					close(held)
					<-release
					return w.clock.now()
				})
			}()
			<-held
		})
	}
	joinCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, joinErr := p.rt.Join(joinCtx, JoinRequest{Code: inv.Code, As: "Alice"})
	close(release)
	<-finished
	if joinErr == nil || !errors.Is(joinCtx.Err(), context.DeadlineExceeded) {
		t.Fatalf("expected a local deadline: %v / %v", joinErr, joinCtx.Err())
	}
	if players, _ := w.host.store.TablePlayers(ctx, tbl.ID); len(players) != 1 {
		t.Fatalf("the membership was left: %d players; %v", len(players), joinErr)
	}
	if _, err := p.store.Table(ctx, tbl.ID); err != nil {
		t.Fatalf("the copy is gone: %v", err)
	}
}

// A failed local read before the join stops it with nothing sent.
func TestFailedLocalReadBeforeTheJoinSendsNothing(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	p := w.players[0]
	tbl, _ := w.host.rt.Create(ctx, CreateRequest{Name: "new", As: "Host"})
	inv, _ := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{})
	rawSQL(t, p, "ALTER TABLE tables RENAME TO tables_gone")
	_, err := p.rt.Join(ctx, JoinRequest{Code: inv.Code, As: "Alice"})
	if !strings.Contains(refusal(err), "nothing was sent") {
		t.Fatalf("join with an unreadable ledger: %v", err)
	}
	invs, _ := w.host.store.TableInvitations(ctx, tbl.ID)
	if players, _ := w.host.store.TablePlayers(ctx, tbl.ID); len(players) != 0 || len(invs) != 1 {
		t.Fatalf("the host admitted %d, %d invitations left", len(players), len(invs))
	}
	rawSQL(t, p, "ALTER TABLE tables_gone RENAME TO tables")
}

func TestHostAway(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	inv, err := w.host.rt.Invite(ctx, tbl.ID, InviteRequest{})
	if err != nil {
		t.Fatal(err)
	}
	w.host.stop()
	for _, p := range w.players {
		eventually(t, "the player's link says the host is away", func() bool {
			l := p.show(t, tbl.ID).Link
			return !l.Connected && strings.Contains(l.Error, "the host is away")
		})
	}
	if _, err := w.players[0].rt.Preview(ctx, inv.Code); !strings.Contains(refusal(err), "the relay refused (503): the host is away") {
		t.Fatalf("preview while the host is away: %v", err)
	}
}

func TestRoomClosesWithTheTable(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	room := w.room(t, tbl.ID)
	if _, err := w.host.rt.Close(ctx, tbl.ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range w.players {
		eventually(t, "the player's copy is deleted", func() bool { return p.gone(tbl.ID) })
	}
	eventually(t, "the room is closed", func() bool {
		_, err := w.players[0].rt.dial(ctx, room, hostKeyOf(t, w.host))
		var away *connector.RoomError
		return errors.As(err, &away) && away.Reason == "host away"
	})
	w.host.rt.mu.Lock()
	open := len(w.host.rt.rooms)
	w.host.rt.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d rooms stay open", open)
	}
	// The room's socket log names the cause, as the relay's does, and the
	// last answered ping.
	eventually(t, "the room's loss is logged", func() bool {
		return strings.Contains(w.host.log.String(), "table "+tbl.ID+": room connection lost at ") &&
			regexp.MustCompile(`: the room was closed; (last ping answered \d+s before|no ping answered)\n`).MatchString(w.host.log.String())
	})
	if !strings.Contains(w.host.log.String(), "table "+tbl.ID+": room connected at ") {
		t.Fatalf("log:\n%s", w.host.log.String())
	}
}

// restart stops a Cuejack and starts it again on its ledger.
func (q *cuejack) restart(t *testing.T) {
	q.stop()
	q.rt = New(q.rt.opts)
	q.rt.manualSweep = true
	ctx, cancel := context.WithCancel(context.Background())
	wait := q.rt.Start(ctx)
	q.stop = func() { cancel(); wait() }
}

func TestOfflinePlayerAfterAClose(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	durable := gather(t, w, 0)
	alice := w.players[0]
	w.clock.add(31 * 24 * time.Hour)
	alice.rt.sweep(ctx)
	if alice.gone(durable.ID) {
		t.Fatal("a connected link's table was forgotten")
	}
	alice.stop()
	if _, err := w.host.rt.Close(ctx, durable.ID); err != nil {
		t.Fatal(err)
	}
	roomClosed(t, w.host, durable.ID)
	alice.restart(t)
	defer alice.stop()
	eventually(t, "the player sees the host away", func() bool {
		l := alice.show(t, durable.ID).Link
		return !l.Connected && strings.Contains(l.Error, "the host is away")
	})
	w.clock.add(29 * 24 * time.Hour)
	alice.rt.sweep(ctx)
	if alice.gone(durable.ID) {
		t.Fatal("forgotten before 30 days without contact")
	}
	w.clock.add(24*time.Hour + time.Minute)
	alice.rt.sweep(ctx)
	ledgerEmpty(t, alice, durable.ID)

	// A temporary table: the known end comes first.
	temp := gatherAs(t, w, 3600, "Alice2", "Bob2")
	bob := w.players[1]
	bob.stop()
	if _, err := w.host.rt.Close(ctx, temp.ID); err != nil {
		t.Fatal(err)
	}
	roomClosed(t, w.host, temp.ID)
	bob.restart(t)
	defer bob.stop()
	bob.rt.sweep(ctx)
	if bob.gone(temp.ID) {
		t.Fatal("forgotten before the end")
	}
	w.clock.add(time.Hour)
	bob.rt.sweep(ctx)
	ledgerEmpty(t, bob, temp.ID)
}

func TestLostFinalEnd(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	w.mute.Store(true)
	if _, err := w.host.rt.Close(ctx, tbl.ID); err != nil {
		t.Fatal(err)
	}
	p := w.players[0]
	eventually(t, "the player sees the host away", func() bool {
		l := p.show(t, tbl.ID).Link
		return !l.Connected && strings.Contains(l.Error, "the host is away")
	})
	w.mute.Store(false)
	p.rt.sweep(ctx)
	if p.gone(tbl.ID) {
		t.Fatal("a relay's refusal ended the table")
	}
	w.clock.add(30*24*time.Hour + time.Minute)
	p.rt.sweep(ctx)
	ledgerEmpty(t, p, tbl.ID)
}

func TestStaleSweepAfterAReconnect(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	tbl := gather(t, w, 0)
	alice := w.players[0]
	alice.stop()
	stale, err := alice.store.Table(ctx, tbl.ID)
	if err != nil {
		t.Fatal(err)
	}
	w.clock.add(31 * 24 * time.Hour)
	// The reconnect's welcome, after the sweep read its snapshot.
	alice.restart(t)
	defer alice.stop()
	eventually(t, "the player reconnects", func() bool { return alice.show(t, tbl.ID).Link.Connected })
	alice.rt.mu.Lock()
	l := alice.rt.joined[tbl.ID]
	alice.rt.mu.Unlock()
	l.set(false, nil, nil) // the sweep's view: no link connected
	alice.rt.idle(stale, w.clock.now())
	if alice.gone(tbl.ID) {
		t.Fatal("a stale sweep forgot a table the host just welcomed")
	}
	fresh, _ := alice.store.Table(ctx, tbl.ID)
	if fresh.ContactAt == stale.ContactAt {
		t.Fatalf("no contact recorded at the welcome: %q", fresh.ContactAt)
	}
	// The snapshot of now still forgets once it is idle in turn.
	w.clock.add(31 * 24 * time.Hour)
	alice.stop()
	fresh, _ = alice.store.Table(ctx, tbl.ID)
	alice.rt.idle(fresh, w.clock.now())
	ledgerEmpty(t, alice, tbl.ID)
}

func TestBreakUpAnswersAHelloInFlight(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	read, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.host.rt.firstHook = func(op string) {
		if op == opHello {
			once.Do(func() {
				close(read)
				<-release
			})
		}
	}
	tbl := gather(t, w, 0)
	alice := w.players[0]
	c, err := alice.rt.dial(ctx, w.room(t, tbl.ID), hostKeyOf(t, w.host))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background(), relay.CloseNormal)
	if err := c.Send(ctx, encode(frame{Op: opHello, Table: tbl.ID})); err != nil {
		t.Fatal(err)
	}
	<-read
	if _, err := w.host.rt.Close(ctx, "pair"); err != nil {
		t.Fatal(err)
	}
	for _, p := range w.players {
		eventually(t, "the player's copy is deleted", func() bool { return p.gone(tbl.ID) })
	}
	close(release)
	f, err := recvFrame(ctx, c)
	if err != nil || f.Op != opRefused || f.Reason != reasonUnknownTable {
		t.Fatalf("the hello in flight: %+v %v", f, err)
	}
}

// roomClosed waits until the host closed the table's room: until then a
// player that comes back gets the refusal, not the host away.
func roomClosed(t *testing.T, q *cuejack, id string) {
	t.Helper()
	eventually(t, "the room to close", func() bool {
		q.rt.mu.Lock()
		defer q.rt.mu.Unlock()
		return q.rt.rooms[id] == nil
	})
}
