package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// jwt is an unsigned token with claims, as auth.json holds them.
func jwt(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

// whamServer is a fake ChatGPT backend: it answers /wham/usage with
// status and body and records each request's headers.
type whamServer struct {
	mu      sync.Mutex
	status  int
	body    string
	headers []http.Header
}

func newWham(t *testing.T) *whamServer {
	t.Helper()
	w := &whamServer{status: http.StatusOK, body: whamAnswer}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if r.URL.Path != "/backend-api/wham/usage" {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		w.headers = append(w.headers, r.Header.Clone())
		rw.WriteHeader(w.status)
		rw.Write([]byte(w.body))
	}))
	t.Cleanup(srv.Close)
	plainLoopback(t, srv.URL+"/backend-api")
	return w
}

// plainLoopback points chatGPTBase at a plain-HTTP loopback test server
// (loopbackHTTP) until the test ends.
func plainLoopback(t *testing.T, base string) {
	t.Helper()
	oldBase, oldLoopback := chatGPTBase, loopbackHTTP
	chatGPTBase, loopbackHTTP = base, true
	t.Cleanup(func() { chatGPTBase, loopbackHTTP = oldBase, oldLoopback })
}

func (w *whamServer) set(status int, body string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status, w.body = status, body
}

func (w *whamServer) requests() []http.Header {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]http.Header(nil), w.headers...)
}

// whamAnswer is /wham/usage's answer in the fields magpie reads.
const whamAnswer = `{"plan_type":"pro","credits":{"has_credits":true,"unlimited":false,"balance":"12.50"},
"rate_limit":{"allowed":true,"primary_window":{"used_percent":42.4,"limit_window_seconds":18000,"reset_at":1791558300,"reset_after_seconds":100},
"secondary_window":{"used_percent":71,"limit_window_seconds":604800,"reset_at":1791882000}},
"rate_limit_reached_type":{"type":"rate_limit_reached"}}`

// writeAuth writes a temporary CODEX_HOME's auth.json and returns its home
// and bytes.
func writeAuth(t *testing.T, tokens map[string]any) (string, []byte) {
	t.Helper()
	home := t.TempDir()
	b, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "tokens": tokens, "last_refresh": "2026-10-10T00:00:00Z"})
	if err := os.WriteFile(filepath.Join(home, "auth.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return home, b
}

func TestOAuthReadsWhamUsage(t *testing.T) {
	w := newWham(t)
	access := jwt(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "secret": "tok-SECRET"})
	home, before := writeAuth(t, map[string]any{"access_token": access, "account_id": "acct-1", "refresh_token": "refresh-SECRET",
		"id_token": jwt(map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-from-id"}})})
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	u, err := Plugin{}.ReadUsage(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"codex.primary 5h 300 42 " + time.Unix(1791558300, 0).UTC().Format(time.RFC3339),
		"codex.secondary week 10080 71 " + time.Unix(1791882000, 0).UTC().Format(time.RFC3339)}
	if u.Source != "chatgpt" || u.Plan != "pro" || u.Reached != "rate_limit_reached" || u.Credits == nil || u.Credits.Balance != "12.50" ||
		len(u.Windows) != 2 {
		t.Fatalf("usage = %+v", u)
	}
	for i, win := range u.Windows {
		if got := strings.Join([]string{win.ID, win.Label, itoa(win.WindowMinutes), itoa(win.UsedPercent), win.ResetsAt}, " "); got != want[i] {
			t.Fatalf("window %d = %q, want %q", i, got, want[i])
		}
	}
	h := w.requests()
	if len(h) != 1 || h[0].Get("Authorization") != "Bearer "+access || h[0].Get("chatgpt-account-id") != "acct-1" ||
		h[0].Get("User-Agent") != userAgent {
		t.Fatalf("request headers = %v", h)
	}
	// Without tokens.account_id, the id token's claim names the account.
	home2, _ := writeAuth(t, map[string]any{"access_token": access,
		"id_token": jwt(map[string]any{"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-from-id"}})})
	if _, err := (Plugin{}).ReadUsage(context.Background(), home2); err != nil {
		t.Fatal(err)
	}
	if h := w.requests(); h[1].Get("chatgpt-account-id") != "acct-from-id" {
		t.Fatalf("account id = %q", h[1].Get("chatgpt-account-id"))
	}
	after, _ := os.ReadFile(filepath.Join(home, "auth.json"))
	raw, _ := json.Marshal(u)
	if !bytes.Equal(before, after) || strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), access) ||
		strings.Contains(logs.String(), "SECRET") {
		t.Fatalf("auth.json changed or the token leaked: %s / %s", raw, logs.String())
	}
}

