package federation

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/route"
)

// fakeResolver answers lookups from a table, counts them and never asks a
// real resolver. A name in block waits until its context ends.
type fakeResolver struct {
	mu     sync.Mutex
	table  map[string][]string
	block  map[string]bool
	looked []string
	// limit is the longest time a lookup may get; over names those that got
	// more, or no end at all.
	limit time.Duration
	over  []string
}

func (f *fakeResolver) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	f.looked = append(f.looked, host)
	if end, ok := ctx.Deadline(); !ok || time.Until(end) > f.limit {
		f.over = append(f.over, host)
	}
	ips, ok := f.table[host]
	block := f.block[host]
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	}
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []netip.Addr
	for _, s := range ips {
		out = append(out, netip.MustParseAddr(s))
	}
	return out, nil
}

func (f *fakeResolver) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.looked...)
}

func TestDialHintsLookup(t *testing.T) {
	t.Parallel()
	f := &fakeResolver{table: map[string][]string{
		"a.test": {"127.0.0.1", "::ffff:100.64.0.2", "fe80::1", "0.0.0.0", "224.0.0.1", "100.64.0.3", "::1",
			"fd7a:115c:a1e0::1", "100.64.0.2", "100.64.0.4", "100.64.0.5"},
		"b.test":     {"100.64.0.6"},
		"local.test": {"127.0.0.1", "::1"},
	}, block: map[string]bool{"slow.test": true}, limit: 50 * time.Millisecond}
	h := &DialHints{Routes: []string{"wss://a.test", "wss://b.test:8443", "wss://100.64.0.1", "wss://[fd7a::9]:8443",
		"wss://gone.test", "wss://slow.test", "wss://local.test", "not an address"}, Lookup: f.lookup, Timeout: 50 * time.Millisecond}
	if h.Get() != nil {
		t.Fatal("hints before the first lookup")
	}
	h.Refresh(context.Background())
	if len(f.over) != 0 {
		t.Fatalf("lookups past their limit: %v", f.over)
	}
	want := map[string][]string{
		"wss://a.test":      {"100.64.0.2", "100.64.0.3", "fd7a:115c:a1e0::1", "100.64.0.4"},
		"wss://b.test:8443": {"100.64.0.6"},
	}
	got := h.Get()
	if len(got) != len(want) {
		t.Fatalf("hints = %v, want %v", got, want)
	}
	for k, v := range want {
		if !slices.Equal(got[k], v) {
			t.Fatalf("hints of %s = %v, want %v", k, got[k], v)
		}
	}
	if looked := f.calls(); !slices.Equal(looked, []string{"a.test", "b.test", "gone.test", "slow.test", "local.test"}) {
		t.Fatalf("looked up %v", looked)
	}
	// Get never looks up.
	for range 3 {
		h.Get()
	}
	if n := len(f.calls()); n != 5 {
		t.Fatalf("Get looked up: %d lookups", n)
	}

	// Get does not wait for a lookup in progress, and the refresh
	// replaces the hints: a name that stopped resolving has none.
	f.mu.Lock()
	delete(f.table, "a.test")
	f.block["b.test"] = true
	f.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); h.Refresh(context.Background()) }()
	if g := h.Get(); len(g["wss://a.test"]) != 4 {
		t.Fatalf("during a refresh: %v", g)
	}
	<-done
	if g := h.Get(); g != nil {
		t.Fatalf("after names stopped resolving: %v", g)
	}

	// At most MaxAddresses routes are looked up.
	var many []string
	table := map[string][]string{}
	for i := range 12 {
		name := string(rune('a'+i)) + ".many.test"
		many = append(many, "wss://"+name)
		table[name] = []string{"100.64.1.1"}
	}
	f2 := &fakeResolver{table: table, limit: 2 * time.Second} // the limit of a name
	(&DialHints{Routes: many, Lookup: f2.lookup}).Refresh(context.Background())
	if n := len(f2.calls()); n != MaxAddresses {
		t.Fatalf("%d lookups for 12 routes", n)
	}
	if len(f2.over) != 0 {
		t.Fatalf("lookups that got more than 2 s: %v", f2.over)
	}

	// Run looks up at once and at each wake, and returns when ctx ends.
	f3 := &fakeResolver{table: map[string][]string{"a.test": {"100.64.0.7"}}}
	h3 := &DialHints{Routes: []string{"wss://a.test"}, Lookup: f3.lookup}
	wakes := make(chan chan struct{}, 4)
	var wmu sync.Mutex
	var cur chan struct{}
	wake := func() <-chan struct{} {
		wmu.Lock()
		defer wmu.Unlock()
		cur = make(chan struct{})
		wakes <- cur
		return cur
	}
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); h3.Run(ctx, wake) }()
	close(<-wakes)
	<-wakes
	deadline := time.Now().Add(5 * time.Second)
	for len(f3.calls()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(f3.calls()); n != 2 || !slices.Equal(h3.Get()["wss://a.test"], []string{"100.64.0.7"}) {
		t.Fatalf("run: %d lookups, hints %v", n, h3.Get())
	}
	cancel()
	<-ran
}

