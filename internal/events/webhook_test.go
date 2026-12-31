package events_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/testenv"
)

const secret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"

// The Standard Webhooks reference vector; the secret's form; the
// subscription identity.
func TestSign(t *testing.T) {
	key, err := events.ParseSecret(secret)
	if err != nil {
		t.Fatal(err)
	}
	got := events.Sign([][]byte{key}, "msg_p5jXN8AQM9LWM0D4loKWxJek", time.Unix(1614265330, 0), []byte(`{"test": 2432232314}`))
	if got != "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Fatal(got)
	}
	if two := events.Sign([][]byte{key, key}, "m", time.Unix(1, 0), nil); len(strings.Fields(two)) != 2 {
		t.Fatal(two)
	}
	for _, bad := range []string{"MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "whsec_c2hvcnQ=", "whsec_%%%", "whsec_" + strings.Repeat("QUFB", 30)} {
		if _, err := events.ParseSecret(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	a := events.SubscriptionID("grant_1", "https://x.example/cb", events.EventName, `{"handle":"h"}`)
	if a != events.SubscriptionID("grant_1", "https://x.example/cb", events.EventName, `{"handle":"h"}`) ||
		a == events.SubscriptionID("grant_2", "https://x.example/cb", events.EventName, `{"handle":"h"}`) {
		t.Fatal("the id is not deterministic in the principal")
	}
}

// via is a client that reaches srv as example.com through a CONNECT proxy
// on loopback.
func via(t *testing.T, srv *httptest.Server) safehttp.Client {
	t.Helper()
	proxy := testenv.ConnectProxy(t, srv.Listener.Addr().String(), nil)
	u, _ := url.Parse(proxy.URL)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return u, nil }, Roots: roots}
}

// A push is one signed event whose answer decides what happens next: a
// 2xx delivers; 410 and 413 refuse this event for good; any other answer
// may pass. The webhook-id is the message's, not the event id. While a
// rotation lasts both secrets sign.
func TestPush(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusOK
	var last *http.Request
	var body map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		last = r
		json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	p := events.NewWebhook(via(t, srv))
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/cb", "secret": secret,
		"oldSecret": "whsec_" + strings.Repeat("QUFB", 8), "oldUntil": "9999-01-01T00:00:00.000000000Z"})
	push := events.Push{Subscription: events.Subscription{ID: "sub_1", Handle: "dot-chat", Target: target},
		DigestID: "dgt_1", Text: "two notices", At: time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)}
	for code, want := range map[int]func(error) bool{
		200: func(err error) bool { return err == nil },
		202: func(err error) bool { return err == nil },
		410: func(err error) bool { return errors.Is(err, harness.ErrRejected) },
		413: func(err error) bool { return errors.Is(err, harness.ErrRejected) },
		400: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
		404: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
		425: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
		302: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
		503: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
		429: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
	} {
		mu.Lock()
		status = code
		mu.Unlock()
		if err := p.Push(context.Background(), push); !want(err) {
			t.Errorf("HTTP %d: %v", code, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	data, _ := body["data"].(map[string]any)
	if cursor, given := body["cursor"]; !given || cursor != nil {
		t.Fatalf("an event without an explicit null cursor: %v", body)
	}
	if last.Header.Get("webhook-id") != events.MessageID("sub_1", "dgt_1") || last.Header.Get("X-MCP-Subscription-Id") != "sub_1" ||
		len(strings.Fields(last.Header.Get("webhook-signature"))) != 2 || body["eventId"] != "dgt_1" ||
		body["name"] != events.EventName || body["timestamp"] != "2026-10-29T12:00:00Z" || data["text"] != "two notices" || data["handle"] != "dot-chat" {
		t.Fatalf("%v %v", last.Header, body)
	}
}

// webhookID is the form of a Standard Webhooks message id that the Events
// extension allows.
var webhookID = regexp.MustCompile(`^msg_[A-Za-z0-9_-]{16,}$`)

// host is a ChannelHost that accepts every handle and stores nothing.
type host struct {
	subscribed   []events.Subscription
	unsubscribed []string
}

func (h *host) Grant() string                             { return "grant_1" }
func (h *host) CheckHandle(context.Context, string) error { return nil }
func (h *host) Unsubscribe(_ context.Context, id string) error {
	h.unsubscribed = append(h.unsubscribed, id)
	return nil
}
func (h *host) Subscription(_ context.Context, id string) (events.Subscription, error) {
	for i := len(h.subscribed) - 1; i >= 0; i-- {
		if h.subscribed[i].ID == id {
			return h.subscribed[i], nil
		}
	}
	return events.Subscription{}, events.ErrNoSubscription
}
func (h *host) Subscribe(_ context.Context, s events.Subscription) (events.Subscription, error) {
	h.subscribed = append(h.subscribed, s)
	return s, nil
}

// Without a proxy, a callback whose name or address is local is never
// challenged: the URL's host is refused before any connection (the check
// at connection time is safehttp's, tested with the metadata fetch), and
// nothing is stored.
func TestRefusesLocalTargets(t *testing.T) {
	reached := make(chan struct{}, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached <- struct{}{} }))
	defer srv.Close()
	p := events.NewWebhook(safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }})
	h := &host{}
	for _, raw := range []string{srv.URL + "/cb", "https://localhost/cb", "https://printer.local/cb", "https://[::1]/cb", "https://169.254.169.254/cb"} {
		params, _ := json.Marshal(map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"},
			"delivery": map[string]any{"mode": "webhook", "url": raw, "secret": secret}})
		_, err := p.Subscribe(context.Background(), h, params)
		var data struct {
			Reason string `json:"reason"`
		}
		if err == nil || err.Code != events.CodeCallbackEndpoint || json.Unmarshal(err.Data, &data) != nil || data.Reason != "connection_refused" {
			t.Errorf("%s: %+v", raw, err)
		}
	}
	if len(reached) > 0 || len(h.subscribed) > 0 {
		t.Fatal("a local callback was reached or stored")
	}
}

