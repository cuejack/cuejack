package push

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

func testRequest() Request {
	return Request{Token: deviceToken(1), Env: task.PushProduction, Type: TypeAlert, Priority: 10, CollapseID: "approval:apr_1",
		Expiration: time.Unix(1762781400, 0), Payload: []byte(`{"aps":{}}`)}
}

func TestSendOverHTTP2(t *testing.T) {
	t.Parallel()
	key, _, priv := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	res := s.Send(context.Background(), testRequest())
	if res.Outcome != Sent || res.Status != 200 || res.APNsID != testAPNsID || res.Describe() != "sent" {
		t.Fatalf("result = %+v", res)
	}
	got := apns.requests()
	if len(got) != 1 {
		t.Fatalf("%d requests", len(got))
	}
	r := got[0]
	if r.Proto != 2 {
		t.Fatalf("HTTP/%d: Apple takes only HTTP/2", r.Proto)
	}
	want := map[string]string{"apns-topic": DefaultTopic, "apns-push-type": "alert", "apns-priority": "10", "apns-collapse-id": "approval:apr_1",
		"apns-expiration": "1762781400", "content-type": "application/json"}
	for name, value := range want {
		if r.Header.Get(name) != value {
			t.Fatalf("%s = %q, want %q", name, r.Header.Get(name), value)
		}
	}
	if r.Token != deviceToken(1).Reveal() || string(r.Payload) != `{"aps":{}}` {
		t.Fatalf("path token %q, payload %q", r.Token, r.Payload)
	}
	kid, iss, iat := claims(t, r.Bearer, &priv.PublicKey)
	if kid != testKeyID || iss != testTeamID || time.Since(time.Unix(iat, 0)) > time.Minute {
		t.Fatalf("claims kid %q iss %q iat %d", kid, iss, iat)
	}

	// A Live Activity update uses the same sender with its own topic.
	live := testRequest()
	live.Type, live.Priority, live.CollapseID = TypeLiveActivity, 5, ""
	if res := s.Send(context.Background(), live); res.Outcome != Sent {
		t.Fatalf("live activity = %+v", res)
	}
	r = apns.requests()[1]
	if r.Header.Get("apns-topic") != DefaultTopic+".push-type.liveactivity" || r.Header.Get("apns-push-type") != "liveactivity" ||
		r.Header.Get("apns-priority") != "5" || r.Header.Get("apns-collapse-id") != "" {
		t.Fatalf("live activity headers = %v", r.Header)
	}
}

func TestProviderTokenLife(t *testing.T) {
	t.Parallel()
	key, _, priv := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	now := time.Unix(1762781400, 0)
	s.now = func() time.Time { return now }
	send := func() Result { return s.Send(context.Background(), testRequest()) }
	send()
	now = now.Add(49 * time.Minute)
	send()
	got := apns.requests()
	if got[0].Bearer != got[1].Bearer {
		t.Fatal("a new provider token before 50 minutes")
	}
	now = now.Add(2 * time.Minute)
	send()
	got = apns.requests()
	if got[2].Bearer == got[1].Bearer {
		t.Fatal("the provider token was used past 50 minutes")
	}
	if _, _, iat := claims(t, got[2].Bearer, &priv.PublicKey); iat != now.Unix() {
		t.Fatalf("iat %d, want %d", iat, now.Unix())
	}

	// Expired at 5 minutes old: Apple would refuse a new token, so the
	// same one is tried once more and the result is the key's.
	expired := func(int, sent) (int, string) { return http.StatusForbidden, "ExpiredProviderToken" }
	apns.answers(expired)
	now = now.Add(5 * time.Minute)
	if res := send(); res.Outcome != KeyRefused || res.Reason != "ExpiredProviderToken" {
		t.Fatalf("result = %+v", res)
	}
	got = apns.requests()
	if len(got) != 5 || got[3].Bearer != got[2].Bearer || got[4].Bearer != got[2].Bearer {
		t.Fatalf("%d requests; a token younger than 20 minutes was replaced", len(got))
	}
	// At 25 minutes old the second try has a new token and passes.
	now = now.Add(20 * time.Minute)
	apns.answers(func(n int, s sent) (int, string) {
		if s.Bearer == got[2].Bearer {
			return expired(n, s)
		}
		return http.StatusOK, ""
	})
	if res := send(); res.Outcome != Sent {
		t.Fatalf("after a new token = %+v", res)
	}
}

