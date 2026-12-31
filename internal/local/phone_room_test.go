package local_test

// The phones' room over a real daemon with rc's handler, no owner web
// listener and no setting: what a fresh Mac has.
import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func localRelay(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(srv.Close)
	return "ws://" + srv.Listener.Addr().String()
}

// freshMac starts a daemon in a new state directory at the default relay
// relayURL, and gives the directory and the owner's client. With hosts it runs
// the owner web listener with them.
func freshMac(t *testing.T, relayURL string, hosts ...string) (string, *local.Client) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cj-phone-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	opts := local.Options{DefaultRelay: relayURL,
		OwnerWeb: func(s *service.Service, port int, hosts []string, key *relay.MacKey) http.Handler {
			srv := rc.New(plugins, rc.OwnerService(s), port, hosts)
			srv.SetMacKey(key)
			s.SetDeviceChannels(srv)
			return srv
		}}
	if len(hosts) > 0 {
		opts.OwnerWebAddr = "127.0.0.1:0"
		st, err := task.Open(filepath.Join(dir, "tasks.db"))
		if err != nil {
			t.Fatal(err)
		}
		cur, err := st.Settings(context.Background())
		if err == nil {
			_, err = st.UpdateSettings(context.Background(), task.SettingsPatch{Revision: &cur.Revision, OwnerWebHosts: &hosts})
		}
		if err = errors.Join(err, st.Close()); err != nil {
			t.Fatal(err)
		}
	}
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return local.ServeWithOptions(ctx, dir, ready, opts) })
	t.Cleanup(func() { stop() })
	c := local.NewClient(dir, service.Owner)
	t.Cleanup(c.Close)
	return dir, c
}

// phone is a device that reads a pairing text and speaks the native channel
// through the room.
type phone struct {
	t    *testing.T
	key  *ecdh.PrivateKey
	text service.Pairing
	conn *relay.Conn
	id   uint64
}

func enroll(t *testing.T, c *local.Client) service.Pairing {
	t.Helper()
	en, err := c.EnrollDevice(context.Background(), service.EnrollRequest{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(en.Pairing, service.PairingPrefix))
	var p service.Pairing
	if err != nil || json.Unmarshal(b, &p) != nil {
		t.Fatalf("pairing text %q", en.Pairing)
	}
	return p
}

func (p *phone) dial() error {
	p.t.Helper()
	raw, err := hex.DecodeString(p.text.MacKey)
	if err != nil {
		p.t.Fatal(err)
	}
	mac, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		p.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.id = 0
	p.conn, err = connector.DialRoom(ctx, connector.Player{URL: connector.RoomURL(p.text.RelayURL, p.text.Room), HostKey: mac, Key: p.key})
	return err
}

// call sends one call and gives its status and body.
func (p *phone) call(op, args string) (int, string) {
	p.t.Helper()
	p.id++
	b, err := relay.Call{ID: p.id, Op: op, Args: []byte(args)}.Encode()
	if err != nil {
		p.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.conn.Send(ctx, b); err != nil {
		p.t.Fatal(op, err)
	}
	msg, err := p.conn.Recv(ctx)
	if err != nil {
		p.t.Fatal(op, err)
	}
	v, _ := relay.DecodeChannelFromMac(msg)
	r, ok := v.(relay.Reply)
	if !ok || r.ID != p.id {
		p.t.Fatalf("%s: %+v", op, v)
	}
	return r.Status, string(r.Body)
}

// ended waits for the channel's end.
func (p *phone) ended() error {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, err := p.conn.Recv(ctx); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				p.t.Fatal("the channel lives")
			}
			return err
		}
	}
}

func pairPhone(t *testing.T, c *local.Client) *phone {
	t.Helper()
	p := &phone{t: t, key: newX25519(t), text: enroll(t, c)}
	if err := p.dial(); err != nil {
		t.Fatal(err)
	}
	if status, body := p.call("pair", `{"code":"`+p.text.Code+`","name":"phone"}`); status != 200 {
		t.Fatalf("pair: %d %s", status, body)
	}
	return p
}

// refusal is the relay's answer to a player of the room: "503 host away".
func refusal(err error) string {
	var re *connector.RoomError
	if !errors.As(err, &re) {
		return "none"
	}
	return http.StatusText(re.Status) + ": " + re.Reason
}

const (
	hostAway = "Service Unavailable: host away"
	roomFull = "Service Unavailable: room full"
)

