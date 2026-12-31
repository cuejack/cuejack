package federation

import (
	"context"
	"errors"
	"github.com/cuejack/cuejack/internal/relay/route"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLatencyWindowKeepsNewest(t *testing.T) {
	var l Latency
	if r := l.Read().Relay; r.Calls != 0 || r.P50 != 0 || r.P95 != 0 {
		t.Fatalf("empty record = %+v", r)
	}
	for i := 1; i <= 100; i++ {
		l.Observe(route.KindRelay, time.Duration(i)*time.Millisecond)
	}
	r := l.Read().Relay
	// The window holds 37..100 ms: rank 32 is 68 ms, rank 61 is 97 ms.
	if r.Calls != LatencyWindow || r.Last != 100*time.Millisecond || r.P50 != 68*time.Millisecond || r.P95 != 97*time.Millisecond {
		t.Fatalf("record = %+v", r)
	}
	var one Latency
	one.Observe(route.KindRelay, 5*time.Millisecond)
	if r := one.Read().Relay; r.Calls != 1 || r.P50 != 5*time.Millisecond || r.P95 != 5*time.Millisecond {
		t.Fatalf("one call = %+v", r)
	}
}

// latencyServer serves mux over HTTP/2 on carriers that dial opens
// after wait, and measures with lat through a federation Client.
func latencyServer(t *testing.T, mux *http.ServeMux, wait time.Duration, lat *Latency) *Client {
	t.Helper()
	l := &oneConn{c: make(chan net.Conn, 4), done: make(chan struct{})}
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	// A server of this build: its answers name this wire version.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(HeaderAPI, API)
		mux.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, Protocols: &protos}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	tr := NewTransport(func(context.Context) (net.Conn, error) {
		time.Sleep(wait)
		p, h, _ := channel(t)
		l.c <- NewCarrier(h)
		return NewCarrier(p), nil
	})
	t.Cleanup(tr.CloseIdleConnections)
	return NewClient(lat.Measure(tr), "b", "a")
}

func TestLatencyMeasuresCallsNotDialsOrPolls(t *testing.T) {
	mux := http.NewServeMux()
	for _, path := range []string{HealthPath, StatusPath} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(50 * time.Millisecond)
			w.Write([]byte("{}"))
		})
	}
	var lat Latency
	c := latencyServer(t, mux, 400*time.Millisecond, &lat)
	ctx := context.Background()
	call := func(path string) {
		t.Helper()
		var out map[string]any
		if err := c.Call(ctx, http.MethodGet, path, "", "", nil, &out); err != nil {
			t.Fatal(err)
		}
	}
	call(HealthPath) // dials
	call(StatusPath)
	call(HealthPath)
	r := lat.Read().Relay
	if r.Calls != 2 {
		t.Fatalf("calls = %d, want 2 (the status poll is not measured)", r.Calls)
	}
	if r.P95 < 50*time.Millisecond || r.P95 >= 400*time.Millisecond {
		t.Fatalf("p95 = %v: want the call's time without the dial", r.P95)
	}
}