func TestAnswerClasses(t *testing.T) {
	t.Parallel()
	key, _, _ := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	for _, c := range []struct {
		status int
		reason string
		want   Outcome
	}{
		{200, "", Sent},
		{400, "BadDeviceToken", TokenGone},
		{400, "DeviceTokenNotForTopic", TokenGone},
		{400, "BadCollapseId", Refused},
		{400, "PayloadEmpty", Refused},
		{403, "InvalidProviderToken", KeyRefused},
		{403, "BadCertificateEnvironment", KeyRefused},
		{404, "BadPath", Refused},
		{410, "Unregistered", TokenGone},
		{413, "PayloadTooLarge", Refused},
		{429, "TooManyRequests", Retry},
		{500, "InternalServerError", Retry},
		{503, "ServiceUnavailable", Retry},
		{503, "", Retry},
		{301, "", Retry},
		{302, "", Retry},
		{307, "", Retry},
	} {
		apns.answers(func(int, sent) (int, string) { return c.status, c.reason })
		res := s.Send(context.Background(), testRequest())
		if res.Outcome != c.want || res.Status != c.status || res.Reason != c.reason {
			t.Fatalf("%d %s = %+v, want outcome %d", c.status, c.reason, res, c.want)
		}
	}
	// A reason outside Apple's list is not kept, whatever its form.
	for _, reason := range []string{"see https://example.com/?token=abc", "SomethingNew", "abcdef"} {
		apns.answers(func(int, sent) (int, string) { return 400, reason })
		if res := s.Send(context.Background(), testRequest()); res.Reason != "" || res.Outcome != Refused || res.Describe() != "Apple answered 400 without a known reason" {
			t.Fatalf("reason %q = %+v", reason, res)
		}
	}
	// What cannot be a request is refused before any send.
	before := len(apns.requests())
	for _, bad := range []func(*Request){
		func(r *Request) { r.Token = redact.NewSecret("not-hex") },
		func(r *Request) { r.Token = redact.Secret{} },
		func(r *Request) { r.Env = "staging" },
		func(r *Request) { r.Payload = make([]byte, MaxPayload+1) },
	} {
		req := testRequest()
		bad(&req)
		if res := s.Send(context.Background(), req); res.Outcome != Refused {
			t.Fatalf("a bad request = %+v", res)
		}
	}
	if len(apns.requests()) != before {
		t.Fatal("a bad request was sent")
	}
}

func TestSendWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	key, pemBytes, priv := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	apns.hold = make(chan struct{})
	defer close(apns.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	// The fake answers only when the test ends, so a result at all shows
	// that the context's deadline ended the send; no clock is compared.
	res := s.Send(ctx, testRequest())
	if res.Outcome != Retry || res.Status != 0 || res.Cause == "" || ctx.Err() == nil {
		t.Fatalf("a held send = %+v, context %v", res, ctx.Err())
	}
	// A host that refuses the connection.
	dead := apns.sender(key)
	dead.hosts = map[string]string{task.PushProduction: "https://127.0.0.1:1"}
	res2 := dead.Send(context.Background(), testRequest())
	if res2.Outcome != Retry || res2.Cause == "" {
		t.Fatalf("a refused connection = %+v", res2)
	}
	hidden := append(secrets(t, pemBytes, priv), deviceToken(1).Reveal(), "/3/device", "127.0.0.1")
	for _, r := range apns.requests() {
		hidden = append(hidden, r.Bearer, strings.Split(r.Bearer, ".")[2])
	}
	for _, r := range []Result{res, res2} {
		raw, _ := json.Marshal(r)
		for _, out := range []string{r.Describe(), fmt.Sprintf("%+v", r), string(raw)} {
			for _, h := range hidden {
				if strings.Contains(out, h) {
					t.Fatalf("%q is in %q", h, out)
				}
			}
		}
	}
}

// The redirect's destination answers 200.
func TestRedirectIsNotSent(t *testing.T) {
	t.Parallel()
	key, _, _ := mustKey(t)
	apns := newFakeAPNs(t)
	var mu sync.Mutex
	var methods []string
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer elsewhere.Close()
	redirecting := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		http.Redirect(w, r, elsewhere.URL+"/ok", http.StatusFound)
	}))
	redirecting.EnableHTTP2 = true
	redirecting.StartTLS()
	defer redirecting.Close()
	s := NewSender(key)
	defer s.Close()
	// The production client's own redirect policy, with a transport that
	// trusts the test servers.
	transport := redirecting.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.InsecureSkipVerify = true
	s.client.Transport = transport
	s.hosts = map[string]string{task.PushProduction: redirecting.URL}
	res := s.Send(context.Background(), testRequest())
	mu.Lock()
	defer mu.Unlock()
	if res.Outcome != Retry || res.Status != http.StatusFound || len(methods) != 1 || methods[0] != http.MethodPost {
		t.Fatalf("a redirect: %+v, requests %v", res, methods)
	}
	if len(apns.requests()) != 0 {
		t.Fatal("the fake Apple got a request")
	}
}

// The answer reflects the request's device token as its apns-id and
// its reason.
func TestAnswerCannotReflectTheToken(t *testing.T) {
	t.Parallel()
	key, _, _ := mustKey(t)
	apns := newFakeAPNs(t)
	s := apns.sender(key)
	// A token of letters only passes a "plain word" check, and any token
	// passes a character-class check of an id.
	req := testRequest()
	req.Token = redact.NewSecret(strings.Repeat("abcdef", 11)[:64])
	apns.id = req.Token.Reveal()
	apns.answers(func(_ int, s sent) (int, string) { return http.StatusServiceUnavailable, s.Token })
	res := s.Send(context.Background(), req)
	raw, _ := json.Marshal(res)
	for _, out := range []string{res.Reason, res.APNsID, res.Describe(), fmt.Sprintf("%+v %#v", res, res), string(raw)} {
		if strings.Contains(out, req.Token.Reveal()) {
			t.Fatalf("the reflected token is in %q", out)
		}
	}
	if res.Outcome != Retry || res.Status != 503 || res.Reason != "" || res.APNsID != "" {
		t.Fatalf("result = %+v", res)
	}
	// Each form that is not a UUID is dropped; a UUID is kept.
	for id, kept := range map[string]bool{testAPNsID: true, strings.ToUpper(testAPNsID): true, "0f8fad5bd9cb469fa16570867728950e": false,
		testAPNsID + "0": false, "not-an-id": false, "": false} {
		apns.id = id
		if id == "" {
			apns.id = " "
		}
		if res := s.Send(context.Background(), testRequest()); (res.APNsID != "") != kept {
			t.Fatalf("apns-id %q: kept %q", id, res.APNsID)
		}
	}
}
