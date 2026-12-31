package rc_test

import (
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
)

// A device switches subs while the writer is held in one send (a slow
// link). Before, each waiting event counted against the 4 places until
// the writer took it, and the fourth sub closed the channel. Here no
// cancelled worker exits before the end, which a device that switches
// subs faster than they are scheduled also gets.
func TestChannelSubsBehindBlockedSend(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	exits := make(chan struct{})
	rc.SetWorkerDone(r.server, func() { <-exits })
	priv := genKey(t)
	r.pairKey("phone", priv)
	key := hex.EncodeToString(priv.PublicKey().Bytes())
	mac, dev := pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer close(exits)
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
	p := newPeer(t, conn)
	p.send(relay.Ping{N: 1})
	<-mac.held     // the writer is in the pong's send
	const subs = 8 // twice the places
	for k := uint64(1); k <= subs; k++ {
		p.send(relay.Sub{Stream: relay.StreamStatus})
		deadline := time.Now().Add(5 * time.Second)
		for {
			g, w := rc.ChannelStream(r.server, key, relay.StreamStatus)
			if g == k && w == 1 {
				break // sub k's answer waits for the writer
			}
			if time.Now().After(deadline) {
				t.Fatalf("sub %d: stream = %d %d (0 0: the channel ended)", k, g, w)
			}
			time.Sleep(time.Millisecond)
		}
	}
	close(mac.open)
	if _, ok := p.recv(5 * time.Second).(relay.Pong); !ok {
		t.Fatal("no pong")
	}
	if e := p.event(relay.StreamStatus); !e.Answer || e.Sub != subs || e.Seq != 1 {
		t.Fatalf("event = %+v", e)
	}
	p.quiet(300 * time.Millisecond)
}

// The negative control: workers still count until they exit. With
// four workers held in reads that do not end, a fifth sub closes with 2.
func TestChannelSubsWorkersBound(t *testing.T) {
	t.Parallel()
	b := blocking{entered: make(chan struct{}, 8), release: make(chan struct{})}
	defer close(b.release)
	mac := newMacKey(t)
	srv := httptest.NewUnstartedServer(nil)
	server := rc.New(plugins, b, srv.Listener.Addr().(*net.TCPAddr).Port, nil)
	server.SetMacKey(mac)
	srv.Config.Handler = server
	srv.Start()
	t.Cleanup(srv.Close)
	conn, err := direct(srv.URL, "", genKey(t), mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	for range 4 {
		p.send(relay.Sub{Stream: relay.StreamStatus})
		<-b.entered
	}
	p.send(relay.Sub{Stream: relay.StreamStatus})
	p.closed(relay.CloseLimit)
}