func TestLatencyAdmitsAt200(t *testing.T) {
	mux := http.NewServeMux()
	for path, status := range map[string]int{"/s401": 401, "/s409": 409, "/s500": 500} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"error":{"code":"x","message":"no"}}`))
		})
	}
	mux.HandleFunc("/reset", func(w http.ResponseWriter, r *http.Request) { panic(http.ErrAbortHandler) })
	mux.HandleFunc("/cut", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"a":`))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	mux.HandleFunc(AgentPath, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`"` + strings.Repeat("x", MaxAgentAnswer) + `"`))
	})
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"runtime":`)) })
	mux.HandleFunc("/good", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	var mu sync.Mutex
	owner, health := "", ""
	mux.HandleFunc(OwnerPath, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Write([]byte(owner))
	})
	mux.HandleFunc(HealthPath, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Write([]byte(health))
	})
	var lat Latency
	c := latencyServer(t, mux, 0, &lat)
	ctx := context.Background()
	calls := func(want int, what string) {
		t.Helper()
		if r := lat.Read().Relay; r.Calls != want {
			t.Fatalf("%s: calls = %d, want %d", what, r.Calls, want)
		}
	}
	for _, path := range []string{"/s401", "/s409", "/s500", "/reset"} {
		var out map[string]any
		if err := c.Call(ctx, http.MethodGet, path, "", "", nil, &out); err == nil {
			t.Fatalf("%s: no error", path)
		}
		calls(0, path)
	}
	var out map[string]any
	if err := c.Call(ctx, http.MethodGet, "/cut", "", "", nil, &out); err == nil {
		t.Fatal("/cut: no error")
	}
	calls(1, "a 200 whose body failed")
	if _, err := c.Agent(ctx, "", "h"); err == nil {
		t.Fatal("over-bound answer: no error")
	}
	calls(2, "a 200 over its bound")
	if err := c.Call(ctx, http.MethodGet, "/broken", "", "", nil, &out); err == nil {
		t.Fatal("/broken: no error")
	}
	calls(3, "a 200 that does not decode")
	for i, doc := range []string{`{"revision":1} {"revision":2}`, `{"revision":0}`} {
		mu.Lock()
		owner = doc
		mu.Unlock()
		if _, err := c.Owner(ctx, "", 0); !errors.Is(err, ErrOwnerInvalid) {
			t.Fatalf("owner %s: %v", doc, err)
		}
		calls(4+i, "owner "+doc)
	}
	mu.Lock()
	health = `{"machineId":"wrong"}`
	mu.Unlock()
	if _, err := c.Health(ctx); err == nil {
		t.Fatal("another machine's health: no error")
	}
	calls(6, "another machine's health")
	if err := c.Call(ctx, http.MethodGet, "/good", "", "", nil, &out); err != nil {
		t.Fatal(err)
	}
	calls(7, "a valid call")
}

func TestLatencyEndDuringOpen(t *testing.T) {
	var lat Latency
	ended := make(chan error, 4)
	var old *Carrier
	dial := lat.Dial(func(context.Context) (net.Conn, error) {
		p, h, _ := channel(t)
		c := NewCarrier(p)
		// The peer closes and the carrier's reader ends before Dial
		// returns, so before the open is published.
		h.Close(context.Background(), 0)
		<-c.readDone
		old = c
		return c, nil
	}, func(err error) { ended <- err })
	if _, err := dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the end was not told")
	}
	if r := lat.Read(); r.Connects != 1 || r.Ended.IsZero() {
		t.Fatalf("an end during the open was lost: %+v", r)
	}
	failing := lat.Dial(func(context.Context) (net.Conn, error) { return nil, errors.New("refused") }, nil)
	if _, err := failing(context.Background()); err == nil || lat.Read().Connects != 1 {
		t.Fatalf("a failed dial: %v %+v", err, lat.Read())
	}
	// A newer channel opens; the older one's end, told again late, does
	// not mark it.
	var live *Carrier
	next := lat.Dial(func(context.Context) (net.Conn, error) {
		p, h, _ := channel(t)
		live = NewCarrier(p)
		t.Cleanup(func() { live.Close(); h.Close(context.Background(), 0) })
		return live, nil
	}, nil)
	if _, err := next(context.Background()); err != nil {
		t.Fatal(err)
	}
	old.OnEnd(func(error) { lat.Ended(1, time.Now()); ended <- nil })
	<-ended
	if r := lat.Read(); r.Connects != 2 || !r.Ended.IsZero() {
		t.Fatalf("an older end marked the new channel: %+v", r)
	}
}

func TestLatencyConnectAndEnd(t *testing.T) {
	var l Latency
	t0 := time.Now()
	n := l.Connected(t0, route.KindRelay, "")
	if r := l.Read(); n != 1 || r.Connects != 1 || !r.Connected.Equal(t0) || !r.Ended.IsZero() {
		t.Fatalf("open: %+v", r)
	}
	l.Ended(n, t0.Add(time.Second))
	if r := l.Read(); !r.Ended.Equal(t0.Add(time.Second)) {
		t.Fatalf("ended: %+v", r)
	}
	n2 := l.Connected(t0.Add(2*time.Second), route.KindRelay, "")
	if r := l.Read(); n2 != 2 || r.Connects != 2 || !r.Ended.IsZero() {
		t.Fatalf("open again: %+v", r)
	}
	l.Ended(n, t0.Add(3*time.Second))
	if r := l.Read(); !r.Ended.IsZero() {
		t.Fatalf("an older channel's end marked the new one: %+v", r)
	}
}
