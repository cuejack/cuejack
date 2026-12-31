package devrelay_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/devrelay"
)

func readFixture(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile("../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestIngressPaths(t *testing.T) {
	var f struct {
		Cases []struct {
			Path    string
			ID      *string
			Forward string
		}
	}
	readFixture(t, "ingress-paths.json", &f)
	for _, c := range f.Cases {
		id, forward, ok := devrelay.IngressPath(c.Path)
		if ok != (c.ID != nil) || ok && (id != *c.ID || forward != c.Forward) {
			t.Errorf("IngressPath(%q) = %q %q %v", c.Path, id, forward, ok)
		}
	}
}

func TestIngressHeaders(t *testing.T) {
	var f struct {
		Request, Response []struct{ In, Out []relay.Field }
	}
	readFixture(t, "ingress-headers.json", &f)
	for _, c := range f.Request {
		if got := devrelay.ForwardRequest(c.In); !slices.Equal(got, c.Out) {
			t.Errorf("ForwardRequest = %v, want %v", got, c.Out)
		}
	}
	for _, c := range f.Response {
		if got := devrelay.ForwardResponse(c.In); !slices.Equal(got, c.Out) {
			t.Errorf("ForwardResponse = %v, want %v", got, c.Out)
		}
	}
}

func TestIngressLimitsMatchTheWorker(t *testing.T) {
	var l map[string]any
	readFixture(t, "ingress-limits.json", &l)
	want := map[string]float64{"maxBody": devrelay.IngressMaxBody, "maxHead": devrelay.IngressMaxHead, "maxInFlight": devrelay.IngressMaxInFlight,
		"requestsPerMinutePerID": devrelay.IngressPerID, "requestsPerMinutePerAddress": devrelay.IngressPerAddress,
		"headTimeoutSeconds": devrelay.IngressHeadTimeout.Seconds(), "maxRequestSeconds": devrelay.IngressMaxRequest.Seconds(),
		"maxBacklog": devrelay.IngressMaxBacklog}
	for k, v := range want {
		if l[k] != v {
			t.Errorf("%s = %v here, %v in the file", k, v, l[k])
		}
	}
	if len(l) != len(want)+1 {
		t.Errorf("the file has %d limits, devrelay %d", len(l)-1, len(want))
	}
}

func dialIngress(t *testing.T, base, id, secret string) (*websocket.Conn, *http.Response, error) {
	return websocket.Dial(ctx(t), base+"/v1/ingress/"+id, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
}

func TestIngressAdmission(t *testing.T) {
	base, _ := serveRooms(t)
	httpBase := "http" + strings.TrimPrefix(base, "ws")
	secret, id := roomSecret(t)
	for _, c := range []struct {
		method, path string
		upgrade      bool
		auth         string
		status       int
		reason       string
	}{
		{"POST", "/v1/ingress/" + id, true, "Bearer " + secret, 405, "method not allowed"},
		{"GET", "/v1/ingress/" + id, false, "Bearer " + secret, 426, "WebSocket upgrade required"},
		{"GET", "/v1/ingress/" + id, true, "", 401, "ingress secret refused"},
		{"GET", "/v1/ingress/" + id, true, "Bearer " + secret + "x", 401, "ingress secret refused"},
		{"GET", "/v1/ingress/" + strings.Repeat("0", 64), true, "Bearer " + secret, 401, "ingress secret refused"},
	} {
		req, _ := http.NewRequest(c.method, httpBase+c.path, nil)
		if c.upgrade {
			for k, v := range map[string]string{"Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="} {
				req.Header.Set(k, v)
			}
		}
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 64)
		n, _ := resp.Body.Read(b)
		resp.Body.Close()
		if resp.StatusCode != c.status || strings.TrimSpace(string(b[:n])) != c.reason {
			t.Errorf("%s %s = %d %q, want %d %q", c.method, c.path, resp.StatusCode, b[:n], c.status, c.reason)
		}
	}
	// A second socket replaces the first.
	first, _, err := dialIngress(t, base, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := dialIngress(t, base, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer second.CloseNow()
	if _, _, err := first.Read(ctx(t)); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("the replaced socket = %v", err)
	}
	// A frame of another kind closes the Mac's socket.
	second.Write(ctx(t), websocket.MessageBinary, relay.EndFrame([relay.ChannelIDSize]byte{}))
	if _, _, err := second.Read(ctx(t)); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("a frame of another kind = %v", err)
	}
}

func TestIngressSocketAge(t *testing.T) {
	base, _ := serveRoomsAged(t, 200*time.Millisecond)
	secret, id := roomSecret(t)
	ws, _, err := dialIngress(t, base, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx(t)); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("at its age = %v", err)
	}
}