// canary is a capability in a callback URL's path: no error may carry it.
const canary = "canary-7Qx2-secret"

// refusing is a client whose proxy refuses every CONNECT, so a request
// fails below HTTP (connection_failed; connection_refused to a verification).
func refusing(t *testing.T) safehttp.Client {
	t.Helper()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	u, _ := url.Parse(proxy.URL)
	return safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return u, nil }}
}

// A failed request is its class only: Go's error names the full URL, whose
// path can be the target's secret. Push keeps its failure semantics: a failed
// request may pass.
func TestPushErrorKeepsNoURL(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/hooks/" + canary, "secret": secret})
	push := events.Push{Subscription: events.Subscription{ID: "sub_1", Handle: "h", Target: target},
		DigestID: "dgt_1", Text: "t", At: time.Now()}
	for _, c := range []struct {
		name   string
		client safehttp.Client
		ctx    time.Duration
		class  string
	}{
		{"connect", refusing(t), time.Minute, safehttp.ConnectionFailed},
		{"timeout", via(t, slow), 300 * time.Millisecond, safehttp.Timeout},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), c.ctx)
		err := events.NewWebhook(c.client).Push(ctx, push)
		cancel()
		if err == nil || strings.Contains(err.Error(), canary) || strings.Contains(err.Error(), "example.com") ||
			!strings.Contains(err.Error(), c.class) || errors.Is(err, harness.ErrRejected) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// A failed verification answers its reason only: never the request
// error, which names the URL.
func TestVerifyErrorKeepsNoURL(t *testing.T) {
	for i, c := range []struct {
		client safehttp.Client
		reason string
	}{
		{refusing(t), "connection_refused"},
		{safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}, "connection_refused"},
	} {
		raw := "https://example.com/hooks/" + canary
		if i == 1 {
			raw = "https://printer.local/hooks/" + canary
		}
		params, _ := json.Marshal(map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"},
			"delivery": map[string]any{"mode": "webhook", "url": raw, "secret": secret}})
		_, err := events.NewWebhook(c.client).Subscribe(context.Background(), &host{}, params)
		if err == nil || strings.Contains(err.Message, canary) || !strings.Contains(err.Message, c.reason) || strings.Contains(string(err.Data), canary) {
			t.Errorf("%s: %+v", c.reason, err)
		}
	}
}

// subscribeTo is the events/subscribe params of handle h to url.
func subscribeTo(url string, edit func(map[string]any)) json.RawMessage {
	m := map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"},
		"delivery": map[string]any{"mode": "webhook", "url": url, "secret": secret}}
	if edit != nil {
		edit(m)
	}
	b, _ := json.Marshal(m)
	return b
}

// reason is the data.reason of a CallbackEndpointError.
func reason(err *events.Error) string {
	var data struct {
		Reason string `json:"reason"`
	}
	if err == nil || err.Code != events.CodeCallbackEndpoint || json.Unmarshal(err.Data, &data) != nil {
		return ""
	}
	return data.Reason
}

