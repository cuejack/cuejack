package devrelay_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

// clock is the rooms' clock that a test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func serveRooms(t *testing.T) (string, *clock) { return serveRoomsAged(t, 0) }

// serveRoomsAged serves rooms whose sockets live age (0: MaxSocketAge).
func serveRoomsAged(t *testing.T, age time.Duration) (string, *clock) {
	c := &clock{t: time.Now()}
	srv := httptest.NewServer(&devrelay.Server{Now: c.now, SocketAge: age})
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), c
}

func roomSecret(t *testing.T) (secret, room string) {
	b := make([]byte, 32)
	rand.Read(b)
	secret = base64.RawURLEncoding.EncodeToString(b)
	return secret, devrelay.RoomOf(secret)
}

func dialHost(t *testing.T, base, room, secret string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx(t), base+"/v1/table/"+room+"/host", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
}

func dialPlayer(t *testing.T, base, room string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx(t), base+"/v1/table/"+room, nil)
}

// refusal is a refused upgrade's status, reason and Retry-After.
func refusal(c *websocket.Conn, resp *http.Response, err error) string {
	if err == nil {
		c.CloseNow()
		return "not refused"
	}
	b, _ := io.ReadAll(resp.Body)
	out := resp.Status[:3] + " " + strings.TrimSpace(string(b))
	if r := resp.Header.Get("Retry-After"); r != "" {
		out += " retry " + r
	}
	return out
}

// closeOf is the close that a socket's next read returns.
func closeOf(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	for {
		if _, _, err := c.Read(ctx(t)); err != nil {
			var ce websocket.CloseError
			if !errors.As(err, &ce) {
				t.Fatalf("no close frame: %v", err)
			}
			return strings.TrimPrefix(ce.Code.String(), "Status") + " " + ce.Reason
		}
	}
}

// The limits are the Cloudflare relay's (relay/src/protocol.ts): both
// tests read the same file.
func TestRoomLimitsMatchTheWorker(t *testing.T) {
	b, err := os.ReadFile("../testdata/room-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	delete(want, "comment")
	got := map[string]any{"maxPlayers": float64(devrelay.RoomMaxPlayers), "maxFrame": float64(65536), "hostRate": float64(devrelay.HostRate),
		"hostBurst": float64(devrelay.HostBurst), "playerRate": float64(devrelay.PlayerRate), "playerBurst": float64(devrelay.PlayerBurst),
		"maxSocketAgeSeconds": devrelay.MaxSocketAge.Seconds(), "roomsPerAddress": float64(devrelay.RoomsPerAddress),
		"opensPerMinute": float64(devrelay.OpensPerMinute)}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: devrelay %v, the shared file %v", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("devrelay has %d limits, the shared file %d", len(got), len(want))
	}
}

func TestRoomRefusals(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	other, _ := roomSecret(t)
	if got := refusal(dialPlayer(t, base, room)); got != "503 host away" {
		t.Fatal(got)
	}
	// The cases that the Worker's test refuses too.
	b, err := os.ReadFile("../testdata/room-authorizations.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Refused  []*string
		Admitted string
	}
	if err := json.Unmarshal(b, &cases); err != nil || len(cases.Refused) == 0 {
		t.Fatal(err)
	}
	fill := strings.NewReplacer("{secret}", secret, "{other}", other)
	for _, auth := range cases.Refused {
		var opts *websocket.DialOptions
		if auth != nil {
			opts = &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {fill.Replace(*auth)}}}
		}
		if got := refusal(websocket.Dial(ctx(t), base+"/v1/table/"+room+"/host", opts)); got != "401 room secret refused" {
			t.Fatalf("%v: %s", auth, got)
		}
	}
	h, _, err := websocket.Dial(ctx(t), base+"/v1/table/"+room+"/host", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {fill.Replace(cases.Admitted)}}})
	if err != nil {
		t.Fatal(err)
	}
	h.CloseNow()
	if _, resp, err := websocket.Dial(ctx(t), base+"/v1/table/"+strings.ToUpper(room), nil); status(err, resp) != 404 {
		t.Fatalf("not a room path: %v", err)
	}
	resp, err := http.Post(strings.Replace(base, "ws", "http", 1)+"/v1/table/"+room, "text/plain", nil)
	if err != nil || resp.StatusCode != 405 {
		t.Fatalf("POST: %v %v", resp, err)
	}
	resp, err = http.Get(strings.Replace(base, "ws", "http", 1) + "/v1/table/" + room)
	if err != nil || resp.StatusCode != 426 {
		t.Fatalf("no upgrade: %v %v", resp, err)
	}
}