// A fresh Mac pairs a phone through the relay alone, with no setting and no
// restart. The room lives while the phone is paired: a new channel of the
// phone replaces its old one, and the revocation of the last phone ends its
// channel with close 3 and closes the room.
func TestPhoneRoomOfAFreshMac(t *testing.T) {
	t.Parallel()
	base := localRelay(t)
	dir, c := freshMac(t, base)
	if _, err := os.Stat(filepath.Join(dir, relay.MacKeyDir)); !os.IsNotExist(err) {
		t.Fatalf("a Mac key before its first use: %v", err)
	}
	p := pairPhone(t, c)
	if p.text.Direct != "" || p.text.RelayURL != base || len(p.text.Room) != 64 {
		t.Fatalf("pairing text %+v", p.text)
	}
	if status, body := p.call("status.read", ``); status != 200 || !strings.Contains(body, `"device":"phone"`) {
		t.Fatalf("status: %d %s", status, body)
	}
	old := *p
	if err := p.dial(); err != nil {
		t.Fatal(err)
	}
	if status, _ := p.call("status.read", ``); status != 200 {
		t.Fatalf("the second channel: %d", status)
	}
	old.ended()

	list, err := c.Devices(context.Background())
	if err != nil || len(list.Devices) != 1 {
		t.Fatalf("devices %+v %v", list, err)
	}
	if _, err := c.RevokeDevice(context.Background(), list.Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	var ce *relay.CloseError
	if err := p.ended(); !errors.As(err, &ce) || ce.Code != relay.CloseRevoked {
		t.Fatalf("the revoked phone's live channel: %v", err)
	}
	testenv.Eventually(t, "the room closes", 10*time.Second, func() bool { return refusal(p.dial()) == hostAway })

	// The same phone pairs again with a new code: the same room.
	room := p.text.Room
	if p.text = enroll(t, c); p.text.Room != room {
		t.Fatalf("another room %q", p.text.Room)
	}
	if err := p.dial(); err != nil {
		t.Fatal(err)
	}
	if status, body := p.call("pair", `{"code":"`+p.text.Code+`","name":"phone"}`); status != 200 {
		t.Fatalf("the revoked phone pairs again: %d %s", status, body)
	}
}

// A revoked phone is refused at its next dial while another phone keeps the
// room open.
func TestRevokedPhoneRefusedInTheRoom(t *testing.T) {
	t.Parallel()
	_, c := freshMac(t, localRelay(t))
	a, b := pairPhone(t, c), pairPhone(t, c)
	list, err := c.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list.Devices {
		if d.RelayKey == hex.EncodeToString(a.key.PublicKey().Bytes()) {
			if _, err := c.RevokeDevice(context.Background(), d.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.ended()
	var rej *relay.RejectError
	if err := a.dial(); !errors.As(err, &rej) || rej.Code != relay.RejectUnknownKey {
		t.Fatalf("the revoked phone's next dial: %v", err)
	}
	if status, _ := b.call("status.read", ``); status != 200 {
		t.Fatalf("the other phone: %d", status)
	}
}

// The relay is away: a host that a phone can reach gives a code with it alone,
// and a loopback host, which is the phone itself there, gives none.
func TestEnrollByADirectAddress(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		hosts []string
		want  string
	}{
		"a host":             {[]string{"mac.tail.ts.net"}, "https://mac.tail.ts.net/"},
		"after a loopback":   {[]string{"localhost:7421", "mac.tail.ts.net:8443", "other.ts.net"}, "https://mac.tail.ts.net:8443/"},
		"localhost":          {[]string{"localhost"}, ""},
		"loopback addresses": {[]string{"127.0.0.1", "127.8.9.10:7421"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, mac := freshMac(t, "ws://127.0.0.1:1", c.hosts...)
			if c.want == "" {
				if _, err := mac.EnrollDevice(context.Background(), service.EnrollRequest{}); service.CodeOf(err) != service.Unavailable {
					t.Fatalf("a code with no route: %v", err)
				}
				return
			}
			if p := enroll(t, mac); p.Direct != c.want || p.RelayURL != "" || p.MacKey == "" {
				t.Fatalf("the text names %+v", p)
			}
		})
	}
}

// The relay does not answer: no code. It answers later: the next try dials
// at once and gives a code. A change of the relay setting moves the room,
// with no restart.
func TestEnrollNeedsTheRelay(t *testing.T) {
	t.Parallel()
	_, c := freshMac(t, "ws://127.0.0.1:1")
	start := time.Now()
	for range 2 {
		_, err := c.EnrollDevice(context.Background(), service.EnrollRequest{})
		if service.CodeOf(err) != service.Unavailable || !strings.Contains(err.Error(), "The relay 127.0.0.1:1 does not answer. No code was made.") {
			t.Fatalf("no relay: %v", err)
		}
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("two refusals took %s", d)
	}
	move := func(to string) {
		t.Helper()
		st, err := c.Settings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &st.Revision, RelayURL: &to}); err != nil {
			t.Fatal(err)
		}
	}
	first, second := localRelay(t), localRelay(t)
	move(first)
	p := pairPhone(t, c)
	if p.text.RelayURL != first {
		t.Fatalf("the text names %s", p.text.RelayURL)
	}
	move(second)
	p.ended()
	p.text.RelayURL = second
	testenv.Eventually(t, "the room at the new relay", 10*time.Second, func() bool { return p.dial() == nil })
	if _, body := p.call("relay.room", ``); !strings.Contains(body, second) {
		t.Fatalf("the answer names %s", body)
	}
}

// A stranger who knows the room holds all of its 48 sockets: a phone with a
// live channel goes on, and one that dials gets "room full" until a socket
// ends. A stranger's hello ends its socket at once, so only silent sockets
// hold a place. Federation's room is the same one with another handler.
func TestStrangersFillTheRoom(t *testing.T) {
	t.Parallel()
	_, c := freshMac(t, localRelay(t))
	live, away := pairPhone(t, c), pairPhone(t, c)
	away.conn.Close(context.Background(), relay.CloseNormal)
	url := connector.RoomURL(live.text.RelayURL, live.text.Room)

	stranger := &phone{t: t, key: newX25519(t), text: live.text}
	for range 2 * 48 {
		var rej *relay.RejectError
		if err := stranger.dial(); !errors.As(err, &rej) || rej.Code != relay.RejectUnknownKey {
			t.Fatalf("a stranger's hello: %v", err)
		}
	}

	var silent []*websocket.Conn
	defer func() {
		for _, ws := range silent {
			ws.CloseNow()
		}
	}()
	hold := func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, url, nil)
		if err == nil {
			silent = append(silent, ws)
		}
		return err == nil
	}
	testenv.Eventually(t, "the strangers hold every place", 10*time.Second, func() bool {
		for hold() {
		}
		return len(silent) == 47 // and the live phone's
	})
	if got := refusal(away.dial()); got != roomFull {
		t.Fatalf("a phone that dials into a full room: %s", got)
	}
	if status, _ := live.call("status.read", ``); status != 200 {
		t.Fatalf("the live phone in a full room: %d", status)
	}
	silent[0].CloseNow()
	testenv.Eventually(t, "the phone after a socket ended", 10*time.Second, func() bool { return away.dial() == nil })
	if status, _ := away.call("status.read", ``); status != 200 {
		t.Fatalf("the phone after the flood: %d", status)
	}
}

