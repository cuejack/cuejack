package connector_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

func TestPlayerWriteTimeoutIsDeadline(t *testing.T) {
	got := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		got <- ws // it reads nothing
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer (<-got).CloseNow()
	s := connector.KeepAlivePlayer(ws, 200*time.Millisecond)
	defer s.Close()
	read := make(chan error, 1)
	go func() {
		_, err := s.Recv(context.Background())
		read <- err
	}()
	var werr error
	for werr == nil && ctx.Err() == nil {
		werr = s.Send(ctx, make([]byte, relay.MaxFrame))
	}
	rerr := <-read
	for _, err := range []error{werr, rerr} {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error %v is no deadline", err)
		}
		if d := federation.Diagnose(err); d.Kind != "deadline" {
			t.Fatalf("diagnosis = %s", d)
		}
	}
}

// heldPlayer holds the reader after the socket returned its error and
// before relay.Conn records it, so a Send can race into that gap.
type heldPlayer struct {
	*connector.PlayerSocket
	returned, resume chan struct{}
}

func (p *heldPlayer) Recv(ctx context.Context) ([]byte, error) {
	b, err := p.PlayerSocket.Recv(ctx)
	if err != nil {
		close(p.returned)
		<-p.resume
	}
	return b, err
}

// The reader sees close 1008 "host away" and is held before the channel
// records it; a Send then fails first.
func TestPlayerRelayCloseBothDirections(t *testing.T) {
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fire, ready := make(chan struct{}), make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			ready <- err
			return
		}
		defer ws.CloseNow()
		_, err = relay.Accept(ctx, connector.NewPlayerSocket(ws), relay.MacConfig{Key: key, Authorize: func(*ecdh.PublicKey) error { return nil }})
		ready <- err
		if err != nil {
			return
		}
		<-fire
		ws.Close(websocket.StatusPolicyViolation, "host away")
	}))
	defer srv.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &heldPlayer{PlayerSocket: connector.KeepAlivePlayer(ws, time.Second), returned: make(chan struct{}), resume: make(chan struct{})}
	defer p.Close()
	device, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c, err := relay.Dial(ctx, p, relay.ClientConfig{Key: device, MacKey: key.Public()})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := c.Recv(ctx)
		read <- err
	}()
	close(fire)
	select {
	case <-p.returned:
	case <-ctx.Done():
		t.Fatal("the reader did not see the close")
	}
	werr := c.Send(ctx, []byte{1})
	close(p.resume)
	rerr := <-read
	for _, err := range []error{werr, rerr} {
		if d := federation.Diagnose(err); d.Kind != "relay close" || d.Code != 1008 || d.Reason != "host away" {
			t.Fatalf("diagnosis = %s (writer %v, reader %v)", d, werr, rerr)
		}
	}
}
