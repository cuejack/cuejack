package rc_test

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
)

// Until an upgrade succeeds, /v1/channel is an ordinary request: a refused
// upgrade whose body never comes still gets its answer within the listener's
// read deadline, and it holds one count of the path's budget.
func TestChannelFailedUpgrade(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	srv := httptest.NewUnstartedServer(r.server)
	// The head has its own long bound, so a request written late is still
	// read; the body that never comes meets the 100 ms read deadline,
	// which also holds once the head took longer.
	srv.Config.ReadHeaderTimeout = 10 * time.Second
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 100*time.Millisecond, time.Second
	srv.Start()
	defer srv.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nContent-Length: 10\r\n\r\n", rc.ChannelPath, tailnetHost)
	// A failure stop only: without the listener's deadline no answer
	// ever comes.
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer within the listener's deadline: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	// Every count of the budget held: an upgrade is the ninth.
	rc.HoldBudget(r.server, rc.ChannelPath, rc.ChannelBudget)
	if code := upgrade(t, r.url, "", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("ninth = %d", code)
	}
}

// pipeEnd is one end of an in-memory transport; a gated end holds its
// first send after arm until open. A lingering end returns from its first
// send after linger only, once the frame was delivered (a writer
// descheduled after its send).
type pipeEnd struct {
	in, out   chan []byte
	ended     chan struct{}
	once      *sync.Once
	armed     atomic.Bool
	held      chan struct{}
	open      chan struct{}
	lingering atomic.Bool
	linger    time.Duration
}

func pipe() (mac, device *pipeEnd) {
	a, b, ended, once := make(chan []byte, 64), make(chan []byte, 64), make(chan struct{}), &sync.Once{}
	mac = &pipeEnd{in: a, out: b, ended: ended, once: once, held: make(chan struct{}), open: make(chan struct{})}
	return mac, &pipeEnd{in: b, out: a, ended: ended, once: once}
}

func (p *pipeEnd) Send(ctx context.Context, f []byte) error {
	if p.armed.CompareAndSwap(true, false) {
		close(p.held)
		select {
		case <-p.open:
		case <-p.ended:
			return relay.ErrClosed
		}
	}
	select {
	case p.out <- append([]byte(nil), f...):
		if p.lingering.CompareAndSwap(true, false) {
			time.Sleep(p.linger)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ended:
		return relay.ErrClosed
	}
}

func (p *pipeEnd) Recv(ctx context.Context) ([]byte, error) {
	select {
	case f := <-p.in:
		return f, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ended:
		return nil, relay.ErrClosed
	}
}

func (p *pipeEnd) Close() error { p.once.Do(func() { close(p.ended) }); return nil }

// While the writer is held in a send (a pong), a sub's event is queued; a
// newer sub, or an unsub, read before the writer takes it means it is never
// sent. Only the new sub's answer, which names its sub, comes.
func TestChannelReplacedSubBlockedSend(t *testing.T) {
	t.Parallel()
	for _, unsub := range []bool{false, true} {
		t.Run(fmt.Sprintf("unsub=%v", unsub), func(t *testing.T) {
			r := newRig(t)
			priv := genKey(t)
			r.pairKey("phone", priv)
			key := hex.EncodeToString(priv.PublicKey().Bytes())
			mac, dev := pipe()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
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
			<-mac.held // the writer is in the pong's send
			wait := func(gen uint64, queued int) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for {
					g, q := rc.ChannelStream(r.server, key, relay.StreamStatus)
					if g == gen && q == queued {
						return
					}
					if time.Now().After(deadline) {
						t.Fatalf("stream = %d %d, want %d %d", g, q, gen, queued)
					}
					time.Sleep(time.Millisecond)
				}
			}
			p.send(relay.Sub{Stream: relay.StreamStatus})
			wait(1, 1)
			// A sub or an unsub drops the event the writer has not taken.
			if unsub {
				p.send(relay.Unsub{Stream: relay.StreamStatus})
				wait(2, 0)
			} else {
				r.work("changed")
				p.send(relay.Sub{Stream: relay.StreamStatus})
				wait(2, 1)
			}
			close(mac.open)
			if _, ok := p.recv(5 * time.Second).(relay.Pong); !ok {
				t.Fatal("no pong")
			}
			if !unsub {
				if e := p.event(relay.StreamStatus); !e.Answer || e.Sub != 2 || e.Seq != 1 {
					t.Fatalf("event = %+v", e)
				}
			}
			p.quiet(500 * time.Millisecond)
		})
	}
}