func TestOAuthFailuresSayWhy(t *testing.T) {
	w := newWham(t)
	live := jwt(map[string]any{"exp": float64(time.Now().Add(time.Hour).Unix()), "secret": "tok-SECRET"})
	home, _ := writeAuth(t, map[string]any{"access_token": live, "account_id": "acct-1"})
	read := func(home string) error {
		t.Helper()
		_, err := Plugin{}.ReadUsage(context.Background(), home)
		if err == nil {
			t.Fatal("no error")
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), live) {
			t.Fatalf("the error holds the token: %v", err)
		}
		return err
	}
	w.set(http.StatusUnauthorized, `{"detail":"tok-SECRET is expired"}`)
	if err := read(home); err.Error() != expired {
		t.Fatalf("401: %v", err)
	}
	w.set(http.StatusOK, `{"plan_type":`)
	if err := read(home); !strings.Contains(err.Error(), "not readable") {
		t.Fatalf("malformed: %v", err)
	}
	w.set(http.StatusInternalServerError, `tok-SECRET`)
	if err := read(home); err.Error() != "ChatGPT answered the usage read with 500 Internal Server Error" {
		t.Fatalf("500: %v", err)
	}
	// A redirect to another host is not followed.
	var other int
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { other++ }))
	defer elsewhere.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, elsewhere.URL+"/wham/usage", http.StatusFound)
	}))
	defer redirect.Close()
	chatGPTBase = redirect.URL
	if err := read(home); !strings.Contains(err.Error(), "redirect (302)") || other != 0 {
		t.Fatalf("redirect: %v, other host asked %d times", err, other)
	}
	w = newWham(t)
	asked := len(w.requests())
	// An expired token is neither sent nor refreshed, and auth.json stays.
	stale := jwt(map[string]any{"exp": float64(time.Now().Add(-time.Minute).Unix())})
	expiredHome, before := writeAuth(t, map[string]any{"access_token": stale, "refresh_token": "refresh-SECRET", "account_id": "acct-1"})
	if err := read(expiredHome); err.Error() != expired {
		t.Fatalf("expired: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(expiredHome, "auth.json"))
	if !bytes.Equal(before, after) || len(w.requests()) != asked {
		t.Fatal("an expired sign-in was sent or auth.json was written")
	}
	// Signed out: no file, or no access token. The owner of a server gets the
	// command without a browser too.
	if want := "Codex is signed out. Run `codex login`, or `codex login --device-auth` on a computer without a browser."; signedOut != want {
		t.Fatalf("%q, want %q", signedOut, want)
	}
	if err := read(t.TempDir()); err.Error() != signedOut {
		t.Fatalf("no file: %v", err)
	}
	empty, _ := writeAuth(t, map[string]any{"access_token": ""})
	if err := read(empty); err.Error() != signedOut {
		t.Fatalf("no token: %v", err)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// Go keeps the Authorization and account headers on a redirect to the same
// host, also from https to http on one host:port, which would send the sign-in
// in clear.
func TestOAuthFollowsNoRedirect(t *testing.T) {
	home, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token", "account_id": "synthetic-account"})
	final := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wham/usage" {
			http.Redirect(rw, r, "/final", http.StatusFound)
			return
		}
		final <- r.Header.Clone()
		rw.Write([]byte(whamAnswer))
	}))
	defer srv.Close()
	plainLoopback(t, srv.URL)
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil || !strings.Contains(err.Error(), "redirect (302)") {
		t.Fatalf("same-host redirect: %v", err)
	}
	select {
	case h := <-final:
		t.Fatalf("the redirect was followed with %v", h)
	default:
	}

	// One listener answers TLS and clear HTTP on one host:port; the TLS
	// side redirects to the clear side.
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certServer.TLS.Certificates[0]
	certServer.Close()
	plain := make(chan http.Header, 1)
	both := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			http.Redirect(rw, r, "http://"+r.Host+"/plain", http.StatusFound)
			return
		}
		plain <- r.Header.Clone()
		rw.Write([]byte(whamAnswer))
	}))
	both.Listener = &sniffListener{Listener: both.Listener, config: &tls.Config{Certificates: []tls.Certificate{cert}}}
	both.Start()
	defer both.Close()
	oldBase, oldClient := chatGPTBase, oauthClient
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // the synthetic test certificate only
	chatGPTBase = "https" + strings.TrimPrefix(both.URL, "http")
	oauthClient = &http.Client{Transport: transport, CheckRedirect: oldClient.CheckRedirect}
	defer func() { chatGPTBase, oauthClient = oldBase, oldClient; transport.CloseIdleConnections() }()
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil {
		t.Fatal("a downgrade redirect was taken as a reading")
	}
	select {
	case h := <-plain:
		t.Fatalf("the sign-in went out in clear: %v", h)
	default:
	}
}

// sniffListener serves TLS or clear HTTP on one port, by the first byte.
type sniffListener struct {
	net.Listener
	config *tls.Config
}

type sniffConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *sniffConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (l *sniffListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(c)
	b, err := r.Peek(1)
	if err != nil {
		c.Close()
		return nil, err
	}
	sc := &sniffConn{Conn: c, r: r}
	if b[0] == 22 { // a TLS handshake record
		return tls.Server(sc, l.config), nil
	}
	return sc, nil
}

func TestOAuthNeedsHTTPS(t *testing.T) {
	w := newWham(t)
	home, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	base := chatGPTBase
	loopbackHTTP = false
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("plain HTTP without the test seam: %v", err)
	}
	loopbackHTTP = true
	chatGPTBase = "http://example.invalid/backend-api"
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Fatalf("plain HTTP to another host: %v", err)
	}
	chatGPTBase = base
	if len(w.requests()) != 0 {
		t.Fatal("a refused address was asked")
	}
}

