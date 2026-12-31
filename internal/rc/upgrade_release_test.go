package rc_test

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
)

type heldAfterWrite struct {
	http.ResponseWriter
	hold func()
}

func (w heldAfterWrite) Write(p []byte) (int, error) {
	n, e := w.ResponseWriter.Write(p)
	w.hold()
	return n, e
}
func (w heldAfterWrite) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// coder/websocket puts request header values into its refusal, so the
// 426 body can be 8 KiB and reach the client while the handler still
// runs. With 7 other counts held and the handler held just after its
// write, the client reads the whole refusal and its next request is
// served, not 503. Controls: the counts go back to the 7 held, a later
// request is served, and 8 held counts refuse with 503.
func TestChannelRefusalFreesCount(t *testing.T) {
	gate, entered := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	var held atomic.Bool
	srv := httptest.NewUnstartedServer(nil)
	server := rc.New(plugins, nil, srv.Listener.Addr().(*net.TCPAddr).Port, nil)
	server.SetMacKey(newMacKey(t))
	srv.Config.MaxHeaderBytes = 16 * 1024
	srv.Config.ReadTimeout = 10 * time.Second
	srv.Config.WriteTimeout = 10 * time.Second
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if held.CompareAndSwap(false, true) {
			w = heldAfterWrite{w, func() { close(entered); <-gate }}
		}
		server.ServeHTTP(w, r)
	})
	srv.Start()
	defer srv.Close()
	defer release()
	rc.HoldBudget(server, rc.ChannelPath, rc.ChannelBudget-1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request := func(header string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+rc.ChannelPath, nil)
		req.Header.Set("Connection", header)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			release()
			t.Fatal(e)
		}
		return res
	}
	// A header within the production 16 KiB cap makes the library's error large.
	first := request(strings.Repeat("x", 8*1024))
	if first.StatusCode != http.StatusUpgradeRequired {
		release()
		t.Fatalf("first = %d", first.StatusCode)
	}
	prefix, e := bufio.NewReader(first.Body).ReadBytes('\n')
	if e != nil {
		release()
		t.Fatal(e)
	}
	if !strings.Contains(string(prefix), "does not contain Upgrade") {
		release()
		t.Fatalf("incomplete refusal: %q", prefix)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		release()
		t.Fatal("writer was not held")
	}
	t.Logf("received 426 and %d body bytes with %d counts held", len(prefix), rc.BudgetCount(server, rc.ChannelPath))
	second := request("x")
	second.Body.Close()
	release()
	first.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for rc.BudgetCount(server, rc.ChannelPath) != rc.ChannelBudget-1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := rc.BudgetCount(server, rc.ChannelPath); n != rc.ChannelBudget-1 {
		t.Fatalf("counts after work ended = %d", n)
	}
	third := request("x")
	third.Body.Close()
	if third.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("later control = %d", third.StatusCode)
	}
	rc.HoldBudget(server, rc.ChannelPath, 1)
	busy := request("x")
	busy.Body.Close()
	if busy.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("8-held control = %d", busy.StatusCode)
	}
	if second.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("request after visible refusal = %d; want 426, not 503", second.StatusCode)
	}
}
