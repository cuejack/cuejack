package federation

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

func TestDialParse(t *testing.T) {
	t.Parallel()
	good := map[string]string{
		"100.64.57.30":             "100.64.57.30",
		"127.0.0.1":                "127.0.0.1",
		"192.168.1.20":             "192.168.1.20",
		"169.254.10.1":             "169.254.10.1",
		"fd7a:115c:a1e0::1":        "fd7a:115c:a1e0::1",
		"FD7A:115C:A1E0:0:0:0:0:1": "fd7a:115c:a1e0::1",
		"::1":                      "::1",
		"2001:db8::8":              "2001:db8::8",
		"fd7a:115c:a1e0:ab12:4843:cd96:6258:b240": "fd7a:115c:a1e0:ab12:4843:cd96:6258:b240",
	}
	for in, want := range good {
		if ip, err := ParseDial(in); err != nil || ip.String() != want {
			t.Errorf("%q = %v %v, want %s", in, ip, err, want)
		}
	}
	for _, in := range []string{
		"", "robin-macbook-pro.example.ts.net", "localhost", "100.64.57.30:443", "[fd7a::1]", "[fd7a::1]:443",
		"100.64.57.30/32", "fd7a::1/64", "fe80::1%en0", "fd7a::1%utun4", "::ffff:100.64.57.30", "0.0.0.0", "::",
		"224.0.0.1", "ff02::1", "fe80::1", "100.064.57.30", "100.91.57", "1.2.3.4.5", " 100.64.57.30", "100.64.57.30 ",
		"https://100.64.57.30", "١٠٠.64.57.30", strings.Repeat("1", MaxDial+1),
	} {
		if ip, err := ParseDial(in); err == nil {
			t.Errorf("%q was read as %v", in, ip)
		}
	}
	if a, err := ParseTyped(TypedAddress{URL: "WSS://Mini.Example:8443", Dial: "100.64.0.1"}); err != nil ||
		a.URL != "wss://mini.example:8443" || a.Dial != netip.MustParseAddr("100.64.0.1") ||
		a.dialAddr() != "100.64.0.1:8443" || a.String() != "wss://mini.example:8443 (dial 100.64.0.1)" {
		t.Fatalf("a pinned address: %+v %v", a, err)
	}
	if a, err := ParseTyped(TypedAddress{URL: "wss://mini.example", Dial: "fd7a::1"}); err != nil || a.dialAddr() != "[fd7a::1]:443" {
		t.Fatalf("the default port: %+v %v", a, err)
	}
	if _, err := ParseTyped(TypedAddress{URL: "ws://127.0.0.1:7777", Dial: "127.0.0.1"}); err == nil {
		t.Fatal("a ws:// address got a dial IP")
	}
	if _, err := ParseTyped(TypedAddress{URL: "wss://mini.example", Dial: "mini.example"}); err == nil {
		t.Fatal("a name was taken as a dial IP")
	}
	if got := Unusable([]TypedAddress{{URL: "wss://a.example", Dial: "0.0.0.0"}, {URL: "wss://b.example", Dial: "100.64.0.1"}}); len(got) != 1 || got[0] != "wss://a.example" {
		t.Fatalf("unusable: %v", got)
	}
}

func TestLearnedAddressNoPin(t *testing.T) {
	t.Parallel()
	a := &Addresses{}
	a.Learn([]string{"wss://one.example", "wss://one.example (dial 10.0.0.1)", "wss://two.example"}, nil)
	for _, c := range a.Candidates(nil) {
		if c.Dial.IsValid() {
			t.Fatalf("a learned address has a pin: %+v", c)
		}
	}
	if got := a.Learned(); len(got) != 2 {
		t.Fatalf("learned: %v", got)
	}
	got := a.Candidates([]TypedAddress{{URL: "wss://two.example", Dial: "100.64.0.2"}})
	if len(got) != 2 || got[0].URL != "wss://two.example" || got[0].Dial != netip.MustParseAddr("100.64.0.2") || got[1].Dial.IsValid() {
		t.Fatalf("candidates: %+v", got)
	}
}

// pinnedListener is a loopback TLS listener for the direct path with a
// certificate for name only. It records the Host and the TLS server name
// of each request.
type pinnedListener struct {
	srv  *httptest.Server
	pool *x509.CertPool
	mu   sync.Mutex
	sni  []string
	host []string
}

func newPinnedListener(t *testing.T, m *testMachine, name string) *pinnedListener {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	p := &pinnedListener{pool: x509.NewCertPool()}
	p.pool.AddCert(cert)
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.host = append(p.host, r.Host)
		p.mu.Unlock()
		m.direct.Config.Handler.ServeHTTP(w, r)
	}))
	p.srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			p.mu.Lock()
			p.sni = append(p.sni, h.ServerName)
			p.mu.Unlock()
			return nil, nil
		}}
	p.srv.StartTLS()
	t.Cleanup(p.srv.Close)
	return p
}

func (p *pinnedListener) port() string {
	_, port, _ := net.SplitHostPort(p.srv.Listener.Addr().String())
	return port
}

func (p *pinnedListener) seen() (sni, host []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.sni...), append([]string(nil), p.host...)
}

// loopbackOnly is a direct transport that trusts pool and connects only
// to a loopback IP literal: a name is refused without a lookup, so no
// test asks a resolver. It records each address it was asked to dial.
func loopbackOnly(pool *x509.CertPool, dialed *[]string, mu *sync.Mutex) *http.Transport {
	tr := DirectTransport()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		*dialed = append(*dialed, addr)
		mu.Unlock()
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || !ap.Addr().IsLoopback() {
			host, _, _ := net.SplitHostPort(addr)
			return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}}
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	return tr
}

