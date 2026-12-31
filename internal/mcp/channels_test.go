package mcp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A channel plugin on the remote endpoint (remote-channels.md), with the
// OpenAI plugin's MCP Events (openai.md): a synthetic connected agent
// subscribes a handle, and a local https callback (reached as example.com
// through a loopback proxy, as an environment proxy would) verifies the
// challenge and records the signed events.

// callback is a subscriber's webhook receiver.
type callback struct {
	t      *testing.T
	key    []byte
	mu     sync.Mutex
	fail   int // event POSTs still to answer 503
	verify []http.Header
	events []recorded
	srv    *httptest.Server
	proxy  *httptest.Server
}

type recorded struct {
	header http.Header
	body   map[string]any
	status int
}

const testSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"

func newCallback(t *testing.T) *callback {
	key, _ := events.ParseSecret(testSecret)
	cb := &callback{t: t, key: key}
	cb.srv = httptest.NewTLSServer(http.HandlerFunc(cb.serve))
	t.Cleanup(cb.srv.Close)
	cb.proxy = testenv.ConnectProxy(t, cb.srv.Listener.Addr().String(), nil)
	return cb
}

// webhook is the core's webhook through the proxy, trusting the test
// server.
func (cb *callback) webhook() *events.Webhook {
	via, _ := url.Parse(cb.proxy.URL)
	roots := x509.NewCertPool()
	roots.AddCert(cb.srv.Certificate())
	return events.NewWebhook(safehttp.Client{Proxy: func(*http.Request) (*url.URL, error) { return via, nil }, Roots: roots})
}

// signed checks a request's Standard Webhooks signature.
func (cb *callback) signed(h http.Header, body []byte) bool {
	mac := hmac.New(sha256.New, cb.key)
	mac.Write([]byte(h.Get("webhook-id") + "." + h.Get("webhook-timestamp") + "."))
	mac.Write(body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, sig := range strings.Fields(h.Get("webhook-signature")) {
		if hmac.Equal([]byte(sig), []byte(want)) {
			return true
		}
	}
	return false
}

func (cb *callback) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || !cb.signed(r.Header, body) {
		cb.t.Errorf("an unsigned or malformed callback request: %s %v", r.Method, r.Header)
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if m["type"] == "verification" {
		cb.verify = append(cb.verify, r.Header.Clone())
		json.NewEncoder(w).Encode(map[string]any{"challenge": m["challenge"]})
		return
	}
	status := http.StatusOK
	if cb.fail > 0 {
		cb.fail--
		status = http.StatusServiceUnavailable
	}
	cb.events = append(cb.events, recorded{header: r.Header.Clone(), body: m, status: status})
	w.WriteHeader(status)
}

func (cb *callback) snapshot() (verify []http.Header, events []recorded) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return append([]http.Header(nil), cb.verify...), append([]recorded(nil), cb.events...)
}

// waitEvents waits until n event POSTs arrived.
func (cb *callback) waitEvents(n int) []recorded {
	cb.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ev := cb.snapshot(); len(ev) >= n || time.Now().After(deadline) {
			if len(ev) < n {
				cb.t.Fatalf("%d events, want %d", len(ev), n)
			}
			return ev
		}
	}
}

func subscription(handle, callback, secret string) map[string]any {
	return map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": handle},
		"delivery": map[string]any{"mode": "webhook", "url": callback, "secret": secret}, "cursor": nil}
}

// rpcError returns an answer's JSON-RPC error code and data reason.
func eventError(t *testing.T, m map[string]json.RawMessage) (int, string) {
	t.Helper()
	var e struct {
		Code int `json:"code"`
		Data struct {
			Reason string `json:"reason"`
		} `json:"data"`
	}
	if m["error"] == nil || json.Unmarshal(m["error"], &e) != nil {
		t.Fatalf("no error: %s", frame(m))
	}
	return e.Code, e.Data.Reason
}

