package federation

import (
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

func TestDiagnoseKeepsTypedFields(t *testing.T) {
	const canary = "SYNTHETIC_BODY_CANARY"
	wrap := func(err error) error { return &url.Error{Op: "Post", URL: "http://federation/" + canary, Err: err} }
	for _, c := range []struct {
		err  error
		want string
	}{
		{wrap(&StatusError{Status: 500, Refusal: Refusal{Code: "unavailable", Message: canary}}), "status code=500 class=unavailable"},
		{wrap(&StatusError{Status: 502, Refusal: Refusal{Code: canary, Message: canary}}), "status code=502 class=other"},
		// A code that looks like a token but no Cuejack refusal uses is
		// the peer's own: never copied.
		{wrap(&StatusError{Status: 500, Refusal: Refusal{Code: "private_sentinel", Message: canary}}), "status code=500 class=other"},
		{wrap(&StatusError{Status: 401, Refusal: Refusal{Code: "unauthenticated"}}), "status code=401 class=unauthenticated"},
		{wrap(&connector.RoomError{Code: 1008, Reason: "frame rate limit"}), `relay close code=1008 reason="frame rate limit"`},
		{wrap(&connector.RoomError{Code: 1011, Reason: "frame rate limit"}), `relay close code=1011 reason="frame rate limit"`},
		{&connector.RoomError{Status: 503, Reason: "host away"}, `relay refusal code=503 reason="host away"`},
		{&connector.RoomError{Status: 500, Reason: "Bearer " + canary}, `relay refusal code=500 reason="other"`},
		{fmt.Errorf("read: %w", &relay.CloseError{Code: relay.CloseNormal}), "peer close code=0"},
		{wrap(context.DeadlineExceeded), "deadline"},
		// How a socket under a channel ended.
		{fmt.Errorf("read: %w", &connector.EndError{Cause: canary, Kind: connector.EndSilence, Quiet: 25*time.Second + 300*time.Millisecond}),
			"socket end class=silence after=25s"},
		{&connector.EndError{Cause: canary, Kind: connector.EndWriteBound}, "deadline class=write-bound"},
		{&connector.EndError{Cause: canary, Kind: connector.EndWakeProbe}, "socket end class=wake-probe"},
		{&connector.EndError{Cause: canary, Kind: connector.EndRouteMoved}, "socket end class=route-moved"},
		{fmt.Errorf("read: %w", websocket.CloseError{Code: websocket.StatusGoingAway, Reason: canary}), "socket close code=1001"},
		{&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, "reset"},
		{fmt.Errorf("failed to read frame header: %w", io.EOF), "eof"},
		{wrap(net.ErrClosed), "closed"},
		{wrap(errors.New(canary)), "other class=*errors.errorString"},
	} {
		if got := Diagnose(c.err).String(); got != c.want {
			t.Errorf("%v:\n got %s\nwant %s", c.err, got, c.want)
		}
		if strings.Contains(Diagnose(c.err).String(), canary) {
			t.Errorf("%v: the diagnosis holds the error's text", c.err)
		}
	}
}

// relayWire is a relay.Transport over the test relay's WebSocket.
type relayWire struct{ ws *websocket.Conn }

func (w relayWire) Send(ctx context.Context, p []byte) error {
	return w.ws.Write(ctx, websocket.MessageBinary, p)
}
func (w relayWire) Recv(ctx context.Context) ([]byte, error) { _, p, e := w.ws.Read(ctx); return p, e }
func (w relayWire) Close() error                             { return w.ws.CloseNow() }

// endedChannel dials a Room whose relay is a WebSocket server that runs
// the host side itself: the carrier, the host's channel, the relay's
// socket and what Carrier.OnEnd hears.
func endedChannel(t *testing.T) (*Carrier, *relay.Conn, *websocket.Conn, chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	mac, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	accepted, sockets := make(chan *relay.Conn, 1), make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.SetReadLimit(relay.MaxFrame)
		sockets <- ws
		c, err := relay.Accept(ctx, relayWire{ws}, relay.MacConfig{Key: mac, Protocol: Protocol, Authorize: func(*ecdh.PublicKey) error { return nil }})
		if err != nil {
			return
		}
		accepted <- c
		for {
			if _, err := c.Recv(ctx); err != nil {
				return
			}
		}
	}))
	ended := make(chan error, 8)
	c, err := Room{URL: "ws" + strings.TrimPrefix(srv.URL, "http"), HostKey: mac.Public(), Key: own}.dial(ctx, nil)
	if err != nil {
		cancel()
		srv.Close()
		t.Fatal(err)
	}
	c.OnEnd(func(e error) { ended <- e })
	ws := <-sockets
	var host *relay.Conn
	select {
	case host = <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	t.Cleanup(func() { cancel(); ws.CloseNow(); c.Close(); srv.Close() })
	return c, host, ws, ended
}

func noEnd(t *testing.T, ended chan error) {
	t.Helper()
	select {
	case e := <-ended:
		t.Fatalf("an end was heard: %v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestRoomEndedNotForOwnClose(t *testing.T) {
	c, _, _, ended := endedChannel(t)
	c.Close()
	<-c.readDone
	if e := c.cause(); e != nil {
		t.Fatalf("own close: %v", e)
	}
	noEnd(t, ended)
}

// The transport closes the carrier right after the read failed.
func TestRoomEndedPeerCauseSurvivesClose(t *testing.T) {
	c, h, _, ended := endedChannel(t)
	// Its error is not the claim: the device ends the socket as soon as it
	// has the close, and the host's reader can hear that end before Close
	// returns. The cause below proves that the close arrived.
	h.Close(context.Background(), relay.CloseRevoked)
	<-c.readDone
	c.Close()
	var ce *relay.CloseError
	if !errors.As(c.cause(), &ce) || ce.Code != relay.CloseRevoked {
		t.Fatalf("saved cause: %v", c.cause())
	}
	select {
	case e := <-ended:
		if d := Diagnose(e); d.Kind != "peer close" || d.Code != int(relay.CloseRevoked) {
			t.Fatalf("heard %v (%s)", e, d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no end heard")
	}
	c.Close()
	noEnd(t, ended)
}

// 1008 and 1011 with the same reason.
func TestRoomEndedKeepsRelayCloseCode(t *testing.T) {
	for _, code := range []websocket.StatusCode{websocket.StatusPolicyViolation, websocket.StatusInternalError} {
		t.Run(strconv.Itoa(int(code)), func(t *testing.T) {
			_, _, ws, ended := endedChannel(t)
			if err := ws.Close(code, "same reason"); err != nil {
				t.Fatal(err)
			}
			select {
			case e := <-ended:
				want := fmt.Sprintf(`relay close code=%d reason="other"`, code)
				if got := Diagnose(e).String(); got != want {
					t.Fatalf("got %s, want %s", got, want)
				}
				if e.Error() != "the relay closed the connection: same reason" {
					t.Fatalf("text: %v", e)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("no end heard")
			}
		})
	}
}
