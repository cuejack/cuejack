package connector

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/testenv"
)

// ingressRig is a relay (a devrelay unless it runs `wrangler dev`), a
// Mac's ingress socket on it, and the public base URL of the ingress.
type ingressRig struct {
	relay  *devrelay.Server
	base   string // http://host:port
	key    *relay.MacKey
	id     string
	public string
	log    *lockedBuffer
	done   chan error
	stop   context.CancelFunc
}

func newIngressRig(t *testing.T, h http.Handler, opts ...func(*devrelay.Server)) *ingressRig {
	t.Helper()
	d := &devrelay.Server{}
	for _, o := range opts {
		o(d)
	}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	r := ingressRigAt(t, srv.URL, h)
	r.relay = d
	return r
}

// ingressRigAt is a rig on the relay at base (http://host:port).
func ingressRigAt(t *testing.T, base string, h http.Handler) *ingressRig {
	t.Helper()
	r := &ingressRig{base: base, key: newMacKey(t), log: &lockedBuffer{}, done: make(chan error, 1)}
	r.id = IngressID(r.key)
	r.public = base + "/o/" + r.id
	if h != nil {
		r.start(t, h)
	}
	return r
}

// start runs the Mac's ingress socket and waits until requests reach it.
func (r *ingressRig) start(t *testing.T, h http.Handler) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() {
		RunIngress(ctx, Ingress{URL: "ws" + strings.TrimPrefix(r.base, "http"), Key: r.key, Handler: h, Log: r.log})
		r.done <- nil
	}()
	t.Cleanup(func() {
		cancel()
		testenv.Await(t, "the ingress's Run", 30*time.Second, r.done, "cuejack/internal/relay/")
	})
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(r.log.String(), "ingress: room connected") {
		if time.Now().After(deadline) {
			t.Fatalf("the ingress did not connect: %s", r.log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitConnected waits until the Mac's ingress socket opened n times.
func (r *ingressRig) waitConnected(t *testing.T, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); strings.Count(r.log.String(), "ingress: room connected") < n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the ingress did not connect %d times: %s", n, r.log.String())
		}
	}
}

func do(t *testing.T, req *http.Request) (*http.Response, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func newRequest(t *testing.T, method, url string, body []byte) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// echoHTTP answers with the request's method, Host, path, a header and its
// body, and a header of its own.
var echoHTTP = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Set-Cookie", "a=b")
	w.Header().Set("X-Seen", fmt.Sprintf("%s %s %s %d %q %q", r.Method, r.Host, r.URL.RequestURI(), r.ContentLength, r.Header.Get("Mcp-Method"), r.Header.Get("Cookie")))
	w.WriteHeader(http.StatusCreated)
	w.Write(b)
})

// rigFunc makes a rig with a Mac that serves h (nil: no Mac yet).
type rigFunc func(t *testing.T, h http.Handler) *ingressRig

func devrelayRig(t *testing.T, h http.Handler) *ingressRig { return newIngressRig(t, h) }

func TestIngressForwardsRequests(t *testing.T) { testIngressForwards(t, devrelayRig) }
func TestIngressLargeBodies(t *testing.T)      { testIngressLargeBodies(t, devrelayRig) }
func TestIngressStreams(t *testing.T)          { testIngressStreams(t, devrelayRig) }
func TestIngressMacAway(t *testing.T)          { testIngressMacAway(t, devrelayRig) }
func TestIngressConsentAway(t *testing.T)      { testIngressConsentAway(t, devrelayRig) }
func TestIngressAbortedUploads(t *testing.T)   { testIngressAbortedUploads(t, devrelayRig) }

// testIngressAbortedUploads: 32 clients that send a head and 4 bytes of
// a 4 KiB body, then reset the connection. Each one's slot is freed, so a
// later request reaches the Mac. Under `wrangler dev` such an upload may
// not reach the Worker at all; the Worker's failed read is tested in
// relay/test/ingress.test.ts.
func testIngressAbortedUploads(t *testing.T, rig rigFunc) {
	r := rig(t, echoHTTP)
	u, _ := url.Parse(r.public)
	for range devrelay.IngressMaxInFlight {
		c, err := net.Dial("tcp", u.Host)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "POST %s/mcp HTTP/1.1\r\nHost: %s\r\nContent-Length: 4096\r\n\r\nsome", u.Path, u.Host)
		time.Sleep(20 * time.Millisecond)
		// A reset, as a client that drops the connection.
		c.(*net.TCPConn).SetLinger(0)
		c.Close()
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		resp, body := do(t, newRequest(t, http.MethodPost, r.public+"/mcp", []byte("{}")))
		if resp.StatusCode == http.StatusCreated && body == "{}" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 32 aborted uploads = %d %q", resp.StatusCode, body)
		}
	}
}

