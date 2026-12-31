package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// listService serves what tools/list needs: nothing of the service.
type listService struct{ Service }

func (listService) BindJoined(context.Context, service.BindRequest) (service.Joined, error) {
	return service.Joined{}, nil
}

type grantTokens struct{}

func (grantTokens) Authenticate(context.Context, string) (Principal, error) {
	return Principal{Grant: "rgr_test"}, nil
}

// heldAfterWrite holds the first Write after it returns: the handler is
// descheduled after the body went out, before it returns.
type heldAfterWrite struct {
	http.ResponseWriter
	hold func()
}

func (w heldAfterWrite) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.hold()
	return n, err
}

// A remote request's slot is free once its answer starts, so a client that
// decoded the answer may send again at once. With 63 other slots held and the
// handler held just after it wrote a tools/list answer, the client decodes it
// and its next request is served, not refused with 503. Control: 64 slots
// held by work refuse it.
func TestRemoteSlotFreeBeforeAnswer(t *testing.T) {
	t.Parallel()
	var srvURL string
	var rm *Remote
	gate, entered := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	var mu sync.Mutex
	first := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hold := first
		first = false
		mu.Unlock()
		if hold {
			var once sync.Once
			w = heldAfterWrite{ResponseWriter: w, hold: func() { once.Do(func() { close(entered); <-gate }) }}
		}
		rm.ServeHTTP(w, r)
	}))
	defer srv.Close()
	defer release() // before Close, which waits for the held handler
	srvURL = srv.URL
	plugins, err := harness.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	rm = NewRemote(listService{}, grantTokens{}, plugins, "test", nil, srv.Listener.Addr().(*net.TCPAddr).Port)
	for range maxRemoteInflight - 1 {
		rm.slots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list := func() int {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": map[string]any{"_meta": modernMeta("x")}})
		req, _ := http.NewRequestWithContext(ctx, "POST", srvURL+RemotePath, bytes.NewReader(body))
		for k, v := range map[string]string{"Authorization": "Bearer t", "Content-Type": "application/json",
			"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"} {
			req.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]json.RawMessage
		if res.StatusCode == http.StatusOK {
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out["result"] == nil {
				t.Fatalf("answer = %v %v", out, err)
			}
		}
		return res.StatusCode
	}
	if s := list(); s != http.StatusOK {
		t.Fatalf("first = %d", s)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the handler was not held")
	}
	if s := list(); s != http.StatusOK {
		t.Fatalf("the request after a decoded answer = %d", s)
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for len(rm.slots) != maxRemoteInflight-1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	rm.slots <- struct{}{}
	if s := list(); s != http.StatusServiceUnavailable {
		t.Fatalf("65th = %d", s)
	}
}
