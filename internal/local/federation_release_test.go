package local

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/testenv"
)

// heldWriter holds the first Write after it returns: the handler is
// descheduled after the body went out, before it returns.
type heldWriter struct {
	http.ResponseWriter
	hold func()
}

func (w heldWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.hold()
	return n, err
}

// With 63 other slots held and the handler held just after it wrote a large
// answer, the client decodes it and its next call is served, not refused with
// 503. Control: with 64 slots held by work, a call is 503.
func TestFederationSlotFreeBeforeAnswer(t *testing.T) {
	pairParallel(t)
	a, b := newFedDaemon(t), newFedDaemon(t)
	profile, err := (host.Profile{Name: "large", Purpose: strings.Repeat("x", 64<<10), Adapter: host.AdapterCommand{Command: []string{"/bin/false"}}}).Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	b.opts.Config = host.Config{Profiles: []host.Profile{profile}}
	a.start()
	b.start()
	m := pairMachines(t, a, b)
	fingerprint := federation.Fingerprint(pairingKey(t, a, m).Public())
	health, err := b.svc.Load().FederationHealth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h := newFederationHandler(b.svc.Load()).(*fedHandler)
	for range 63 {
		h.slots <- struct{}{}
	}
	gate, entered := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	hold := false
	var holdMu sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), peerKey{}, fingerprint))
		holdMu.Lock()
		first := !hold
		hold = true
		holdMu.Unlock()
		if first {
			w = heldWriter{ResponseWriter: w, hold: func() { once.Do(func() { close(entered); <-gate }) }}
		}
		h.ServeHTTP(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := federationServer(context.Background(), handler, nil)
	go srv.Serve(ln)
	defer srv.Close()
	tr := federation.NewTransport(func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	})
	defer tr.CloseIdleConnections()
	client := federation.NewClient(tr, m.MachineID, a.list().Identity.MachineID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	call := func() error {
		var out federation.Providers
		return client.Call(ctx, http.MethodGet, federation.ProvidersPath, health.RuntimeID, "", nil, &out)
	}
	if err := call(); err != nil {
		t.Fatalf("first call: %v", err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the handler was not held")
	}
	if err := call(); err != nil {
		t.Fatalf("the call after a decoded answer: %v", err)
	}
	release()
	// The bound holds: 64 slots held by work refuse the next call.
	testenv.Eventually(t, "the released slot", 10*time.Second, func() bool { return len(h.slots) == 63 })
	h.slots <- struct{}{}
	var refusal *federation.StatusError
	if err := call(); !errors.As(err, &refusal) || refusal.Status != http.StatusServiceUnavailable {
		t.Fatalf("65th call = %v", err)
	}
}
