package rc_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
)

var _ relay.Handler = (*rc.Server)(nil)

// loop is a full relay path in temporary state: the synthetic device,
// the local relay, the Mac's room and the rig's RC handler.
type loop struct {
	r    *rig
	room string // the phones' room URL
	mac  *relay.MacKey
}

func newLoop(t *testing.T) *loop { return newLoopWith(t, rigOptions{}) }

// newLoopWith is newLoop over a rig with o; the connector uses the rig's
// Mac key, so both routes reach one Mac.
func newLoopWith(t *testing.T, o rigOptions) *loop { return newLoopWithTamper(t, o, nil) }

func newLoopWithTamper(t *testing.T, o rigOptions, tamper func(bool, []byte) [][]byte) *loop {
	r := newRigWith(t, o)
	key := r.mac
	srv := httptest.NewServer(&devrelay.Server{Tamper: tamper})
	t.Cleanup(srv.Close)
	base := "ws://" + strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	up := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		connector.KeepRoom(ctx, connector.Host{Name: "phones", URL: func(context.Context) (string, error) { return base, nil },
			Key: func() (*relay.MacKey, error) { return key, nil }, Label: service.PhoneRoomLabel,
			Room: connector.Room{MaxChannels: 48, Handler: r.server},
			State: func(open bool, _ error) {
				if open {
					once.Do(func() { close(up) })
				}
			}})
	}()
	t.Cleanup(func() { cancel(); <-done })
	<-up
	return &loop{r: r, room: connector.RoomURL(base, connector.RoomID(connector.RoomSecret(key, service.PhoneRoomLabel))), mac: key}
}

// open runs a handshake through the relay.
func (l *loop) open(priv *ecdh.PrivateKey) (*relay.Conn, error) {
	l.r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return connector.DialRoom(ctx, connector.Player{URL: l.room, HostKey: l.mac.Public(), Key: priv})
}

func genKey(t *testing.T) *ecdh.PrivateKey {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRelayRegisteredDevice(t *testing.T) {
	t.Parallel()
	l := newLoop(t)
	old := genKey(t)
	l.r.pairKey("phone", old)
	conn, err := l.open(old)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	next := genKey(t)
	var reg service.RelayKeyRegistration
	if body := p.expect("register", "relay.key", `{"key":"`+hexKey(next)+`"}`, 200); json.Unmarshal([]byte(body), &reg) != nil || reg.State != "pending" {
		t.Fatalf("register = %s", body)
	}
	if _, err := l.open(next); !isReject(err, relay.RejectUnknownKey) {
		t.Fatalf("unconfirmed key: %v", err)
	}
	if _, err := l.r.svc.ConfirmRelayKey(context.Background(), service.Owner, service.ConfirmRelayKeyRequest{ID: reg.RequestID, Key: hexKey(next)}); err != nil {
		t.Fatal(err)
	}
	conn, err = l.open(next)
	if err != nil {
		t.Fatal(err)
	}
	newPeer(t, conn).expect("status", "status.read", ``, 200)
}

func isReject(err error, code relay.RejectCode) bool {
	var r *relay.RejectError
	return errors.As(err, &r) && r.Code == code
}

// Connector transport closure cancels the handler too. The log must retain
// the Noise/sequence failure through that cancellation, not label it shutdown.
func TestRelayChannelDiagnosticLayers(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"noise_auth", "sequence"} {
		t.Run(cause, func(t *testing.T) {
			var armed atomic.Bool
			l := newLoopWithTamper(t, rigOptions{}, func(toMac bool, b []byte) [][]byte {
				if toMac && armed.Load() {
					b = bytes.Clone(b)
					if cause == "noise_auth" {
						b[len(b)-1] ^= 1
					} else {
						b[25]++
					}
				}
				return [][]byte{b}
			})
			var log lockedLog
			l.r.server.SetLog(&log)
			key := genKey(t)
			l.r.pairKey("synthetic", key)
			conn, err := l.open(key)
			if err != nil {
				t.Fatal(err)
			}
			p := newPeer(t, conn)
			p.call("status.read", "")
			armed.Store(true)
			b, _ := (relay.Ping{N: 1}).Encode()
			conn.Send(context.Background(), b)
			deadline := time.Now().Add(5 * time.Second)
			for !strings.Contains(log.String(), "channel ended") && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if out := log.String(); !strings.Contains(out, "cause="+cause) {
				t.Fatalf("lost sticky failure after connector cancellation: %s", out)
			}
		})
	}
}