func TestRoomForwardsAndClosesWithItsHost(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	host, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := dialPlayer(t, base, room)
	if err != nil {
		t.Fatal(err)
	}
	a.Write(ctx(t), websocket.MessageBinary, frame(1, 1, 9))
	if _, b, _ := host.Read(ctx(t)); string(b) != string(frame(1, 1, 9)) {
		t.Fatalf("host got %x", b)
	}
	host.Write(ctx(t), websocket.MessageBinary, frame(2, 1, 7))
	if _, b, _ := a.Read(ctx(t)); string(b) != string(frame(2, 1, 7)) {
		t.Fatalf("player got %x", b)
	}
	// A second host socket replaces the first; its players go with it.
	again, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	if got := closeOf(t, host); got != "PolicyViolation replaced" {
		t.Fatal(got)
	}
	if got := closeOf(t, a); got != "GoingAway host away" {
		t.Fatal(got)
	}
	b, _, err := dialPlayer(t, base, room)
	if err != nil {
		t.Fatal(err)
	}
	b.Write(ctx(t), websocket.MessageBinary, frame(1, 2))
	if _, f, _ := again.Read(ctx(t)); string(f) != string(frame(1, 2)) {
		t.Fatalf("new host got %x", f)
	}
	again.Close(websocket.StatusNormalClosure, "")
	if got := closeOf(t, b); got != "GoingAway host away" {
		t.Fatal(got)
	}
	if got := refusal(dialPlayer(t, base, room)); got != "503 host away" {
		t.Fatal(got)
	}
	host.CloseNow()
}

func TestRoomCapsPlayers(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	host, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer host.CloseNow()
	for i := 0; i < devrelay.RoomMaxPlayers; i++ {
		p, _, err := dialPlayer(t, base, room)
		if err != nil {
			t.Fatal(i, err)
		}
		defer p.CloseNow()
	}
	if got := refusal(dialPlayer(t, base, room)); got != "503 room full retry 5" {
		t.Fatal(got)
	}
}

func TestRoomFrameRate(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	host, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer host.CloseNow()
	a, _, err := dialPlayer(t, base, room)
	if err != nil {
		t.Fatal(err)
	}
	a.Write(ctx(t), websocket.MessageBinary, frame(1, 1))
	// The test's clock stands still: the burst passes, then the socket
	// closes.
	for i := 1; i <= devrelay.PlayerBurst; i++ {
		if err := a.Write(ctx(t), websocket.MessageBinary, frame(4, 1, byte(i))); err != nil {
			break
		}
	}
	if got := closeOf(t, a); got != "PolicyViolation frame rate limit" {
		t.Fatal(got)
	}
	n := 0
	for {
		_, f, err := host.Read(ctx(t))
		if err != nil || f[1] == 0x80 {
			break
		}
		n++
	}
	if n != devrelay.PlayerBurst {
		t.Fatalf("the host got %d frames, want the burst %d", n, devrelay.PlayerBurst)
	}
}

// A silent room: its host socket closes at its age with no frame or
// upgrade, and its players with it.
func TestRoomSocketAge(t *testing.T) {
	base, _ := serveRoomsAged(t, 300*time.Millisecond)
	secret, room := roomSecret(t)
	host, _, err := dialHost(t, base, room, secret)
	if err != nil {
		t.Fatal(err)
	}
	a, _, err := dialPlayer(t, base, room)
	if err != nil {
		t.Fatal(err)
	}
	a.Write(ctx(t), websocket.MessageBinary, frame(1, 1))
	host.Read(ctx(t))
	if got := closeOf(t, host); got != "NormalClosure socket age limit" {
		t.Fatal(got)
	}
	if got := closeOf(t, a); got != "GoingAway host away" {
		t.Fatal(got)
	}
	if got := refusal(dialPlayer(t, base, room)); got != "503 host away" {
		t.Fatal(got)
	}
}

func TestRoomOpensPerAddress(t *testing.T) {
	base, _ := serveRooms(t)
	secret, room := roomSecret(t)
	for i := 0; i < devrelay.OpensPerMinute; i++ {
		h, _, err := dialHost(t, base, room, secret)
		if err != nil {
			t.Fatal(i, err)
		}
		h.CloseNow()
	}
	if got := refusal(dialHost(t, base, room, secret)); got != "429 too many room opens from this address retry 60" {
		t.Fatal(got)
	}
}