// A verification's failure is one of the extension's categories, without
// the answer's status or body; one destination host gets a bounded number
// of verification requests a minute, and then ResourceExhausted.
func TestVerifyReasons(t *testing.T) {
	var mu sync.Mutex
	answer := func(w http.ResponseWriter, challenge string) {}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Challenge string `json:"challenge"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		a := answer
		mu.Unlock()
		a(w, m.Challenge)
	}))
	defer srv.Close()
	set := func(a func(http.ResponseWriter, string)) { mu.Lock(); answer = a; mu.Unlock() }

	// An untrusted certificate is a TLS failure.
	untrusted := via(t, srv)
	untrusted.Roots = x509.NewCertPool()
	if _, err := events.NewWebhook(untrusted).Subscribe(context.Background(), &host{}, subscribeTo("https://example.com/cb", nil)); reason(err) != "tls_error" {
		t.Errorf("untrusted: %+v", err)
	}

	p := events.NewWebhook(via(t, srv))
	for i, c := range []struct {
		answer func(http.ResponseWriter, string)
		reason string
	}{
		{func(w http.ResponseWriter, _ string) { http.Error(w, "secret-body", http.StatusNotFound) }, "http_4xx"},
		{func(w http.ResponseWriter, _ string) { http.Error(w, "secret-body", http.StatusBadGateway) }, "http_5xx"},
		{func(w http.ResponseWriter, _ string) { w.Write([]byte(`{"challenge":"other"}`)) }, "challenge_failed"},
	} {
		set(c.answer)
		_, err := p.Subscribe(context.Background(), &host{}, subscribeTo(fmt.Sprintf("https://example.com/cb%d", i), nil))
		if reason(err) != c.reason || strings.Contains(err.Message, "secret-body") || strings.Contains(err.Message, "404") || strings.Contains(err.Message, "502") {
			t.Errorf("%s: %+v", c.reason, err)
		}
	}
	set(func(w http.ResponseWriter, challenge string) {
		json.NewEncoder(w).Encode(map[string]string{"challenge": challenge})
	})
	limited := false
	for i := 3; i < 20 && !limited; i++ {
		_, err := p.Subscribe(context.Background(), &host{}, subscribeTo(fmt.Sprintf("https://example.com/cb%d", i), nil))
		switch {
		case err == nil:
		case err.Code == events.CodeResourceExhausted:
			limited = i == 10
			if !limited {
				t.Fatalf("limited at request %d", i+1)
			}
		default:
			t.Fatalf("%d: %+v", i, err)
		}
	}
	if !limited {
		t.Fatal("no limit per destination host")
	}
	// Another host still verifies; a verified URL is not challenged again.
	if _, err := p.Subscribe(context.Background(), &host{}, subscribeTo("https://other.example.com/cb", nil)); err != nil {
		t.Fatalf("another host: %+v", err)
	}
	if _, err := p.Subscribe(context.Background(), &host{}, subscribeTo("https://example.com/cb3", nil)); err != nil {
		t.Fatalf("a verified URL: %+v", err)
	}
}

// refusingHost is a host whose handle check refuses as the core does.
type refusingHost struct{ host }

func (refusingHost) CheckHandle(context.Context, string) error {
	return &events.Refused{Message: "handle h is not yours"}
}

// leavingHost is a host whose handle leaves after its check: the fenced
// write refuses it.
type leavingHost struct{ host }

func (*leavingHost) Subscribe(context.Context, events.Subscription) (events.Subscription, error) {
	return events.Subscription{}, &events.Refused{Message: "Handle h left, so it takes no more calls."}
}

// The extension's errors: an unknown event is NotFound, another delivery
// mode Unsupported, a handle that is not the grant's Forbidden, and an
// unsubscribe without a subscription NotFound; unsubscribe needs no mode.
// A ttlMs is clamped, never refused.
func TestSubscribeErrors(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Challenge string `json:"challenge"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		json.NewEncoder(w).Encode(map[string]string{"challenge": m.Challenge})
	}))
	defer srv.Close()
	p := events.NewWebhook(via(t, srv))
	ctx := context.Background()
	data := func(err *events.Error) map[string]string {
		var d map[string]string
		if err != nil {
			json.Unmarshal(err.Data, &d)
		}
		return d
	}
	_, err := p.Subscribe(ctx, &host{}, subscribeTo("https://example.com/cb", func(m map[string]any) { m["name"] = "x.y" }))
	if err == nil || err.Code != events.CodeNotFound || data(err)["kind"] != "event" {
		t.Errorf("unknown event: %+v", err)
	}
	// Members are read by their exact names: "URL" is not delivery.url,
	// and "Mode" is not delivery.mode.
	for _, alias := range []string{"URL", "Mode"} {
		fresh := &host{}
		_, err = p.Subscribe(ctx, fresh, subscribeTo("https://example.com/cb", func(m map[string]any) {
			d := m["delivery"].(map[string]any)
			lower := strings.ToLower(alias)
			d[alias] = d[lower]
			delete(d, lower)
		}))
		if err == nil || err.Code != events.CodeInvalidParams || len(fresh.subscribed) != 0 {
			t.Errorf("delivery.%s: %+v", alias, err)
		}
	}
	_, err = p.Subscribe(ctx, &host{}, subscribeTo("https://example.com/cb", func(m map[string]any) {
		m["delivery"].(map[string]any)["mode"] = "push"
	}))
	if err == nil || err.Code != events.CodeUnsupported || data(err)["feature"] != "deliveryMode" || data(err)["value"] != "push" {
		t.Errorf("push mode: %+v", err)
	}
	_, err = p.Subscribe(ctx, &refusingHost{}, subscribeTo("https://example.com/cb", nil))
	if err == nil || err.Code != events.CodeForbidden || !strings.Contains(err.Message, "not yours") {
		t.Errorf("another grant's handle: %+v", err)
	}
	_, err = p.Subscribe(ctx, &leavingHost{}, subscribeTo("https://example.com/cb", nil))
	if err == nil || err.Code != events.CodeForbidden || !strings.Contains(err.Message, "left") {
		t.Errorf("a handle that left before the write: %+v", err)
	}
	// An explicit malformed mode is refused, and nothing is removed;
	// absent is the control.
	subbed := &host{}
	if _, err := p.Subscribe(ctx, subbed, subscribeTo("https://example.com/cb", nil)); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []any{nil, "", 5} {
		raw, _ := json.Marshal(map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"},
			"delivery": map[string]any{"url": "https://example.com/cb", "mode": mode}})
		if _, err := p.Unsubscribe(ctx, subbed, raw); err == nil || err.Code != events.CodeInvalidParams || len(subbed.unsubscribed) != 0 {
			t.Errorf("unsubscribe with mode %#v: %+v %v", mode, err, subbed.unsubscribed)
		}
		if _, err := p.Subscribe(ctx, &host{}, subscribeTo("https://example.com/cb", func(m map[string]any) {
			m["delivery"].(map[string]any)["mode"] = mode
		})); err == nil || err.Code != events.CodeInvalidParams {
			t.Errorf("subscribe with mode %#v: %+v", mode, err)
		}
	}
	// A repeated mode is refused in either order: one document, one value.
	for _, modes := range []string{`"mode":5,"mode":"webhook"`, `"mode":"webhook","mode":5`, `"mode":"webhook","mode":"webhook"`} {
		delivery := `{` + modes + `,"url":"https://example.com/cb"`
		unsub := `{"name":"` + events.EventName + `","arguments":{"handle":"h"},"delivery":` + delivery + `}}`
		if _, err := p.Unsubscribe(ctx, subbed, json.RawMessage(unsub)); err == nil || err.Code != events.CodeInvalidParams || len(subbed.unsubscribed) != 0 {
			t.Errorf("unsubscribe with %s: %+v %v", modes, err, subbed.unsubscribed)
		}
		sub := `{"name":"` + events.EventName + `","arguments":{"handle":"h"},"delivery":` + delivery + `,"secret":"` + secret + `"}}`
		fresh := &host{}
		if _, err := p.Subscribe(ctx, fresh, json.RawMessage(sub)); err == nil || err.Code != events.CodeInvalidParams || len(fresh.subscribed) != 0 {
			t.Errorf("subscribe with %s: %+v", modes, err)
		}
	}
	if _, err := subbed.Subscription(ctx, subbed.subscribed[0].ID); err != nil {
		t.Errorf("the subscription must stay: %v", err)
	}
	for _, delivery := range []map[string]any{{"url": "https://example.com/cb"}, {"url": "https://example.com/cb", "mode": "webhook"}} {
		raw, _ := json.Marshal(map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"}, "delivery": delivery})
		if _, err := p.Unsubscribe(ctx, subbed, raw); err != nil {
			t.Errorf("unsubscribe %v: %+v", delivery, err)
		}
	}
	if len(subbed.unsubscribed) != 2 {
		t.Errorf("unsubscribed: %v", subbed.unsubscribed)
	}
	unsub, _ := json.Marshal(map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": "h"}, "delivery": map[string]any{"url": "https://example.com/cb"}})
	_, err = p.Unsubscribe(ctx, &host{}, unsub)
	if err == nil || err.Code != events.CodeNotFound || data(err)["kind"] != "subscription" {
		t.Errorf("unsubscribe: %+v", err)
	}
	if _, err := p.Subscribe(ctx, &host{}, subscribeTo("https://example.com/cb", func(m map[string]any) { m["ttlMs"] = 1.5 })); err == nil || err.Code != events.CodeInvalidParams {
		t.Errorf("a fraction: %+v", err)
	}
	for _, c := range []struct {
		ttl  any
		want time.Duration
	}{
		{json.Number("-10000000000000"), time.Hour}, {json.Number("-100000000000000000000000"), time.Hour},
		{-1, time.Hour}, {0, time.Hour}, {60_000, time.Hour}, {3 * 3600_000, 3 * time.Hour},
		{json.Number("10000000000000"), 7 * 24 * time.Hour}, {json.Number("100000000000000000000000"), 7 * 24 * time.Hour},
		{nil, 7 * 24 * time.Hour},
	} {
		h := &host{}
		out, err := p.Subscribe(ctx, h, subscribeTo("https://example.com/cb", func(m map[string]any) { m["ttlMs"] = c.ttl }))
		if err != nil || len(h.subscribed) != 1 {
			t.Fatalf("ttlMs %v: %+v", c.ttl, err)
		}
		got := time.Until(h.subscribed[0].Expires)
		if got > c.want || got < c.want-time.Minute || out["refreshBefore"] == nil {
			t.Errorf("ttlMs %v: %v", c.ttl, got)
		}
	}
}

// The push's status decides whatever the answer's body: a body over the
// read limit leaves 2xx a receipt, 410 and 413 refusals and 503 a failure
// that may pass.
func TestPushStatusIgnoresBody(t *testing.T) {
	var mu sync.Mutex
	status := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		code := status
		mu.Unlock()
		w.WriteHeader(code)
		w.Write(bytes.Repeat([]byte("x"), 65537))
	}))
	defer srv.Close()
	p := events.NewWebhook(via(t, srv))
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/cb", "secret": secret})
	push := events.Push{Subscription: events.Subscription{ID: "sub_1", Handle: "h", Target: target},
		DigestID: "dgt_1", Text: "t", At: time.Now()}
	for code, want := range map[int]func(error) bool{
		200: func(err error) bool { return err == nil },
		410: func(err error) bool { return errors.Is(err, harness.ErrRejected) },
		413: func(err error) bool { return errors.Is(err, harness.ErrRejected) },
		503: func(err error) bool { return err != nil && !errors.Is(err, harness.ErrRejected) },
	} {
		mu.Lock()
		status = code
		mu.Unlock()
		if err := p.Push(context.Background(), push); !want(err) {
			t.Errorf("HTTP %d: %v", code, err)
		}
	}
}

