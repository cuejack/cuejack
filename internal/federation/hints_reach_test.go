package federation

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The exposure that a hint adds, accepted (decision "A machine tells its
// peers the IPs of its direct names", with its correction). A paired peer can
// name a third party's TLS name that this Mac cannot resolve and hint that
// party's IP: this Mac then completes TLS for the name (the certificate check
// holds) and sends the party one upgrade request without a credential. The
// three controls show that nothing else causes it: the name alone does not
// resolve, the IP alone fails the certificate check (no IP SAN), and a name
// the peer controls mapped to the same IP fails the check too. Noise would
// still stop the party from acting as the paired machine. Every socket is
// loopback: the documentation IP is mapped to the test server.
func TestHintReachesNamedVirtualHost(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	const name = "private-vhost.invalid"
	p := newPinnedListener(t, m, name)
	target := "192.0.2.9:" + p.port()
	tr := DirectTransport()
	tr.TLSClientConfig = &tls.Config{RootCAs: p.pool}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == target {
			return (&net.Dialer{}).DialContext(ctx, network, p.srv.Listener.Addr().String())
		}
		return nil, &net.DNSError{Name: addr, Err: "no such host", IsNotFound: true}
	}
	d := &Dialer{Client: DirectClient(tr)}
	for _, u := range []string{"wss://" + name + ":" + p.port(), "wss://" + target, "wss://attacker-alias.invalid:" + p.port()} {
		a, err := ParseAddress(u)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(u, "attacker-alias") {
			a.Hints = []netip.Addr{netip.MustParseAddr("192.0.2.9")}
		}
		c, err := d.connect(a, &hintUse{})(context.Background())
		if c != nil {
			c.Close()
		}
		if err == nil {
			t.Fatalf("negative control unexpectedly reached HTTP: %s", u)
		}
		t.Logf("control %s: %v", u, err)
	}
	_, before := p.seen()
	if len(before) != 0 {
		t.Fatalf("controls sent HTTP: %v", before)
	}
	a := &Addresses{}
	u := "wss://" + name + ":" + p.port()
	a.Learn([]string{u}, map[string][]string{u: {"192.0.2.9"}})
	c, err := d.connect(a.Candidates(nil)[0], &hintUse{})(context.Background())
	if c != nil {
		c.Close()
	}
	_, after := p.seen()
	// The upgrade reached the named host; the test listener is not B, so
	// the step after the upgrade does not matter here.
	if len(after) != 1 || after[0] != name+":"+p.port() {
		t.Fatalf("the hinted name: err=%v, HTTP Hosts=%v; want one request with Host %s:%s", err, after, name, p.port())
	}
}

// A fake-ip answer: a synthetic loopback DNS server answers the name with an
// address that refuses TCP, as a TUN proxy with fake-ip DNS does for a name
// it cannot reach. The dial by that address gives no TCP connection, so the
// hint runs and reaches the named TLS server. No real resolver is asked.
func TestHintAfterFakeIPConnectFailure(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	const name = "fake-ip.invalid"
	p := newPinnedListener(t, m, name)
	closed, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(closed.Addr().String())
	closed.Close()
	dns, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, 2048)
		for {
			n, a, e := dns.ReadFrom(b)
			if e != nil {
				return
			}
			if n < 17 {
				continue
			}
			qend := 12
			for qend < n && b[qend] != 0 {
				qend += int(b[qend]) + 1
			}
			qend++
			if qend+4 > n {
				continue
			}
			qtype := binary.BigEndian.Uint16(b[qend : qend+2])
			r := append([]byte(nil), b[:qend+4]...)
			r[2] = 0x81
			r[3] = 0x80
			r[6] = 0
			r[7] = 0
			r[8] = 0
			r[9] = 0
			r[10] = 0
			r[11] = 0
			if qtype == 1 {
				r[7] = 1
				r = append(r, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			}
			queries.Add(1)
			dns.WriteTo(r, a)
		}
	}()
	defer func() { dns.Close(); <-done }()
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", dns.LocalAddr().String())
	}}
	var mu sync.Mutex
	var calls []string
	tr := DirectTransport()
	tr.TLSClientConfig = &tls.Config{RootCAs: p.pool}
	target := "192.0.2.9:" + port
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		calls = append(calls, addr)
		mu.Unlock()
		if addr == target {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", p.srv.Listener.Addr().String())
		}
		c, e := (&net.Dialer{Resolver: resolver}).DialContext(ctx, "tcp4", addr)
		var de *net.DNSError
		t.Logf("name dial returned %T; DNS error=%v: %v", e, errors.As(e, &de), e)
		return c, e
	}
	d := &Dialer{Client: DirectClient(tr)}
	a := &Addresses{}
	u := "wss://" + name + ":" + port
	a.Learn([]string{u}, map[string][]string{u: {"192.0.2.9"}})
	candidate := a.Candidates(nil)[0]
	// Control: that same target and name can complete the TLS upgrade.
	pin := candidate
	pin.Dial = netip.MustParseAddr("192.0.2.9")
	c, err := d.connect(pin, &hintUse{})(context.Background())
	if err != nil {
		t.Fatalf("pin control: %v", err)
	}
	c.Close()
	mu.Lock()
	calls = nil
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	began := time.Now()
	c, err = d.connect(candidate, &hintUse{})(ctx)
	if c != nil {
		c.Close()
	}
	mu.Lock()
	got := slices.Clone(calls)
	mu.Unlock()
	t.Logf("queries=%d, elapsed=%s, calls=%v, error=%v", queries.Load(), time.Since(began), got, err)
	if err != nil || !slices.Equal(got, []string{name + ":" + port, target}) {
		t.Fatalf("the hint after a fake-ip answer: calls %v, err %v", got, err)
	}
}