func TestAuthFileIsBounded(t *testing.T) {
	newWham(t)
	fifo := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(fifo, "auth.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	if _, err := (Plugin{}).ReadUsage(ctx, fifo); err == nil || !strings.Contains(err.Error(), "not a regular file") || time.Since(start) > 10*time.Second {
		t.Fatalf("FIFO: %v after %v", err, time.Since(start))
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "auth.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).ReadUsage(ctx, dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory: %v", err)
	}
	big := t.TempDir()
	if err := os.WriteFile(filepath.Join(big, "auth.json"), bytes.Repeat([]byte(" "), maxAuthFile+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).ReadUsage(ctx, big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("large: %v", err)
	}
	real, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	link := t.TempDir()
	if err := os.Symlink(filepath.Join(real, "auth.json"), filepath.Join(link, "auth.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).ReadUsage(ctx, link); err != nil {
		t.Fatalf("symlink to a regular file: %v", err)
	}
}

func TestOAuthAnswerWithoutAWindow(t *testing.T) {
	w := newWham(t)
	home, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	for _, body := range []string{`{}`, `null`, `{"plan_type":"pro","rate_limit":{}}`,
		`{"rate_limit":{"primary_window":{"limit_window_seconds":18000},"secondary_window":null}}`} {
		w.set(http.StatusOK, body)
		if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil || !strings.Contains(err.Error(), "no usage window") {
			t.Fatalf("%s: %v", body, err)
		}
	}
}

func TestOAuthTransportFailuresAreSafe(t *testing.T) {
	const secret = "synthetic-secret"
	for _, tc := range []struct{ name, token, account, location string }{
		{"invalid bearer header", secret + "\n", "a", ""},
		{"invalid account header", secret, "a\n" + secret, ""},
		{"bad redirect address", secret, "a", "http://%" + secret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				rw.Header().Set("Location", tc.location)
				rw.WriteHeader(http.StatusFound)
			}))
			defer srv.Close()
			plainLoopback(t, srv.URL)
			home, before := writeAuth(t, map[string]any{"access_token": tc.token, "account_id": tc.account})
			_, err := Plugin{}.ReadUsage(context.Background(), home)
			after, _ := os.ReadFile(filepath.Join(home, "auth.json"))
			if err == nil || strings.Contains(err.Error(), secret) || !bytes.Equal(before, after) {
				t.Fatalf("error %v, auth.json changed %v", err, !bytes.Equal(before, after))
			}
		})
	}
	stall := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusOK)
		rw.Write([]byte("{"))
		rw.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer stall.Close()
	plainLoopback(t, stall.URL)
	home, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := (Plugin{}).ReadUsage(ctx, home); err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("stalled body: %v after %v", err, time.Since(start))
	}
	huge := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(`{"plan_type":"pro","padding":"`))
		io.Copy(rw, strings.NewReader(strings.Repeat("x", 2<<20)))
		rw.Write([]byte(`"}`))
	}))
	defer huge.Close()
	plainLoopback(t, huge.URL)
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil {
		t.Fatal("an oversized body was taken as a reading")
	}
	// A shared app-server that fails is the reason; ChatGPT is not asked.
	w := newWham(t)
	s := newAppServer(t, "thr-1")
	b, _ := json.Marshal(map[string]any{"tokens": map[string]string{"access_token": "synthetic-token"}})
	if err := os.WriteFile(filepath.Join(s.home, "auth.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).ReadUsage(context.Background(), s.home); err == nil || len(w.requests()) != 0 {
		t.Fatalf("app-server failure: %v, ChatGPT asked %d times", err, len(w.requests()))
	}
}

func TestOnlyAnAbsentSocketSelectsOAuth(t *testing.T) {
	w := newWham(t)
	s := newAppServer(t, "thr-1")
	if err := os.WriteFile(filepath.Join(s.home, "auth.json"), []byte(`{"tokens":{"access_token":"synthetic-token","account_id":"synthetic"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		dir := filepath.Dir(SocketPath(s.home))
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		_, err := Plugin{}.ReadUsage(context.Background(), s.home)
		os.Chmod(dir, 0o700)
		if err == nil || !strings.Contains(err.Error(), "cannot check the shared Codex app-server") || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("unreadable control directory: %v", err)
		}
	}
	// Something that is not a socket at the socket's path.
	home, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	path := SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Plugin{}).ReadUsage(context.Background(), home); err == nil || !strings.Contains(err.Error(), "is not a socket") {
		t.Fatalf("not a socket: %v", err)
	}
	if n := len(w.requests()); n != 0 {
		t.Fatalf("OAuth was asked %d times", n)
	}
	// A confirmed absence selects ChatGPT.
	absent, _ := writeAuth(t, map[string]any{"access_token": "synthetic-token"})
	if _, err := (Plugin{}).ReadUsage(context.Background(), absent); err != nil || len(w.requests()) != 1 {
		t.Fatalf("absent socket: %v, OAuth asked %d times", err, len(w.requests()))
	}
}