func ownerGrant(t *testing.T, dir, id string) service.RemoteGrant {
	t.Helper()
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	list, err := c.Grants(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range list.Grants {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("no grant %s", id)
	return service.RemoteGrant{}
}

// The endpoint advertises the events extension (and the draft key ChatGPT
// reads) and lists the one event. A subscription is checked before it is
// stored: Mcp-Name, the event, its arguments, the secret, the handle's
// grant and the callback, whose challenge a local address never receives. A verified subscription is stored with a deterministic
// id, and a repeat refreshes it without a second challenge. Notices for
// the handle go as one signed event with the digest's text; a
// failing callback gets the same event id again. The delivered event marks
// the notices delivered, so the agent's pull no longer returns them, and
// the owner sees the subscription and the last event. Unsubscribe is
// idempotent and ends the pushes; revocation drops a subscription.
func TestRemoteEvents(t *testing.T) {
	cb := newCallback(t)
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, webhook: cb.webhook(),
		push: delivery.PushOptions{FirstRetry: 50 * time.Millisecond}})
	url := remoteURL(t, dir)
	grant, token := newGrant(t, dir, "dot")
	cloud := newRemote(t, url, token, "dot")
	_, token2 := newGrant(t, dir, "other")
	other := newRemote(t, url, token2, "other")
	h := cloud.join("chat")
	hOther := other.join("chat")
	callbackURL := "https://example.com/mcp-events/cb_1"

	status, m := cloud.request("server/discover", nil, nil)
	var discover struct {
		Capabilities struct {
			Events     map[string]any            `json:"events"`
			Extensions map[string]map[string]any `json:"extensions"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(m["result"], &discover); status != 200 || discover.Capabilities.Events == nil ||
		discover.Capabilities.Extensions[events.ExtensionID] == nil {
		t.Fatalf("server/discover: %d %s", status, frame(m))
	}
	status, m = cloud.request("events/list", nil, nil)
	var list struct {
		Events []struct {
			Name     string   `json:"name"`
			Delivery []string `json:"delivery"`
		} `json:"events"`
	}
	if json.Unmarshal(m["result"], &list); status != 200 || len(list.Events) != 1 || list.Events[0].Name != events.EventName || list.Events[0].Delivery[0] != "webhook" {
		t.Fatalf("events/list: %d %s", status, frame(m))
	}

	refused := []struct {
		params map[string]any
		code   int
		reason string
	}{
		{subscription(h, callbackURL, "whsec_c2hvcnQ="), -32602, ""},
		{subscription(h, "http://example.com/cb", testSecret), -32602, ""},
		{subscription(hOther, callbackURL, testSecret), events.CodeForbidden, ""},
		{subscription(h, "https://127.0.0.1/cb", testSecret), events.CodeCallbackEndpoint, "connection_refused"},
		{subscription(h, "https://localhost/cb", testSecret), events.CodeCallbackEndpoint, "connection_refused"},
		{subscription(h, "https://10.0.0.1/cb", testSecret), events.CodeCallbackEndpoint, "connection_refused"},
	}
	wrongEvent := subscription(h, callbackURL, testSecret)
	wrongEvent["name"] = "comment.created"
	extra := subscription(h, callbackURL, testSecret)
	extra["arguments"] = map[string]any{"handle": h, "channel": "x"}
	refused = append(refused, struct {
		params map[string]any
		code   int
		reason string
	}{wrongEvent, events.CodeNotFound, ""}, struct {
		params map[string]any
		code   int
		reason string
	}{extra, -32602, ""})
	for _, r := range refused {
		_, m := cloud.request("events/subscribe", r.params, nil)
		if code, reason := eventError(t, m); code != r.code || reason != r.reason {
			t.Errorf("%v: %d %q", r.params, code, reason)
		}
	}
	if status, m := cloud.request("events/subscribe", subscription(h, callbackURL, testSecret), func(h http.Header) { h.Del("Mcp-Name") }); status != 400 {
		t.Errorf("no Mcp-Name: %d %s", status, frame(m))
	} else if code, _ := eventError(t, m); code != -32020 {
		t.Errorf("no Mcp-Name: %s", frame(m))
	}
	if v, _ := cb.snapshot(); len(v) != 0 {
		t.Fatalf("a refused subscription was challenged: %v", v)
	}

	status, m = cloud.request("events/subscribe", subscription(h, callbackURL, testSecret), nil)
	var sub struct {
		ID            string  `json:"id"`
		RefreshBefore string  `json:"refreshBefore"`
		Cursor        *string `json:"cursor"`
		Truncated     bool    `json:"truncated"`
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(m["result"], &sub); status != 200 || !strings.HasPrefix(sub.ID, "sub_") || sub.Cursor != nil || sub.Truncated {
		t.Fatalf("subscribe: %d %s", status, frame(m))
	}
	// The cursor is given, as null, not left out.
	if json.Unmarshal(m["result"], &keys); string(keys["cursor"]) != "null" {
		t.Fatalf("subscribe without an explicit null cursor: %s", frame(m))
	}
	if exp, err := time.Parse(time.RFC3339, sub.RefreshBefore); err != nil || time.Until(exp) < 6*24*time.Hour {
		t.Fatalf("refreshBefore %q", sub.RefreshBefore)
	}
	verify, _ := cb.snapshot()
	if len(verify) != 1 || verify[0].Get("X-MCP-Subscription-Id") != sub.ID || !strings.HasPrefix(verify[0].Get("webhook-id"), "msg_verification_") {
		t.Fatalf("verification: %v", verify)
	}
	// A refresh with a shorter ttlMs: the same id, a nearer expiry, no new
	// challenge; key order in the arguments does not matter.
	refresh := subscription(h, callbackURL, testSecret)
	refresh["ttlMs"] = 2 * 3600 * 1000
	_, m = cloud.request("events/subscribe", refresh, nil)
	var again struct {
		ID            string `json:"id"`
		RefreshBefore string `json:"refreshBefore"`
	}
	json.Unmarshal(m["result"], &again)
	if exp, _ := time.Parse(time.RFC3339, again.RefreshBefore); again.ID != sub.ID || time.Until(exp) > 3*time.Hour {
		t.Fatalf("refresh: %s", frame(m))
	}
	if v, _ := cb.snapshot(); len(v) != 1 {
		t.Fatalf("a refresh was challenged again: %d", len(v))
	}
	if g := ownerGrant(t, dir, grant); g.Wakes != "MCP events" || g.LastWakeAt != "" {
		t.Fatalf("owner view before an event: %+v", g)
	}

	// A message, and a callback that fails twice: the same event again.
	cb.mu.Lock()
	cb.fail = 2
	cb.mu.Unlock()
	ok(t, other.tool("send", map[string]any{"handle": hOther, "to": h, "text": "first message"}))
	posts := cb.waitEvents(3)
	for i, e := range posts {
		id, _ := e.body["eventId"].(string)
		if e.header.Get("webhook-id") != posts[0].header.Get("webhook-id") || e.header.Get("X-MCP-Subscription-Id") != sub.ID ||
			id != posts[0].body["eventId"] || e.header.Get("webhook-id") != events.MessageID(sub.ID, id) || e.header.Get("webhook-id") == id {
			t.Fatalf("event %d: %v %v", i, e.header, e.body)
		}
	}
	data, _ := posts[2].body["data"].(map[string]any)
	text, _ := data["text"].(string)
	if cursor, given := posts[2].body["cursor"]; !given || cursor != nil {
		t.Fatalf("an event without an explicit null cursor: %v", posts[2].body)
	}
	if posts[2].status != 200 || posts[2].body["name"] != events.EventName || data["handle"] != h ||
		!strings.Contains(text, "first message") || data["digestId"] != posts[0].body["eventId"] {
		t.Fatalf("event: %v", posts[2].body)
	}
	// The delivered event acknowledged the notices: pull returns none, and
	// the owner sees the last event.
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		n := ok(t, cloud.tool("notices", map[string]any{"handle": h}))["notices"].([]any)
		g := ownerGrant(t, dir, grant)
		if len(n) == 0 && g.LastWakeAt != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not delivered: %v %+v", n, g)
		}
	}
	time.Sleep(600 * time.Millisecond)
	if _, ev := cb.snapshot(); len(ev) != 3 {
		t.Fatalf("the digest went out again: %d", len(ev))
	}

	// Unsubscribe (delivery.url only), then again: NotFound. Notices then
	// wait for pull.
	unsub := map[string]any{"name": events.EventName, "arguments": map[string]any{"handle": h}, "delivery": map[string]any{"url": callbackURL}}
	if status, m := cloud.request("events/unsubscribe", unsub, nil); status != 200 || string(m["result"]) == "" || !strings.HasPrefix(string(m["result"]), "{") {
		t.Fatalf("unsubscribe: %d %s", status, frame(m))
	}
	if _, m := cloud.request("events/unsubscribe", unsub, nil); m["error"] == nil {
		t.Fatalf("unsubscribe again: %s", frame(m))
	} else if code, _ := eventError(t, m); code != events.CodeNotFound {
		t.Fatalf("unsubscribe again: %s", frame(m))
	}
	if g := ownerGrant(t, dir, grant); g.Wakes != "" {
		t.Fatalf("still subscribed: %+v", g)
	}
	ok(t, other.tool("send", map[string]any{"handle": hOther, "to": h, "text": "third message"}))
	time.Sleep(time.Second)
	if _, ev := cb.snapshot(); len(ev) != 3 {
		t.Fatalf("an event after unsubscribe: %d", len(ev))
	}
	if n := ok(t, cloud.tool("notices", map[string]any{"handle": h}))["notices"].([]any); len(n) != 1 {
		t.Fatalf("pull: %v", n)
	}

	// Another grant's unsubscribe of the same identity changes nothing;
	// revocation drops the subscription.
	if _, m := cloud.request("events/subscribe", subscription(h, callbackURL, testSecret), nil); m["result"] == nil {
		t.Fatal(frame(m))
	}
	if _, m := other.request("events/unsubscribe", unsub, nil); m["error"] == nil {
		t.Fatalf("another grant's unsubscribe: %s", frame(m))
	} else if code, _ := eventError(t, m); code != events.CodeNotFound {
		t.Fatalf("another grant's unsubscribe: %s", frame(m))
	}
	if g := ownerGrant(t, dir, grant); g.Wakes == "" {
		t.Fatalf("another grant ended the subscription: %+v", g)
	}
	revoke(t, dir, grant)
	if g := ownerGrant(t, dir, grant); g.Wakes != "" {
		t.Fatalf("revocation kept the subscription: %+v", g)
	}
	// The subscriber is told: one signed terminated envelope.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		_, posts := cb.snapshot()
		last := posts[len(posts)-1]
		if last.body["type"] == "terminated" {
			e, _ := last.body["error"].(map[string]any)
			if code, _ := e["code"].(float64); int(code) != events.CodeForbidden || last.header.Get("X-MCP-Subscription-Id") != sub.ID {
				t.Fatalf("terminated: %v %v", last.header, last.body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no terminated envelope after the revocation")
		}
	}
}