func TestRoomOpenRoomsPerAddress(t *testing.T) {
	base, c := serveRoomsAged(t, 3*time.Second)
	var hosts []*websocket.Conn
	for i := 0; i < devrelay.RoomsPerAddress; i++ {
		if i == devrelay.OpensPerMinute-1 {
			c.add(time.Minute)
		}
		s, r := roomSecret(t)
		h, _, err := dialHost(t, base, r, s)
		if err != nil {
			t.Fatal(i, err)
		}
		hosts = append(hosts, h)
	}
	s, r := roomSecret(t)
	if got := refusal(dialHost(t, base, r, s)); got != "429 too many open rooms from this address retry 60" {
		t.Fatal(got)
	}
	// A host that leaves gives its room back.
	hosts[0].CloseNow()
	var next *websocket.Conn
	for deadline := time.Now().Add(hang); next == nil; time.Sleep(10 * time.Millisecond) {
		h, _, err := dialHost(t, base, r, s)
		if err == nil {
			next = h
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer next.CloseNow()
	s2, r2 := roomSecret(t)
	if got := refusal(dialHost(t, base, r2, s2)); got != "429 too many open rooms from this address retry 60" {
		t.Fatal(got)
	}
	// The silent rooms age out (their sockets close), and new rooms open.
	for _, h := range hosts[1:] {
		if got := closeOf(t, h); got != "NormalClosure socket age limit" {
			t.Fatal(got)
		}
	}
	c.add(time.Minute)
	for i := 0; i < 3; i++ {
		var h *websocket.Conn
		for deadline := time.Now().Add(hang); h == nil; time.Sleep(10 * time.Millisecond) {
			s, r := roomSecret(t)
			if c, _, err := dialHost(t, base, r, s); err == nil {
				h = c
			} else if time.Now().After(deadline) {
				t.Fatal(i, err)
			}
		}
		defer h.CloseNow()
	}
}

func TestHostRecordedBeforeItsUpgrade(t *testing.T) {
	const rounds = 30
	t.Run("room", func(t *testing.T) {
		base, c := serveRooms(t)
		for i := 0; i < rounds; i++ {
			c.add(time.Minute) // below the room opens per minute
			s, r := roomSecret(t)
			h, _, err := dialHost(t, base, r, s)
			if err != nil {
				t.Fatal(i, err)
			}
			p, resp, err := dialPlayer(t, base, r)
			if err != nil {
				t.Fatal(i, refusal(p, resp, err))
			}
			p.CloseNow()
			h.CloseNow()
		}
	})
	t.Run("ingress", func(t *testing.T) {
		base, c := serveRooms(t)
		httpBase := "http" + strings.TrimPrefix(base, "ws")
		for i := 0; i < rounds; i++ {
			c.add(time.Minute)
			s, id := roomSecret(t)
			mac, _, err := dialIngress(t, base, id, s)
			if err != nil {
				t.Fatal(i, err)
			}
			mac.SetReadLimit(relay.MaxFrame)
			req, _ := http.NewRequestWithContext(ctx(t), http.MethodGet, httpBase+"/o/"+id+"/mcp", nil)
			done := make(chan string, 1)
			go func() {
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					done <- err.Error()
					return
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				done <- resp.Status + " " + string(body)
			}()
			got := make(chan error, 1)
			go func() { _, _, err := mac.Read(ctx(t)); got <- err }()
			select {
			case err := <-got:
				if err != nil {
					t.Fatal(i, err)
				}
			case answer := <-done:
				t.Fatal(i, "answered before the Mac got it:", answer)
			}
			mac.CloseNow()
		}
	})
}

// A host's upgrade is refused (here an unsupported WebSocket version).
func TestRefusedUpgradeKeepsTheHost(t *testing.T) {
	for _, kind := range []string{"room", "ingress"} {
		t.Run(kind, func(t *testing.T) {
			var path string
			var host *websocket.Conn
			var err error
			base, _ := serveRooms(t)
			secret, id := roomSecret(t)
			if kind == "room" {
				path = "/v1/table/" + id + "/host"
				host, _, err = dialHost(t, base, id, secret)
			} else {
				path = "/v1/ingress/" + id
				host, _, err = dialIngress(t, base, id, secret)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer host.CloseNow()
			host.CloseRead(ctx(t))
			ping := func() error {
				c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				return host.Ping(c)
			}
			if err := ping(); err != nil {
				t.Fatal("the host before:", err)
			}
			req, _ := http.NewRequestWithContext(ctx(t), http.MethodGet, "http"+strings.TrimPrefix(base, "ws")+path, nil)
			req.Header = http.Header{"Authorization": {"Bearer " + secret}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"},
				"Sec-Websocket-Version": {"12"}, "Sec-Websocket-Key": {"dGhlIHNhbXBsZSBub25jZQ=="}}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("refused upgrade: status %d", resp.StatusCode)
			}
			if err := ping(); err != nil {
				t.Fatalf("a refused upgrade ended the host: %v", err)
			}
		})
	}
}
