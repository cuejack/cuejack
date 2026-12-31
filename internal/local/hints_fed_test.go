package local_test

import (
	"context"
	"net"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// B's resolver is a fake and A cannot resolve the name; the hints here lead
// nowhere, so the candidate fails like any direct one, the relay serves, and
// the race line names the hint. (The test's cut of the relay also drops b's
// room for a moment, so that race may have no winner.)
func TestDialHintsEndToEnd(t *testing.T) {
	t.Parallel()
	const name = "hint.test"
	relaySrv := httptest.NewServer(&devrelay.Server{})
	t.Cleanup(relaySrv.Close)
	proxy := newCutProxy(t, relaySrv.Listener.Addr().String())
	url := "ws://" + proxy.l.Addr().String()
	b := startDirectWith(t, directConfig{relay: url, hosts: []string{name + ":8443"}, set: func(o *local.Options) {
		o.HintLookup = func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != name {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::ffff:100.64.0.9"), netip.MustParseAddr("fd7a::9")}, nil
		}
	}})
	testenv.Eventually(t, "b's hints in its health", 30*time.Second, func() bool {
		h, err := b.svc.FederationHealth(context.Background())
		return err == nil && slices.Equal(h.Hints["wss://"+name+":8443"], []string{"100.64.0.9", "fd7a::9"})
	})

	var mu sync.Mutex
	var dialed []string
	tr := federation.DirectTransport()
	tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		if strings.HasPrefix(addr, name+":") {
			return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}}
		}
		return nil, &net.OpError{Op: "dial", Net: network, Err: &net.AddrError{Err: "refused in the test", Addr: addr}}
	}
	var log syncBuffer
	a := startDirectWith(t, directConfig{relay: url, set: func(o *local.Options) {
		o.FederationDirect = federation.DirectClient(tr)
		o.Log = &log
	}})
	pairTo(t, a, b, "b")
	// The first race reads b's health, so it knows no address; a cut of
	// the relay's sockets makes the next race, which has the hints.
	want := "direct " + name + ":8443 (hint fd7a::9) failed"
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log of A:\n%s", log.String())
		}
	})
	testenv.Eventually(t, "a race that dialed the hints", 60*time.Second, func() bool {
		if slices.ContainsFunc(log.raceLines("b"), func(l string) bool { return strings.Contains(l, want) }) {
			return true
		}
		if m := channelOf(t, a, "b"); m.Calls > 0 && !m.Connected.IsZero() && m.Ended.IsZero() {
			proxy.cut()
			time.Sleep(300 * time.Millisecond)
		}
		return false
	})
	// The failed candidate cools down and the relay serves.
	testenv.Eventually(t, "the relay serves", 60*time.Second, func() bool {
		lines := log.raceLines("b")
		i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, want) })
		return slices.ContainsFunc(lines[i:], func(l string) bool { return strings.HasPrefix(l, "winner relay") })
	})
	mu.Lock()
	defer mu.Unlock()
	if i := slices.Index(dialed, name+":8443"); i < 0 || !slices.Equal(dialed[i:i+3], []string{name + ":8443", "100.64.0.9:8443", "[fd7a::9]:8443"}) {
		t.Fatalf("dialed %v", dialed)
	}
}