func TestIngressPerID(t *testing.T) {
	s := &devrelay.Server{Now: func() time.Time { return time.Unix(1e9, 0) }}
	path := "/o/" + strings.Repeat("a", 64) + "/mcp"
	for i := range devrelay.IngressPerID + 1 {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", path, nil)
		r.RemoteAddr = fmt.Sprintf("192.0.%d.%d:1", i/256, i%256)
		s.ServeHTTP(w, r)
		want, reason := 503, "the computer is not connected"
		if i == devrelay.IngressPerID {
			want, reason = 429, "too many requests for this computer"
		}
		if w.Code != want || strings.TrimSpace(w.Body.String()) != reason {
			t.Fatalf("request %d = %d %q", i, w.Code, w.Body.String())
		}
	}
}

// TestIngressBacklog: an answer the client does not read past the
// backlog fails the request, and the Mac gets its reset.
func TestIngressBacklog(t *testing.T) {
	base, _ := serveRooms(t)
	secret, id := roomSecret(t)
	mac, _, err := dialIngress(t, base, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer mac.CloseNow()
	mac.SetReadLimit(relay.MaxFrame)
	resp := make(chan *http.Response, 1)
	go func() {
		r, err := http.Post("http"+strings.TrimPrefix(base, "ws")+"/o/"+id+"/mcp", "application/json", strings.NewReader("{}"))
		if err == nil {
			resp <- r
		}
	}()
	var rid [relay.ChannelIDSize]byte
	for {
		_, f, err := mac.Read(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if id, op, _, ok := relay.ParseHTTP(f); ok && op == relay.HTTPEnd {
			rid = id
			break
		}
	}
	head, _ := relay.HeadFrame(rid, relay.ResponseHead{Status: 200, Header: []relay.Field{}})
	mac.Write(ctx(t), websocket.MessageBinary, head)
	r := <-resp
	defer r.Body.Close()
	chunk := make([]byte, relay.MaxHTTPChunk)
	got := make(chan byte, 1)
	go func() {
		for {
			_, f, err := mac.Read(ctx(t))
			if err != nil {
				return
			}
			if id, op, _, ok := relay.ParseHTTP(f); ok && id == rid {
				got <- op
				return
			}
		}
	}()
	// The client reads nothing: the kernel's buffers fill, then the
	// relay's backlog.
	for i := 0; i < 1900; i++ {
		select {
		case op := <-got:
			if op != relay.HTTPReset {
				t.Fatalf("the Mac got op %d", op)
			}
			return
		default:
		}
		if err := mac.Write(ctx(t), websocket.MessageBinary, relay.HTTPFrame(rid, relay.HTTPBody, chunk)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case op := <-got:
		if op != relay.HTTPReset {
			t.Fatalf("the Mac got op %d", op)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reset past the backlog")
	}
}

// serveIngress serves s, or a devrelay with short ingress timeouts, and
// opens a Mac's socket that reads nothing unless the test reads it.
func serveIngress(t *testing.T, s *devrelay.Server) (base string, mac *websocket.Conn, id string) {
	t.Helper()
	if s == nil {
		s = &devrelay.Server{IngressHeadTimeout: 300 * time.Millisecond, IngressMaxRequest: 600 * time.Millisecond}
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	secret, id := roomSecret(t)
	mac, _, err := dialIngress(t, "ws"+strings.TrimPrefix(srv.URL, "http"), id, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mac.CloseNow() })
	mac.SetReadLimit(relay.MaxFrame)
	return srv.URL, mac, id
}

// stallUpload opens a POST whose body the test never sends past its
// first bytes: it holds its slot until the body deadline or until the
// test closes the connection.
func stallUpload(t *testing.T, host, id string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "POST /o/%s/mcp HTTP/1.1\r\nHost: %s\r\nContent-Length: 4096\r\n\r\nsome", id, host)
	return c
}

// 33 uploads that stall: the first 32 hold their slots while their bodies
// are read, the 33rd is refused, and nothing of the uploads reaches the
// Mac. The body deadline is out of play: the test holds the bodies and
// releases them itself.
func TestIngressStalledUploads(t *testing.T) {
	s := &devrelay.Server{IngressHeadTimeout: time.Hour, IngressMaxRequest: time.Hour}
	base, mac, id := serveIngress(t, s)
	host := strings.TrimPrefix(base, "http://")
	// Every HTTP frame the Mac gets, in order.
	frames := make(chan []byte, 256)
	go func() {
		for {
			_, f, err := mac.Read(context.Background())
			if err != nil {
				return
			}
			if _, _, _, ok := relay.ParseHTTP(f); ok {
				frames <- f
			}
		}
	}()
	uploads := make([]net.Conn, devrelay.IngressMaxInFlight)
	for i := range uploads {
		uploads[i] = stallUpload(t, host, id)
	}
	for deadline := time.Now().Add(5 * time.Second); s.InFlight(id) < devrelay.IngressMaxInFlight; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d uploads hold a slot", s.InFlight(id))
		}
	}
	// The 33rd: its answer, unless a frame reaches the Mac first (an
	// upload's, or the 33rd's if it was admitted).
	over := request(http.MethodPost, base+"/o/"+id+"/mcp")
	select {
	case r := <-over:
		if r.err != nil || r.status != http.StatusServiceUnavailable || r.retryAfter != "5" {
			t.Fatalf("the 33rd request = %+v", r)
		}
	case f := <-frames:
		_, op, payload, _ := relay.ParseHTTP(f)
		t.Fatalf("a request reached the Mac: op %d %s", op, payload)
	}
	// Release the uploads: each client leaves, and its slot ends.
	for _, c := range uploads {
		c.Close()
	}
	for deadline := time.Now().Add(5 * time.Second); s.InFlight(id) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d slots stay after the uploads left", s.InFlight(id))
		}
	}
	// The first HTTP frame the Mac gets is a later request's head: no
	// frame of an upload came before it.
	later := request(http.MethodGet, base+"/o/"+id+"/mcp")
	rid, op, payload, _ := relay.ParseHTTP(<-frames)
	if op != relay.HTTPHead || !strings.Contains(string(payload), `"method":"GET"`) {
		t.Fatalf("an upload reached the Mac: op %d %s", op, payload)
	}
	head, _ := relay.HeadFrame(rid, relay.ResponseHead{Status: 204, Header: []relay.Field{}})
	mac.Write(ctx(t), websocket.MessageBinary, head)
	mac.Write(ctx(t), websocket.MessageBinary, relay.HTTPFrame(rid, relay.HTTPEnd, nil))
	if r := <-later; r.err != nil || r.status != http.StatusNoContent {
		t.Fatalf("the later request = %+v", r)
	}
}