// A TLS handshake that fails on an alert (no common protocol version) is
// tls_error, as an untrusted certificate is.
func TestVerifyTLSAlert(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{MaxVersion: tls.VersionTLS10}
	srv.StartTLS()
	defer srv.Close()
	_, err := events.NewWebhook(via(t, srv)).Subscribe(context.Background(), &host{}, subscribeTo("https://example.com/cb", nil))
	if reason(err) != "tls_error" {
		t.Fatalf("%+v", err)
	}
}

// The webhook-id of a message: the same on every attempt and from a
// rebuilt plugin (a restart), another on another subscription or for
// another digest, header-safe, and never the event id.
func TestMessageID(t *testing.T) {
	var mu sync.Mutex
	var got []*http.Request
	var bodies []map[string]any
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got, bodies = append(got, r), append(bodies, m)
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	target, _ := json.Marshal(map[string]string{"url": "https://example.com/cb", "secret": secret})
	push := func(p *events.Webhook, sub, digest string) string {
		p.Push(context.Background(), events.Push{Subscription: events.Subscription{ID: sub, Handle: "h", Target: target},
			DigestID: digest, Text: "t", At: time.Now()})
		mu.Lock()
		defer mu.Unlock()
		if id, _ := bodies[len(bodies)-1]["eventId"].(string); id != digest {
			t.Fatalf("eventId %q", id)
		}
		return got[len(got)-1].Header.Get("webhook-id")
	}
	first := push(events.NewWebhook(via(t, srv)), "sub_1", "dgt_1")
	retry := push(events.NewWebhook(via(t, srv)), "sub_1", "dgt_1")
	other := push(events.NewWebhook(via(t, srv)), "sub_2", "dgt_1")
	next := push(events.NewWebhook(via(t, srv)), "sub_1", "dgt_2")
	if first != retry || first == other || first == next || first == "dgt_1" || !webhookID.MatchString(first) || !webhookID.MatchString(other) {
		t.Fatalf("ids %q %q %q %q", first, retry, other, next)
	}
}
