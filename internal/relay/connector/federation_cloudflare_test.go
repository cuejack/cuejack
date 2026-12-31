package connector_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

// rooms gives an HTTP server one carrier per channel of a room.
type rooms struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func (r *rooms) Accept() (net.Conn, error) {
	select {
	case c := <-r.conns:
		return c, nil
	case <-r.done:
		return nil, net.ErrClosed
	}
}
func (r *rooms) Close() error   { r.once.Do(func() { close(r.done) }); return nil }
func (r *rooms) Addr() net.Addr { return &net.UnixAddr{Name: "room", Net: "unix"} }

func (r *rooms) AuthorizeRelay(context.Context, []byte) (func(), error) { return nil, nil }

func (r *rooms) ServeChannel(life context.Context, conn *relay.Conn) {
	c := federation.NewCarrier(conn)
	defer c.Close()
	select {
	case r.conns <- c:
	case <-life.Done():
		return
	}
	select {
	case <-c.Done():
	case <-life.Done():
	}
}

// A federation channel through the Cloudflare relay run by `wrangler
// dev`: the room kept by KeepRoom, HTTP/2 over the carrier on one player
// socket that pings, a 512 KiB answer while three long polls wait, all on
// one channel.
func TestCloudflareWorkerFederation(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	key, err := relay.LoadOrCreateMacKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := connector.StartWrangler(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	r := &rooms{conns: make(chan net.Conn), done: make(chan struct{})}
	up := make(chan struct{})
	var once sync.Once
	kept := make(chan struct{})
	go func() {
		defer close(kept)
		connector.KeepRoom(ctx, connector.Host{URL: func(context.Context) (string, error) { return base, nil },
			Key: func() (*relay.MacKey, error) { return key, nil }, Label: federation.RoomLabel,
			Room:  connector.Room{Protocol: federation.Protocol, MaxChannels: 48, Handler: r},
			State: func(connected bool, _ error) { once.Do(func() { close(up) }) }})
	}()
	defer func() { cancel(); <-kept }()
	<-up
	big := bytes.Repeat([]byte("0123456789abcdef"), 512<<10/16)
	mux := http.NewServeMux()
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) { w.Write(big) })
	mux.HandleFunc("/wait", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
		w.Write([]byte("ok"))
	})
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: mux, Protocols: &protos}
	go srv.Serve(r)
	defer srv.Close()

	own, err := ecdh.X25519().GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dialer := &federation.Dialer{Room: federation.Room{URL: connector.RoomURL(base, federation.RoomID(key)), HostKey: key.Public(), Key: own},
		Addresses: &federation.Addresses{}}
	var dials atomic.Int32
	tr := federation.NewTransport(func(ctx context.Context) (net.Conn, error) {
		dials.Add(1)
		return dialer.Dial(ctx)
	})
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr}
	get := func(path string) ([]byte, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://federation"+path, nil)
		res, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		return io.ReadAll(res.Body)
	}
	if _, err := get("/wait"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := get("/wait")
			errs <- err
		}()
	}
	b, err := get("/big")
	if err != nil || !bytes.Equal(b, big) {
		t.Fatalf("512 KiB answer: %d bytes, %v", len(b), err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d dials", n)
	}
}