func TestPinnedDialVerifiesName(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	const name = "pinned.invalid"
	p := newPinnedListener(t, m, name)
	var mu sync.Mutex
	var dialed []string
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	d.Client = DirectClient(loopbackOnly(p.pool, &dialed, &mu))
	typed := []TypedAddress{{URL: "wss://" + name + ":" + p.port(), Dial: "127.0.0.1"}}
	d.Typed = func(context.Context) ([]TypedAddress, error) { return typed, nil }
	c, err := d.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	r := rec.last(t)
	host := name + ":" + p.port()
	if r.Kind != route.KindDirect || r.Host != host {
		t.Fatalf("the pinned address did not win: %s", r)
	}
	if line := r.String(); !strings.Contains(line, "winner direct "+host+" (dial 127.0.0.1)") ||
		!strings.Contains(line, "direct "+host+" (dial 127.0.0.1) won") {
		t.Fatalf("the race line: %s", line)
	}
	sni, hosts := p.seen()
	mu.Lock()
	gotDialed := append([]string(nil), dialed...)
	mu.Unlock()
	if len(sni) != 1 || sni[0] != name || len(hosts) != 1 || hosts[0] != host || len(gotDialed) != 1 || gotDialed[0] != "127.0.0.1:"+p.port() {
		t.Fatalf("sni %v, host %v, dialed %v", sni, hosts, gotDialed)
	}

	// The same listener under a name its certificate does not have.
	other := "other.invalid:" + p.port()
	typed = []TypedAddress{{URL: "wss://" + other, Dial: "127.0.0.1"}}
	connect := d.connect(Address{URL: "wss://" + other, Host: other, Dial: netip.MustParseAddr("127.0.0.1")}, nil)
	_, err = connect(context.Background())
	var ce *tls.CertificateVerificationError
	if !errors.As(err, &ce) {
		t.Fatalf("a wrong certificate name: %v", err)
	}
	if c, err = d.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.Close()
	r = rec.last(t)
	if a := attempt(t, r, route.KindDirect); r.Kind != route.KindRelay || a.Outcome != route.Failed || a.Host != other ||
		!strings.Contains(r.String(), "direct "+other+" (dial 127.0.0.1) failed") {
		t.Fatalf("the wrong name's race: %s", r)
	}

	// No pin: the name does not resolve.
	typed = []TypedAddress{{URL: "wss://unpinned.invalid:" + p.port()}}
	if c, err = d.Dial(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.Close()
	r = rec.last(t)
	if line := r.String(); !strings.Contains(line, "direct unpinned.invalid:"+p.port()+" failed (resolve class=not-found)") ||
		strings.Contains(line, "(dial ") {
		t.Fatalf("the unpinned race: %s", line)
	}
}

func TestResolveClass(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]string{
		&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "a.example", IsNotFound: true}}: "resolve class=not-found",
		&net.DNSError{Err: "i/o timeout", Name: "a.example", IsTimeout: true}:                                              "resolve class=timeout",
		&net.DNSError{Err: "server misbehaving", Name: "a.example", IsTemporary: true}:                                     "resolve class=temporary",
		&net.DNSError{Err: "other", Name: "a.example"}:                                                                     "resolve class=failed",
		&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}:                                        "network class=dial",
	} {
		if got := Diagnose(err).String(); got != want {
			t.Errorf("%v = %s, want %s", err, got, want)
		}
	}
}

// A ws:// and a pinned wss:// entry of one host. The service refuses such a
// second entry, but the record must not depend on that.
func TestPinnedRecordUsesFirstHostCandidate(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	var rec races
	d := m.dialer(&rec, route.NewMemory())
	host := strings.TrimPrefix(m.direct.URL, "http://")
	d.Typed = func(context.Context) ([]TypedAddress, error) {
		return []TypedAddress{{URL: "ws://" + host}, {URL: "wss://" + host, Dial: "127.0.0.2"}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := d.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	r := rec.last(t)
	if r.Kind != route.KindDirect || r.Host != host {
		t.Fatalf("race: %s", r)
	}
	if strings.Contains(r.String(), "(dial ") {
		t.Fatalf("the record names a pin that was never dialed: %s", r)
	}
}

// Both the typed error alone and the real shape from Go's resolver, with a
// synthetic Dial (no socket, no resolver asked).
func TestResolveTimeoutWithDeadlineCause(t *testing.T) {
	t.Parallel()
	var err error = &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{
		UnwrapErr: context.DeadlineExceeded, Err: "private resolver detail", Name: "private.invalid", IsTimeout: true,
	}}
	if got := Diagnose(err).String(); got != "resolve class=timeout" {
		t.Fatalf("typed: got %s", got)
	}
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = r.LookupIPAddr(ctx, "private.invalid")
	var dns *net.DNSError
	if !errors.As(err, &dns) || !dns.IsTimeout {
		t.Fatalf("the resolver's error: %#v", err)
	}
	if got := Diagnose(err).String(); got != "resolve class=timeout" {
		t.Fatalf("resolver: got %s", got)
	}
	if got := Diagnose(context.DeadlineExceeded).String(); got != "deadline" {
		t.Fatalf("a bare deadline: %s", got)
	}
	if got := Diagnose(&net.DNSError{UnwrapErr: context.Canceled, Err: "operation was canceled", Name: "a.invalid"}).String(); got != "resolve class=canceled" {
		t.Fatalf("a canceled lookup: %s", got)
	}
}
