package rc_test

import (
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
)

// pairingPipe serves one channel of a fresh key over an in-memory pipe
// whose first Mac send (the pair reply, as nothing comes before it) is
// held until mac.open closes, or fails when the pipe closes.
func pairingPipe(t *testing.T, r *rig) (*peer, *pipeEnd) {
	t.Helper()
	priv := genKey(t)
	mac, dev := pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		c, err := relay.Accept(ctx, mac, relay.MacConfig{Key: r.mac,
			Authorize: func(k *ecdh.PublicKey) error { return r.server.AuthorizeRelayKey(ctx, k.Bytes()) }})
		if err == nil {
			mac.armed.Store(true)
			r.server.ServeChannel(ctx, c)
		}
	}()
	conn, err := relay.Dial(ctx, dev, relay.ClientConfig{Key: priv, MacKey: r.mac.Public()})
	if err != nil {
		t.Fatal(err)
	}
	return newPeer(t, conn), mac
}

// logLines gives each line the Mac's channel log writes.
type logLines chan string

func (l logLines) Write(p []byte) (int, error) { l <- string(p); return len(p), nil }

// The reader runs a pairing channel's pair call itself and reads nothing else
// until its reply is decided. A sub or a call sent while the reply's send is
// held is read only once the 200 is sent whole: the channel is then the
// device's, so it is served on the same channel. If that send fails, the Mac
// ends the channel with close 0 by its own decision, and the message after
// pair is never read.
func TestChannelPairReplyBeforeDevice(t *testing.T) {
	t.Parallel()
	for _, next := range []string{"sub", "call"} {
		for _, sent := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/sent=%v", next, sent), func(t *testing.T) {
				r := newRig(t)
				lines := make(logLines, 8)
				r.server.SetLog(lines)
				code := r.enroll("phone")
				p, mac := pairingPipe(t, r)
				id := p.callID("pair", `{"code":"`+code+`","name":"phone"}`)
				<-mac.held // the writer is in the pair reply's send
				var follow uint64
				if next == "sub" {
					p.send(relay.Sub{Stream: relay.StreamStatus})
				} else {
					follow = p.callID("status.read", `{}`)
				}
				if !sent {
					mac.Close() // the held send fails
					for line := range lines {
						if !strings.Contains(line, "channel ended") {
							continue
						}
						if !strings.Contains(line, "cause=local_close code=0;") {
							t.Fatalf("end = %q, want the Mac's close 0", line)
						}
						break
					}
					// The channel's reader has returned: the frame after pair
					// is still in the pipe, unread.
					if n := len(mac.in); n != 1 {
						t.Fatalf("unread frames = %d, want the one after pair", n)
					}
					return
				}
				close(mac.open)
				if rep, ok := p.recv(5 * time.Second).(relay.Reply); !ok || rep.ID != id || rep.Status != 200 {
					t.Fatalf("pair reply = %+v", rep)
				}
				if next == "sub" {
					if e := p.event(relay.StreamStatus); !e.Answer || e.Status != 200 {
						t.Fatalf("event = %+v", e)
					}
				} else if rep, ok := p.recv(5 * time.Second).(relay.Reply); !ok || rep.ID != follow || rep.Status != 200 {
					t.Fatalf("status.read = %+v", rep)
				}
			})
		}
	}
}

// The writer returns from the pair reply's send only well after the device got
// the whole 200, and the device sends its next call at once: the call is
// served, not closed with 3, since the reader decides the reply before it
// reads on.
func TestChannelPairFollowUp(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	code := r.enroll("phone")
	priv := genKey(t)
	mac, dev := pipe()
	mac.linger = 300 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		c, err := relay.Accept(ctx, mac, relay.MacConfig{Key: r.mac,
			Authorize: func(k *ecdh.PublicKey) error { return r.server.AuthorizeRelayKey(ctx, k.Bytes()) }})
		if err == nil {
			mac.lingering.Store(true)
			r.server.ServeChannel(ctx, c)
		}
	}()
	conn, err := relay.Dial(ctx, dev, relay.ClientConfig{Key: priv, MacKey: r.mac.Public()})
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.expect("pair", "pair", `{"code":"`+code+`"}`, 200)
	p.expect("next", "status.read", ``, 200)
}

// slowPair commits the pairing, then returns only after the call's
// deadline: the reply the device gets is 504.
type slowPair struct{ rc.Owner }

func (o slowPair) Pair(ctx context.Context, in service.PairRequest) (service.Device, error) {
	d, err := o.Owner.Pair(context.WithoutCancel(ctx), in)
	<-ctx.Done()
	return d, err
}