func testIngressForwards(t *testing.T, rig rigFunc) {
	r := rig(t, echoHTTP)
	host := strings.TrimPrefix(r.base, "http://")

	req := newRequest(t, http.MethodPost, r.public+"/mcp?x=1", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Mcp-Method", "tools/list")
	req.Header.Set("Cookie", "secret=1")
	resp, body := do(t, req)
	if resp.StatusCode != http.StatusCreated || body != `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` {
		t.Fatalf("POST = %d %q", resp.StatusCode, body)
	}
	if got, want := resp.Header.Get("X-Seen"), fmt.Sprintf(`POST %s /mcp?x=1 46 "tools/list" ""`, host); got != want {
		t.Fatalf("the Mac saw %q, want %q", got, want)
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Content-Security-Policy") != devrelay.IngressSandbox {
		t.Fatalf("answer headers = %v", resp.Header)
	}

	// The well-known forms of a resource or an issuer under the prefix.
	resp, _ = do(t, newRequest(t, http.MethodGet, r.base+"/.well-known/oauth-protected-resource/o/"+r.id+"/mcp", nil))
	if got := resp.Header.Get("X-Seen"); !strings.HasPrefix(got, "GET "+host+" /.well-known/oauth-protected-resource/mcp 0") {
		t.Fatalf("well-known: the Mac saw %q", got)
	}
	resp, _ = do(t, newRequest(t, http.MethodDelete, r.public+"/mcp", nil))
	if !strings.HasPrefix(resp.Header.Get("X-Seen"), "DELETE ") {
		t.Fatalf("DELETE: the Mac saw %q", resp.Header.Get("X-Seen"))
	}
}

func testIngressLargeBodies(t *testing.T, rig rigFunc) {
	r := rig(t, echoHTTP)
	big := make([]byte, 700<<10)
	rand.Read(big)
	resp, body := do(t, newRequest(t, http.MethodPost, r.public+"/mcp", big))
	if resp.StatusCode != http.StatusCreated || body != string(big) {
		t.Fatalf("a 700 KiB echoHTTP = %d, %d bytes", resp.StatusCode, len(body))
	}
	// A Content-Length over the limit is refused before the body is
	// sent (the client waits for 100 Continue); a body of no stated
	// length is refused when it passes the limit while it is read.
	over := newRequest(t, http.MethodPost, r.public+"/mcp", make([]byte, devrelay.IngressMaxBody+1))
	over.Header.Set("Expect", "100-continue")
	resp, body = do(t, over)
	// `wrangler dev` gives this refusal without its reason.
	if resp.StatusCode != http.StatusRequestEntityTooLarge || body != "" && body != "request body too large\n" {
		t.Fatalf("over the body limit = %d %q", resp.StatusCode, body)
	}
	chunked := newRequest(t, http.MethodPost, r.public+"/mcp", nil)
	chunked.Body = io.NopCloser(bytes.NewReader(make([]byte, devrelay.IngressMaxBody+1)))
	chunked.ContentLength = -1
	// The Workers runtime may close the connection while the client still
	// sends (its 413 is in relay/test/ingress.test.ts); devrelay answers.
	// The client sees that close at its write or, first, as a reset at its read.
	if cresp, err := http.DefaultClient.Do(chunked); err != nil {
		if r.relay != nil || !strings.Contains(err.Error(), "write") && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("a chunked body over the limit: %v", err)
		}
	} else {
		b, _ := io.ReadAll(cresp.Body)
		cresp.Body.Close()
		if cresp.StatusCode != http.StatusRequestEntityTooLarge || string(b) != "request body too large\n" {
			t.Fatalf("a chunked body over the limit = %d %q", cresp.StatusCode, b)
		}
	}
	req := newRequest(t, http.MethodGet, r.public+"/mcp", nil)
	req.Header.Set("X-Big", strings.Repeat("a", devrelay.IngressMaxHead))
	if resp, body := do(t, req); resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("over the head limit = %d %q", resp.StatusCode, body)
	}
}

func testIngressStreams(t *testing.T, rig rigFunc) {
	next := make(chan string)
	r := rig(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for e := range next {
			fmt.Fprintf(w, "data: %s\n\n", e)
		}
	}))
	resp, err := http.Get(r.public + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d %v", resp.StatusCode, resp.Header)
	}
	lines := bufio.NewReader(resp.Body)
	// Each event arrives while the stream is still open.
	for _, e := range []string{"one", "two", "three"} {
		next <- e
		line, err := lines.ReadString('\n')
		if err != nil || line != "data: "+e+"\n" {
			t.Fatalf("event = %q, %v", line, err)
		}
		lines.ReadString('\n')
	}
	close(next)
	if rest, err := io.ReadAll(lines); err != nil || len(rest) != 0 {
		t.Fatalf("the stream's end = %q, %v", rest, err)
	}
}

