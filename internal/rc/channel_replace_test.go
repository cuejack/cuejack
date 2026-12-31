package rc_test

import (
	"context"
	"crypto/ecdh"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

// ready opens a channel of a device through the relay and reads the status.
func (l *loop) ready(k *ecdh.PrivateKey) *peer {
	l.r.t.Helper()
	conn, err := l.open(k)
	if err != nil {
		l.r.t.Fatal(err)
	}
	p := newPeer(l.r.t, conn)
	p.expect("ready", "status.read", "", 200)
	return p
}

// A device that dials again through the relay ends its old channel with the
// normal close: the phone reads a handover, not a broken connection.
func TestRelayChannelReplaced(t *testing.T) {
	t.Parallel()
	l := newLoop(t)
	k, other := genKey(t), genKey(t)
	l.r.pairKey("phone", k)
	l.r.pairKey("other", other)
	old, beside := l.ready(k), l.ready(other)
	fresh := l.ready(k)
	old.closed(relay.CloseNormal)
	fresh.expect("the new channel", "status.read", "", 200)
	beside.expect("another device", "status.read", "", 200)
}

// A hello whose handshake never finishes (a replayed client hello: the relay
// cannot send the confirmation) replaces nothing.
func TestRelayReplacedAfterHandshakeOnly(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	hold := false
	var held *[relay.ChannelIDSize]byte
	l := newLoopWithTamper(t, rigOptions{}, func(toMac bool, frame []byte) [][]byte {
		kind, id, ok := relay.Header(frame)
		mu.Lock()
		defer mu.Unlock()
		if hold && held == nil && toMac && ok && kind == relay.KindClientHello {
			held = &id
		}
		if toMac && ok && held != nil && id == *held && kind != relay.KindClientHello && kind != relay.KindEnd {
			return nil
		}
		return [][]byte{frame}
	})
	k := genKey(t)
	l.r.pairKey("phone", k)
	live := l.ready(k)
	mu.Lock()
	hold = true
	mu.Unlock()
	// The device side finishes: it does not wait for the Mac to read its
	// confirmation.
	if conn, err := l.open(k); err == nil {
		defer conn.Close(context.Background(), relay.CloseNormal)
	}
	mu.Lock()
	seen := held != nil
	mu.Unlock()
	if !seen {
		t.Fatal("no hello seen")
	}
	live.quiet(200 * time.Millisecond)
	live.expect("the live channel", "status.read", "", 200)
}

// The owner revokes a device while its own channel pairs again and the ledger
// has not decided: the channel acts for no device then, so it stays and is the
// new device's.
func TestRevokedDuringThePairCall(t *testing.T) {
	t.Parallel()
	g := &gatedPair{entered: make(chan struct{}, 1)}
	l := newLoopWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g }})
	r, k := l.r, genKey(t)
	r.pairKey("old", k)
	r.svc.SetDeviceChannels(r.server)
	id, code := r.deviceID("old"), r.enroll("new")
	p := l.ready(k)
	release := make(chan struct{})
	g.hold.Store(&release)
	p.callID("pair", `{"code":"`+code+`","name":"new"}`)
	<-g.entered
	_, err := r.svc.RevokeDevice(context.Background(), service.Owner, id)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := p.recv(3 * time.Second).(relay.Reply); !ok || v.Status != 200 {
		t.Fatalf("pair: %+v", v)
	}
	p.expect("the new device", "status.read", "", 200)
}

// lateEnd holds the end of a revoked device's channel after the revocation is
// in the ledger.
type lateEnd struct {
	*rc.Server
	started, resume chan struct{}
}

func (d lateEnd) EndDevice(id string) {
	close(d.started)
	<-d.resume
	d.Server.EndDevice(id)
}

// The owner revokes a device while its phone pairs again with a new code, on a
// new channel or on the live one: the late end of the revoked device does not
// end the channel of the new device.
func TestRevokedKeyPairsAgain(t *testing.T) {
	t.Parallel()
	for name, live := range map[string]bool{"a new channel": false, "the live channel": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLoop(t)
			r, k := l.r, genKey(t)
			r.pairKey("old", k)
			id, code := r.deviceID("old"), r.enroll("new")
			var p *peer
			if live {
				p = l.ready(k)
			}
			d := lateEnd{r.server, make(chan struct{}), make(chan struct{})}
			r.svc.SetDeviceChannels(d)
			revoked := make(chan error, 1)
			go func() {
				_, err := r.svc.RevokeDevice(context.Background(), service.Owner, id)
				revoked <- err
			}()
			<-d.started
			if !live {
				conn, err := l.open(k)
				if err != nil {
					t.Fatal(err)
				}
				p = newPeer(t, conn)
			}
			p.expect("pair again", "pair", `{"code":"`+code+`","name":"new"}`, 200)
			close(d.resume)
			if err := <-revoked; err != nil {
				t.Fatal(err)
			}
			p.expect("the new device", "status.read", "", 200)
			// The new device's own revocation ends the same channel.
			r.svc.SetDeviceChannels(r.server)
			if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, r.deviceID("new")); err != nil {
				t.Fatal(err)
			}
			p.closed(relay.CloseRevoked)
		})
	}
}