// A machine code is there only when its room is open: one dial at once finds
// the host, and without a relay there is no code and no invitation.
func TestInviteNeedsTheRelay(t *testing.T) {
	t.Parallel()
	dir, c := freshMac(t, "ws://127.0.0.1:1")
	ctx := context.Background()
	start := time.Now()
	_, err := c.InviteMachine(ctx, service.InviteRequest{Name: "mini"})
	if service.CodeOf(err) != service.Unavailable || !strings.Contains(err.Error(), "The relay 127.0.0.1:1 does not answer. No code was made.") {
		t.Fatalf("no relay: %v", err)
	}
	if d := time.Since(start); d > 9*time.Second {
		t.Fatalf("the refusal took %s", d)
	}
	key, err := relay.LoadMacKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	url := localRelay(t)
	if _, err := c.UpdateSettings(ctx, service.SettingsPatch{Revision: &st.Revision, RelayURL: &url}); err != nil {
		t.Fatal(err)
	}
	inv, err := c.InviteMachine(ctx, service.InviteRequest{Name: "mini"})
	if err != nil {
		t.Fatalf("the refused invitation left its name, or the relay's room did not open: %v", err)
	}
	code, err := federation.ParseCode(inv.Code)
	if err != nil || code.Relay != url || inv.Relay != url {
		t.Fatalf("code %+v, %v", code, err)
	}
	conn, err := connector.DialRoom(ctx, connector.Player{URL: code.RoomURL(), HostKey: key.Public(), Key: newX25519(t), Protocol: federation.Protocol})
	if err != nil {
		t.Fatalf("the code's room was not open yet: %v", err)
	}
	conn.Close(ctx, relay.CloseNormal)
}