func testIngressMacAway(t *testing.T, rig rigFunc) {
	r := rig(t, nil)
	resp, body := do(t, newRequest(t, http.MethodPost, r.public+"/mcp", []byte("{}")))
	if resp.StatusCode != http.StatusServiceUnavailable || body != "the computer is not connected\n" {
		t.Fatalf("no Mac = %d %q", resp.StatusCode, body)
	}
	// The Mac's socket ends while a request waits: the client gets 502.
	entered := make(chan struct{})
	r.start(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		close(entered)
		<-req.Context().Done()
	}))
	go func() {
		<-entered
		r.stop()
	}()
	resp, body = do(t, newRequest(t, http.MethodPost, r.public+"/mcp", []byte("{}")))
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("the Mac left = %d %q", resp.StatusCode, body)
	}
	<-r.done
	r.done <- nil
	resp, _ = do(t, newRequest(t, http.MethodPost, r.public+"/mcp", []byte("{}")))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("after the Mac left = %d", resp.StatusCode)
	}
}

// testIngressConsentAway: the consent page while the Mac is away. Both
// relays send the same page.
func testIngressConsentAway(t *testing.T, rig rigFunc) {
	r := rig(t, nil)
	reconnecting := func(what string, resp *http.Response, body string) {
		t.Helper()
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
			resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Retry-After") != "2" ||
			resp.Header.Get("Content-Security-Policy") != devrelay.IngressSandbox || body != devrelay.ReconnectingPage ||
			!strings.Contains(body, "Reconnecting to your computer…") || !strings.Contains(body, `<meta http-equiv="refresh" content="2">`) {
			t.Fatalf("%s = %d %v %q", what, resp.StatusCode, resp.Header, body)
		}
	}
	resp, body := do(t, newRequest(t, http.MethodGet, r.public+"/authorize?request=cr_x", nil))
	reconnecting("the consent page, no Mac", resp, body)
	resp, body = do(t, newRequest(t, http.MethodPost, r.public+"/authorize", nil))
	if resp.StatusCode != http.StatusServiceUnavailable || body != "the computer is not connected\n" {
		t.Fatalf("a POST, no Mac = %d %q", resp.StatusCode, body)
	}
	resp, body = do(t, newRequest(t, http.MethodGet, r.public+"/token", nil))
	if resp.StatusCode != http.StatusServiceUnavailable || body != "the computer is not connected\n" {
		t.Fatalf("another path, no Mac = %d %q", resp.StatusCode, body)
	}
	entered := make(chan struct{})
	r.start(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		close(entered)
		<-req.Context().Done()
	}))
	go func() {
		<-entered
		r.stop()
	}()
	resp, body = do(t, newRequest(t, http.MethodGet, r.public+"/authorize?request=cr_x", nil))
	reconnecting("the consent page, the Mac left", resp, body)
}

func TestIngressRefusedSecret(t *testing.T) {
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	ws := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/ingress/" + IngressID(newMacKey(t))
	resp, err := http.DefaultClient.Do(upgrade(t, ws, RoomSecret(newMacKey(t), ingressLabel)))
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("another id's secret = %v, %v", resp, err)
	}
}

// The id is the public URL that the owner gave to cloud agents: it never
// changes for a key.
func TestIngressID(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, relay.MacKeyDir), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	if err := os.WriteFile(filepath.Join(dir, relay.MacKeyDir, "mac.key"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	key, err := relay.LoadMacKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if id := IngressID(key); id != "6139199e396b43244f4e95f49b2a7bf11fd8b68e3a3fa8bd30c1c4aede30f75d" {
		t.Fatalf("id %s", id)
	}
}

func upgrade(t *testing.T, ws, secret string) *http.Request {
	req := newRequest(t, http.MethodGet, "http"+strings.TrimPrefix(ws, "ws"), nil)
	for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==", "Authorization": "Bearer " + secret} {
		req.Header.Set(k, v)
	}
	return req
}