type answer struct {
	status     int
	retryAfter string
	err        error
}

// request sends a request without a body; its answer comes on the channel.
func request(method, url string) <-chan answer {
	out := make(chan answer, 1)
	go func() {
		req, _ := http.NewRequest(method, url, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			out <- answer{err: err}
			return
		}
		resp.Body.Close()
		out <- answer{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After")}
	}()
	return out
}

// An upload whose body stalls is refused at the head timeout from its
// admission, and its slot ends.
func TestIngressSlowBody(t *testing.T) {
	s := &devrelay.Server{IngressHeadTimeout: 300 * time.Millisecond, IngressMaxRequest: 600 * time.Millisecond}
	base, _, id := serveIngress(t, s)
	started := time.Now()
	c := stallUpload(t, strings.TrimPrefix(base, "http://"), id)
	c.SetReadDeadline(time.Now().Add(10 * time.Second)) // a bound on a failure only
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if took := time.Since(started); resp.StatusCode != http.StatusRequestTimeout || string(b) != "request body too slow\n" || took < 300*time.Millisecond {
		t.Fatalf("a stalled upload = %d %q after %s", resp.StatusCode, b, took)
	}
	if n := s.InFlight(id); n != 0 {
		t.Fatalf("%d slots stay after the refusal", n)
	}
}

// A Mac that reads nothing. The request's life is an hour, so only the
// stall can answer 504 before the client's guard.
func TestIngressMacThatDoesNotRead(t *testing.T) {
	base, mac, id := serveIngress(t, &devrelay.Server{IngressHeadTimeout: time.Second, IngressMaxRequest: time.Hour})
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Post(base+"/o/"+id+"/mcp", "application/json", bytes.NewReader(make([]byte, devrelay.IngressMaxBody)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusGatewayTimeout || string(b) != "the computer did not answer in time\n" {
		t.Fatalf("a 1 MiB request to a Mac that reads nothing = %d %q", resp.StatusCode, b)
	}
	statuses := map[int]int{}
	for range devrelay.IngressMaxInFlight + 1 {
		resp, err := http.Post(base+"/o/"+id+"/mcp", "application/json", bytes.NewReader(make([]byte, 64<<10)))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		statuses[resp.StatusCode]++
	}
	if statuses[http.StatusServiceUnavailable] != devrelay.IngressMaxInFlight+1 {
		t.Fatalf("33 requests after the stall = %v", statuses)
	}
	// The socket ended; what the Mac reads now is at most the first
	// request, never the later ones.
	n := 0
	for {
		_, f, err := mac.Read(ctx(t))
		if err != nil {
			break
		}
		n += len(f)
	}
	if n > devrelay.IngressMaxBody+devrelay.IngressMaxHead+64<<10 {
		t.Fatalf("the Mac read %d bytes", n)
	}
}

// A client that leaves frees its slot only when the Mac answers the
// relay's reset; a Mac that answers keeps its socket.
func TestIngressResetIsAnswered(t *testing.T) {
	base, mac, id := serveIngress(t, nil)
	cctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, base+"/o/"+id+"/mcp", nil)
	go http.DefaultClient.Do(req)
	var rid [relay.ChannelIDSize]byte
	for {
		_, f, err := mac.Read(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if got, op, _, _ := relay.ParseHTTP(f); op == relay.HTTPEnd {
			rid = got
			break
		}
	}
	cancel()
	for {
		_, f, err := mac.Read(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if got, op, _, _ := relay.ParseHTTP(f); got == rid && op == relay.HTTPReset {
			break
		}
	}
	mac.Write(ctx(t), websocket.MessageBinary, relay.HTTPFrame(rid, relay.HTTPReset, nil))
	// Past the timeouts the socket is still the Mac's.
	time.Sleep(500 * time.Millisecond)
	go func() {
		for {
			_, f, err := mac.Read(context.Background())
			if err != nil {
				return
			}
			if got, op, _, _ := relay.ParseHTTP(f); op == relay.HTTPEnd {
				head, _ := relay.HeadFrame(got, relay.ResponseHead{Status: 204, Header: []relay.Field{}})
				mac.Write(context.Background(), websocket.MessageBinary, head)
				mac.Write(context.Background(), websocket.MessageBinary, relay.HTTPFrame(got, relay.HTTPEnd, nil))
			}
		}
	}()
	resp, err := http.Get(base + "/o/" + id + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("after an answered reset = %d", resp.StatusCode)
	}
}

// The Mac's answer can come before every frame of the request was
// written, which stops the request's head timer and frees its slot. The Mac's
// socket has a small receive buffer, so the 1 MiB upload cannot all fit in the
// socket buffers. The writes keep their own bound: a Mac that then reads
// nothing is stalled (504), and a Mac that closes its socket ends the request
// (502). The request's life is an hour, so only those can answer before the
// client's guard.
func TestIngressEarlyAnswerKeepsWriteBound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		close  bool
		status int
		body   string
	}{
		{"stalled", false, http.StatusGatewayTimeout, "the computer did not answer in time\n"},
		{"closed", true, http.StatusBadGateway, "the computer's connection ended\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head := time.Second
			if tc.close {
				head = time.Hour // only the close can end the writes
			}
			srv := httptest.NewUnstartedServer(&devrelay.Server{IngressHeadTimeout: head, IngressMaxRequest: time.Hour})
			srv.Listener = tightListener{srv.Listener}
			srv.Start()
			t.Cleanup(srv.Close)
			base := srv.URL
			secret, id := roomSecret(t)
			mac := tightMac(t, "ws"+strings.TrimPrefix(base, "http"), id, secret)
			type answer struct {
				status int
				body   string
				err    error
			}
			done := make(chan answer, 1)
			go func() {
				resp, err := (&http.Client{Timeout: time.Minute}).Post(base+"/o/"+id+"/mcp", "application/json", bytes.NewReader(make([]byte, devrelay.IngressMaxBody)))
				if err != nil {
					done <- answer{err: err}
					return
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				done <- answer{status: resp.StatusCode, body: string(b)}
			}()
			_, f, err := mac.Read(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			rid, op, _, ok := relay.ParseHTTP(f)
			if !ok || op != relay.HTTPHead {
				t.Fatalf("first frame = %d %v", op, ok)
			}
			// The whole answer, then the Mac reads no more.
			rh, _ := json.Marshal(relay.ResponseHead{Status: 200})
			for _, fr := range [][]byte{relay.HTTPFrame(rid, relay.HTTPHead, rh), relay.HTTPFrame(rid, relay.HTTPEnd, nil)} {
				if err := mac.Write(ctx(t), websocket.MessageBinary, fr); err != nil {
					t.Fatal(err)
				}
			}
			if tc.close {
				mac.CloseNow()
			}
			a := <-done
			if a.err != nil || a.status != tc.status || a.body != tc.body {
				t.Fatalf("an early answer to a 1 MiB request = %d %q %v", a.status, a.body, a.err)
			}
		})
	}
}

// tightListener gives each connection of the relay a 4 KiB send buffer:
// Linux's would take the whole request.
type tightListener struct{ net.Listener }

func (l tightListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		err = c.(*net.TCPConn).SetWriteBuffer(4096)
	}
	return c, err
}

// tightMac is a Mac's ingress socket whose TCP receive buffer is 4 KiB,
// set before the connection, so a Mac that stops reading holds back the
// relay's writes after a few frames, whatever the system's buffers are
// (with tightListener).
func tightMac(t *testing.T, base, id, secret string) *websocket.Conn {
	t.Helper()
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var err error
		if cerr := c.Control(func(fd uintptr) { err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4096) }); cerr != nil {
			return cerr
		}
		return err
	}}
	client := &http.Client{Transport: &http.Transport{DialContext: d.DialContext}}
	mac, _, err := websocket.Dial(ctx(t), base+"/v1/ingress/"+id, &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mac.CloseNow() })
	mac.SetReadLimit(relay.MaxFrame)
	return mac
}