func TestHealthHintsWire(t *testing.T) {
	t.Parallel()
	b := Health{API: API, MachineID: "mach_b", Routes: []string{"wss://b.test"}, Hints: map[string][]string{"wss://b.test": {"100.64.0.2"}}}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"routes":["wss://b.test"],"hints":{"wss://b.test":["100.64.0.2"]}`) {
		t.Fatalf("the answer: %s", raw)
	}
	b.Hints = nil
	if raw, _ := json.Marshal(b); strings.Contains(string(raw), "hints") {
		t.Fatalf("an answer without hints: %s", raw)
	}

	// An older A: its Health has no Hints field.
	type oldHealth struct {
		API       string   `json:"api"`
		MachineID string   `json:"machineId"`
		Routes    []string `json:"routes,omitempty"`
	}
	var old oldHealth
	if err := json.Unmarshal(raw, &old); err != nil || !slices.Equal(old.Routes, []string{"wss://b.test"}) {
		t.Fatalf("an older A: %+v %v", old, err)
	}
	b.Hints = map[string][]string{"wss://b.test": {"100.64.0.2"}}
	raw, _ = json.Marshal(b)
	if err := json.Unmarshal(raw, &old); err != nil || !slices.Equal(old.Routes, []string{"wss://b.test"}) {
		t.Fatalf("an older A, new answer: %+v %v", old, err)
	}

	// An older B: no member; the routes are learned without hints.
	var h Health
	if err := json.Unmarshal([]byte(`{"api":"`+API+`","machineId":"mach_b","routes":["wss://b.test"]}`), &h); err != nil || h.Hints != nil {
		t.Fatalf("an older B: %+v %v", h, err)
	}
	a := &Addresses{}
	a.Learn(h.Routes, h.Hints)
	if c := a.Candidates(nil); len(c) != 1 || c[0].Hints != nil {
		t.Fatalf("candidates of an older B: %+v", c)
	}
	// A new B's answer through the same path.
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	a.Learn(h.Routes, h.Hints)
	if c := a.Candidates(nil); len(c) != 1 || !slices.Equal(c[0].Hints, []netip.Addr{netip.MustParseAddr("100.64.0.2")}) {
		t.Fatalf("candidates of a new B: %+v", c)
	}
}

func TestLearnHints(t *testing.T) {
	t.Parallel()
	ip := netip.MustParseAddr
	a := &Addresses{}
	a.Learn([]string{"wss://b.test", "wss://c.test"}, map[string][]string{
		"wss://b.test": {"127.0.0.1", "::1", "::ffff:100.64.0.1", "fe80::1", "fe80::1%en0", "0.0.0.0", "ff02::1",
			"b.test", "100.64.0.1:443", "[fd7a::1]", "100.64.0.1/32", "100.64.0.1", "100.64.0.1", "fd7a::1", "100.64.0.2", "100.64.0.3", "100.64.0.4"},
		"wss://other.test": {"100.64.0.9"},
		"wss://typed.test": {"100.64.0.9"},
		"WSS://C.TEST":     {"100.64.0.9"},
	})
	c := a.Candidates(nil)
	if len(c) != 2 || !slices.Equal(c[0].Hints, []netip.Addr{ip("100.64.0.1"), ip("fd7a::1"), ip("100.64.0.2"), ip("100.64.0.3")}) || c[1].Hints != nil {
		t.Fatalf("candidates: %+v", c)
	}
	typed := []TypedAddress{{URL: "wss://typed.test"}, {URL: "wss://b.test"}}
	c = a.Candidates(typed)
	if len(c) != 3 || c[0].Hints != nil || c[1].URL != "wss://b.test" || len(c[1].Hints) != MaxHints {
		t.Fatalf("typed without a pin: %+v", c)
	}
	c = a.Candidates([]TypedAddress{{URL: "wss://b.test", Dial: "100.64.0.8"}})
	if len(c) != 2 || c[0].Dial != ip("100.64.0.8") || c[0].Hints != nil {
		t.Fatalf("a typed pin: %+v", c)
	}
	// Only a wss:// route has hints; a ws:// one is loopback only.
	a.Learn([]string{"ws://localhost:7777"}, map[string][]string{"ws://localhost:7777": {"100.64.0.9"}})
	if c := a.Candidates(nil); len(c) != 1 || c[0].Hints != nil {
		t.Fatalf("a ws:// route with hints: %+v", c)
	}
	a.Learn([]string{"wss://b.test"}, nil)
	if c := a.Candidates(nil); len(c) != 1 || c[0].Hints != nil {
		t.Fatalf("the next answer without hints: %+v", c)
	}
	for _, s := range []string{"127.0.0.1", "::1", "127.1.2.3"} {
		if _, err := ParseHint(s); err == nil {
			t.Errorf("a loopback hint %q", s)
		}
	}
	if got, err := ParseHint("100.64.0.1"); err != nil || got != ip("100.64.0.1") {
		t.Fatalf("a hint: %v %v", got, err)
	}
}

func TestHintedDial(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	const name = "hinted.invalid"
	p := newPinnedListener(t, m, name)
	host := name + ":" + p.port()
	loop := netip.MustParseAddr("127.0.0.1")
	doc := netip.MustParseAddr("192.0.2.1")
	// race runs one race over learned (set as is: Learn refuses a
	// loopback hint) and typed, with a fresh memory, and gives its record
	// and the addresses the transport was asked to dial. resolve, when
	// set, answers the lookup of a name in place of not-found; nil from
	// it connects to the listener.
	race := func(learned []Address, typed []TypedAddress, resolve func(addr string) error) (RaceRecord, []string) {
		t.Helper()
		var mu sync.Mutex
		var dialed []string
		var rec races
		d := m.dialer(&rec, route.NewMemory())
		d.Addresses.learned = learned
		d.Typed = func(context.Context) ([]TypedAddress, error) { return typed, nil }
		tr := loopbackOnly(p.pool, &dialed, &mu)
		base := tr.DialContext
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if _, perr := netip.ParseAddrPort(addr); resolve != nil && perr != nil {
				mu.Lock()
				dialed = append(dialed, addr)
				mu.Unlock()
				if err := resolve(addr); err != nil {
					return nil, &net.OpError{Op: "dial", Net: network, Err: err}
				}
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+p.port())
			}
			return base(ctx, network, addr)
		}
		d.Client = DirectClient(tr)
		c, err := d.Dial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		mu.Lock()
		defer mu.Unlock()
		return rec.last(t), append([]string(nil), dialed...)
	}
	hinted := []Address{{URL: "wss://" + host, Host: host, Hints: []netip.Addr{doc, loop}}}

	// The name does not resolve: the hints in order; the second reaches
	// the listener under the name.
	r, dialed := race(hinted, nil, nil)
	if r.Kind != route.KindDirect || !strings.Contains(r.String(), "winner direct "+host+" (hint 127.0.0.1)") ||
		!strings.Contains(r.String(), "direct "+host+" (hint 127.0.0.1) won") {
		t.Fatalf("the hinted race: %s", r)
	}
	if want := []string{host, "192.0.2.1:" + p.port(), "127.0.0.1:" + p.port()}; !slices.Equal(dialed, want) {
		t.Fatalf("dialed %v, want %v", dialed, want)
	}
	if sni, hosts := p.seen(); len(sni) == 0 || sni[len(sni)-1] != name || hosts[len(hosts)-1] != host {
		t.Fatalf("sni %v, host %v", sni, hosts)
	}

	// The name resolves on this Mac: no hint is dialed.
	r, dialed = race(hinted, nil, func(string) error { return nil })
	if r.Kind != route.KindDirect || strings.Contains(r.String(), "(hint ") || !slices.Equal(dialed, []string{host}) {
		t.Fatalf("a name that resolves: %s, dialed %v", r, dialed)
	}

	// A lookup that timed out gave no TCP connection: the hints run.
	r, dialed = race(hinted, nil, func(string) error {
		return &net.DNSError{Err: "i/o timeout", Name: name, IsTimeout: true}
	})
	if r.Kind != route.KindDirect || !strings.Contains(r.String(), "winner direct "+host+" (hint 127.0.0.1)") ||
		!slices.Equal(dialed, []string{host, "192.0.2.1:" + p.port(), "127.0.0.1:" + p.port()}) {
		t.Fatalf("a lookup timeout: %s, dialed %v", r, dialed)
	}

	// The name's own address takes the TCP connection and then fails at
	// TLS (its certificate has another name): no hint is dialed, although
	// the hint would reach a listener.
	other := "other.invalid:" + p.port()
	r, dialed = race([]Address{{URL: "wss://" + other, Host: other, Hints: []netip.Addr{loop}}}, nil, func(string) error { return nil })
	if a := attempt(t, r, route.KindDirect); r.Kind != route.KindRelay || a.Outcome != route.Failed || strings.Contains(r.String(), "(hint ") ||
		!slices.Equal(dialed, []string{other}) {
		t.Fatalf("TLS failure after a TCP connection: %s, dialed %v", r, dialed)
	}

	// A typed pin wins: only the pin is dialed.
	r, dialed = race([]Address{{URL: "wss://" + host, Host: host, Hints: []netip.Addr{doc}}},
		[]TypedAddress{{URL: "wss://" + host, Dial: "127.0.0.1"}}, nil)
	if r.Kind != route.KindDirect || !strings.Contains(r.String(), "winner direct "+host+" (dial 127.0.0.1)") ||
		strings.Contains(r.String(), "(hint ") || !slices.Equal(dialed, []string{"127.0.0.1:" + p.port()}) {
		t.Fatalf("a typed pin: %s, dialed %v", r, dialed)
	}

	// A name that the certificate does not have fails at TLS.
	d := m.dialer(&races{}, route.NewMemory())
	var mu sync.Mutex
	var dl []string
	d.Client = DirectClient(loopbackOnly(p.pool, &dl, &mu))
	_, err := d.connect(Address{URL: "wss://" + other, Host: other, Hints: []netip.Addr{loop}}, &hintUse{})(context.Background())
	var ce *tls.CertificateVerificationError
	if !errors.As(err, &ce) {
		t.Fatalf("a wrong certificate name: %v", err)
	}
	r, _ = race([]Address{{URL: "wss://" + other, Host: other, Hints: []netip.Addr{loop}}}, nil, nil)
	if r.Kind != route.KindRelay || !strings.Contains(r.String(), "direct "+other+" (hint 127.0.0.1) failed") {
		t.Fatalf("the wrong name's race: %s", r)
	}
}

// A fake address that does not answer (a black hole) still leaves time for the
// hint inside the candidate's one bound.
func TestHintAfterBlackHole(t *testing.T) {
	t.Parallel()
	m := newTestMachine(t)
	const name = "blackhole.invalid"
	p := newPinnedListener(t, m, name)
	host := name + ":" + p.port()
	var mu sync.Mutex
	var dialed []string
	tr := loopbackOnly(p.pool, &dialed, &mu)
	base := tr.DialContext
	var nameFor time.Duration
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == host {
			began := time.Now()
			<-ctx.Done()
			mu.Lock()
			nameFor = time.Since(began)
			mu.Unlock()
			return nil, &net.OpError{Op: "dial", Net: network, Err: ctx.Err()}
		}
		return base(ctx, network, addr)
	}
	d := m.dialer(&races{}, route.NewMemory())
	d.Client = DirectClient(tr)
	ctx, cancel := context.WithTimeout(context.Background(), route.ConnectTimeout)
	defer cancel()
	began := time.Now()
	live, err := d.connect(Address{URL: "wss://" + host, Host: host, Hints: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}, &hintUse{})(ctx)
	if err != nil {
		t.Fatalf("the hint after a black hole: %v (after %s)", err, time.Since(began))
	}
	live.Close()
	mu.Lock()
	defer mu.Unlock()
	if half := route.ConnectTimeout / 2; nameFor < half-200*time.Millisecond || nameFor > half+200*time.Millisecond {
		t.Fatalf("the name's connect had %s, want about %s", nameFor, half)
	}
	if sni, hosts := p.seen(); len(sni) == 0 || sni[len(sni)-1] != name || hosts[len(hosts)-1] != host {
		t.Fatalf("sni %v, host %v", sni, hosts)
	}
}