// The decision follows the reply actually sent. A pairing that committed but
// whose reply became 504 at the call's deadline ends the channel (no device's
// call is served on it); the device and its key stay committed, so a new
// channel of the key is the device's: with no code live, the handshake admits
// only a device's key, and its ping is answered. A call would race the rig's
// short deadline.
func TestChannelPairEffectiveReply(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { return slowPair{o} }, call: 300 * time.Millisecond})
	code := r.enroll("phone")
	priv := genKey(t)
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	id := p.callID("pair", `{"code":"`+code+`","name":"phone"}`)
	if rep, ok := p.recv(5 * time.Second).(relay.Reply); !ok || rep.ID != id || rep.Status != 504 {
		t.Fatalf("pair reply = %+v, want 504", rep)
	}
	p.closed(relay.CloseNormal)
	if r.devices() != 1 {
		t.Fatalf("devices = %d, want the committed one", r.devices())
	}
	again, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	ap := newPeer(t, again)
	ap.send(relay.Ping{N: 1})
	if pong, ok := ap.recv(5 * time.Second).(relay.Pong); !ok || pong.N != 1 {
		t.Fatalf("the device's pong = %+v", pong)
	}
}

// pairingOnRelay opens a channel of a fresh key through the relay loop
// and sends its pair call, which g holds in Pair.
func pairingOnRelay(t *testing.T, l *loop, g *gatedPair) *peer {
	t.Helper()
	code := l.r.enroll("")
	release := make(chan struct{})
	g.hold.Store(&release)
	t.Cleanup(func() { g.hold.Store(nil); close(release) })
	conn, err := l.open(genKey(t))
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.callID("pair", `{"code":"`+code+`"}`)
	<-g.entered
	return p
}

// The relay socket's demux never waits on one channel: while channel A's
// reader runs its pair call inline and A's device sends more frames, a paired
// device B on the same Mac socket still gets its pong.
func TestRelayPairIsolation(t *testing.T) {
	t.Parallel()
	g := &gatedPair{entered: make(chan struct{}, 1)}
	l := newLoopWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g }})
	privB := genKey(t)
	l.r.pairKey("b", privB)
	connB, err := l.open(privB)
	if err != nil {
		t.Fatal(err)
	}
	b := newPeer(t, connB)
	a := pairingOnRelay(t, l, g)
	for n := uint64(1); n <= 3; n++ {
		a.send(relay.Ping{N: n})
	}
	b.send(relay.Ping{N: 9})
	if pong, ok := b.recv(3 * time.Second).(relay.Pong); !ok || pong.N != 9 {
		t.Fatalf("device B's pong = %+v, held by device A's pairing", pong)
	}
}

// A channel whose device sends more than it reads, past the frame or the byte
// bound, is ended by the Mac with close 2; another device on the same socket
// goes on.
func TestRelayFloodingChannelEnded(t *testing.T) {
	t.Parallel()
	big := []byte(`{"x":"` + strings.Repeat("a", 60<<10) + `"}`)
	// The Mac may close the channel before the flood ends: a send after
	// that fails, and the flood stops.
	send := func(p *peer, m encoder) bool {
		b, err := m.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return p.conn.Send(context.Background(), b) == nil
	}
	for name, flood := range map[string]func(*peer){
		"frames": func(p *peer) {
			for n := uint64(1); n <= 40 && send(p, relay.Ping{N: n}); n++ {
			}
		},
		"bytes": func(p *peer) {
			for id := uint64(2); id <= 11 && send(p, relay.Call{ID: id, Op: "status.read", Args: big}); id++ {
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := &gatedPair{entered: make(chan struct{}, 1)}
			l := newLoopWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { g.Owner = o; return g }})
			lines := make(logLines, 16)
			l.r.server.SetLog(lines)
			privB := genKey(t)
			l.r.pairKey("b", privB)
			connB, err := l.open(privB)
			if err != nil {
				t.Fatal(err)
			}
			b := newPeer(t, connB)
			a := pairingOnRelay(t, l, g)
			flood(a)
			// The Mac ends the flooding channel itself with close 2; the
			// first channel to end is A's, as B's stays open.
			for line := range lines {
				if !strings.Contains(line, "channel ended") {
					continue
				}
				if !strings.Contains(line, "cause=inbound_overload code=2;") {
					t.Fatalf("end = %q, want the Mac's close 2", line)
				}
				break
			}
			// The device gets nothing before its end: the close 2, or the
			// error of a flood frame that met the socket the Mac closed.
			select {
			case v, ok := <-a.in:
				if ok {
					t.Fatalf("got %T %+v before the end", v, v)
				}
				var ce *relay.CloseError
				if err := <-a.end; errors.As(err, &ce) && ce.Code != relay.CloseLimit {
					t.Fatalf("end = %v, want close 2", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the device's channel did not end")
			}
			b.expect("device B goes on", "status.read", ``, 200)
		})
	}
}