func TestIngressCancelAndTimeouts(t *testing.T) {
	cancelled := make(chan struct{}, 4)
	block := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/stream" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("data: x\n\n"))
		}
		<-req.Context().Done()
		cancelled <- struct{}{}
	})
	r := newIngressRig(t, block, func(s *devrelay.Server) {
		s.IngressHeadTimeout = 300 * time.Millisecond
		s.IngressMaxRequest = time.Second
	})
	// No head in time: 504, and the Mac is stalled: the relay closes its
	// socket, which cancels the handler; the Mac opens it again.
	resp, body := do(t, newRequest(t, http.MethodPost, r.public+"/slow", nil))
	if resp.StatusCode != http.StatusGatewayTimeout || body != "the computer did not answer in time\n" {
		t.Fatalf("no head = %d %q", resp.StatusCode, body)
	}
	waitCancelled(t, cancelled)
	r.waitConnected(t, 2)
	// A stream lives at most its lifetime; then it is cut.
	resp, err := http.Get(r.public + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "data: x\n\n" || err == nil {
		t.Fatalf("a stream past its lifetime = %q, %v", b, err)
	}
	waitCancelled(t, cancelled)
	// A client that leaves cancels the Mac's handler.
	ctx, cancel := context.WithCancel(context.Background())
	req := newRequest(t, http.MethodPost, r.public+"/stream", nil).WithContext(ctx)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	resp.Body.Close()
	waitCancelled(t, cancelled)
	// The Mac answered each of the relay's resets, so past the head
	// timeout it was not stalled: its socket is the one it had.
	time.Sleep(500 * time.Millisecond)
	if n := strings.Count(r.log.String(), "ingress: room connected"); n != 2 {
		t.Fatalf("the ingress connected %d times: %s", n, r.log.String())
	}
}

func waitCancelled(t *testing.T, c chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(5 * time.Second):
		t.Fatal("the Mac's handler was not cancelled")
	}
}

func TestIngressLimits(t *testing.T) {
	var mu sync.Mutex
	hold := make(chan struct{})
	held := 0
	r := newIngressRig(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/hold" {
			mu.Lock()
			held++
			mu.Unlock()
			select {
			case <-hold:
			case <-req.Context().Done():
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	// In flight: the 33rd request waits for none of the 32.
	var wg sync.WaitGroup
	for range devrelay.IngressMaxInFlight {
		wg.Go(func() {
			resp, err := http.Post(r.public+"/hold", "application/json", nil)
			if err == nil {
				resp.Body.Close()
			}
		})
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		mu.Lock()
		n := held
		mu.Unlock()
		if n == devrelay.IngressMaxInFlight {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d requests held", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	resp, body := do(t, newRequest(t, http.MethodPost, r.public+"/mcp", nil))
	if resp.StatusCode != http.StatusServiceUnavailable || body != "too many requests in flight\n" || resp.Header.Get("Retry-After") != "5" {
		t.Fatalf("over the requests in flight = %d %q", resp.StatusCode, body)
	}
	close(hold)
	wg.Wait()
	// Requests per minute per client address: its burst, then 429.
	n := 0
	for ; n < 2*devrelay.IngressPerAddress; n++ {
		resp, body = do(t, newRequest(t, http.MethodPost, r.public+"/mcp", nil))
		if resp.StatusCode == http.StatusTooManyRequests {
			break
		}
	}
	if body != "too many requests from this address\n" || resp.Header.Get("Retry-After") != "60" || n < devrelay.IngressPerAddress-devrelay.IngressMaxInFlight-20 || n > devrelay.IngressPerAddress {
		t.Fatalf("after %d requests: %d %q", n, resp.StatusCode, body)
	}
}

// The ingress through the Cloudflare relay run by `wrangler dev`, as
// through devrelay: a request and its answer, bodies over one
// frame, a stream, the Mac away and leaving.
func TestCloudflareWorkerIngress(t *testing.T) {
	dir := os.Getenv("CUEJACK_RELAY_WORKER_DIR")
	if dir == "" {
		t.Skip("CUEJACK_RELAY_WORKER_DIR is not set (make relay-test sets it)")
	}
	base := "http" + strings.TrimPrefix(startWrangler(t, dir), "ws")
	rig := func(t *testing.T, h http.Handler) *ingressRig { return ingressRigAt(t, base, h) }
	t.Run("forwards", func(t *testing.T) { testIngressForwards(t, rig) })
	t.Run("large", func(t *testing.T) { testIngressLargeBodies(t, rig) })
	t.Run("streams", func(t *testing.T) { testIngressStreams(t, rig) })
	t.Run("away", func(t *testing.T) { testIngressMacAway(t, rig) })
	t.Run("consent away", func(t *testing.T) { testIngressConsentAway(t, rig) })
	t.Run("aborted uploads", func(t *testing.T) { testIngressAbortedUploads(t, rig) })
	// A client that leaves is not told to the Worker under `wrangler dev`:
	// only devrelay is tested for it.
}
