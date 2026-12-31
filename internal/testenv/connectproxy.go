package testenv

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// ConnectProxy is an HTTP proxy on loopback that answers CONNECT only and
// joins every tunnel to upstream (host:port), whatever host was asked. seen,
// unless nil, gets each host asked. The test's cleanup closes it with both
// ends of each open tunnel, and waits for them.
//
// It reads the tunnel through the server's buffer: the server reads ahead
// on a connection, so the client's first bytes can already be there.
func ConnectProxy(t testing.TB, upstream string, seen func(host string)) *httptest.Server {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var tunnels sync.WaitGroup
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		if seen != nil {
			seen(r.Host)
		}
		up, err := net.DialTimeout("tcp", upstream, 5*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer up.Close()
		// Before the takeover: the server's own Close waits until then.
		tunnels.Add(1)
		defer tunnels.Done()
		down, buf, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		end := func() { up.Close(); down.Close() }
		defer context.AfterFunc(ctx, end)()
		defer end()
		if _, err := io.WriteString(down, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
			return
		}
		tunnels.Go(func() { io.Copy(up, buf.Reader); end() })
		io.Copy(down, up)
	}))
	t.Cleanup(func() {
		proxy.Close()
		cancel()
		done := make(chan struct{})
		go func() { tunnels.Wait(); close(done) }()
		Await(t, "the proxy's tunnels", 10*time.Second, done, "testenv.ConnectProxy")
	})
	return proxy
}
