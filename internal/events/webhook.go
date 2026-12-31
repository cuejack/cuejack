package events

// Webhook delivery (the spec's "Webhook-Based Delivery"): events/subscribe
// and events/unsubscribe on the remote endpoint, the callback's
// verification, one signed POST per event, and the terminated envelope.
// The core keeps the subscription and retries (remote-channels.md); this
// file alone knows the wire.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/task"
)

const (
	// defaultLifetime is a subscription's lifetime without ttlMs, and the
	// longest granted; a request for no expiry gets it too.
	defaultLifetime = 7 * 24 * time.Hour
	// minLifetime is the shortest granted, so a client does not refresh
	// too often.
	minLifetime = time.Hour
	// rotation is how long a replaced secret still signs.
	rotation = 10 * time.Minute
	// verifiedFor is how long a verified callback URL stays verified for
	// its grant, so a refresh does not challenge it again.
	verifiedFor = time.Hour
	maxResponse = 64 << 10
	// requestTimeout bounds a verification; a push has the core's bound.
	requestTimeout = 10 * time.Second
	// challenges is how many verification requests one destination host
	// gets in a challengeWindow.
	challenges      = 10
	challengeWindow = time.Minute
)

// Webhook delivers events to subscribers' callbacks. One serves the remote
// endpoint's subscriptions and the pusher's POSTs.
type Webhook struct {
	http safehttp.Client

	mu       sync.Mutex
	verified map[string]time.Time
	// challenged counts the verification requests of each destination
	// host in its current window.
	challenged map[string]window
}

type window struct {
	start time.Time
	n     int
}

// NewWebhook is webhook delivery with its HTTP client: the environment
// proxy and the system roots in production, a test's own in tests.
func NewWebhook(c safehttp.Client) *Webhook {
	return &Webhook{http: c, verified: map[string]time.Time{}, challenged: map[string]window{}}
}

// Subscription is one joined handle's webhook subscription, as the ledger
// keeps it.
type Subscription struct {
	// ID is the subscription's identity (SubscriptionID); a repeat with the
	// same id refreshes it.
	ID     string
	Grant  string
	Handle string
	// Target is this file's own record: where and how to POST.
	Target  json.RawMessage
	Expires time.Time
	// LastPush is when a POST last reached the target; zero for never.
	LastPush time.Time
}

// SubscriptionOf is a ledger subscription as the webhook sees it.
func SubscriptionOf(s task.Subscription) Subscription {
	expires, _ := time.Parse(time.RFC3339Nano, s.ExpiresAt)
	last, _ := time.Parse(time.RFC3339Nano, s.LastPushAt)
	return Subscription{ID: s.ID, Grant: s.Grant, Handle: task.HandleOf(s.Originator), Target: s.Target, Expires: expires, LastPush: last}
}

// Host is the core bound to the remote caller's grant, as the webhook
// methods see it. Its errors are *Error, ready to return, but a refused
// handle (*Refused).
type Host interface {
	// Grant is the caller's grant.
	Grant() string
	// CheckHandle checks that handle is an active handle of the grant; else
	// *Refused.
	CheckHandle(ctx context.Context, handle string) error
	// Subscription returns the grant's subscription id; ErrNoSubscription
	// when it has none.
	Subscription(ctx context.Context, id string) (Subscription, error)
	// Subscribe stores s for its handle (one per handle: another id
	// replaces the handle's subscription), or refreshes it. Its fence
	// checks the handle again in the write: *Refused.
	Subscribe(ctx context.Context, s Subscription) (Subscription, error)
	// Unsubscribe ends the grant's subscription id, if it has one.
	Unsubscribe(ctx context.Context, id string) error
}

// ErrNoSubscription: the grant has no subscription of that id.
var ErrNoSubscription = errors.New("no such subscription")

// Push is one digest for a subscription. At is when the digest was made.
type Push struct {
	Subscription Subscription
	DigestID     string
	Text         string
	At           time.Time
}

// webhookShape is the remote endpoint's: the arguments name a joined
// handle.
var webhookShape = Shape{Handle: true}

// target is what the ledger keeps of a subscription for this plugin.
type target struct {
	URL       string `json:"url"`
	Secret    string `json:"secret"`
	OldSecret string `json:"oldSecret,omitempty"`
	OldUntil  string `json:"oldUntil,omitempty"`
}

// subscribeParams are the params events/subscribe and
// events/unsubscribe share, each read by its exact name; other members
// (cursor and maxAgeMs, which a webhook does not read, and _meta) are
// ignored. A case variant such as "URL" is such another member.
type subscribeParams struct {
	Name      string
	Arguments json.RawMessage
	Delivery  struct {
		Mode     json.RawMessage
		ModeSent bool
		URL      string
		Secret   string
	}
	TTL json.RawMessage
}

// readSubscribe reads raw as subscribeParams: one unambiguous object
// (Object), and delivery an object or null.
func readSubscribe(raw json.RawMessage) (subscribeParams, bool) {
	var p subscribeParams
	m, err := Object(raw)
	if err != nil {
		return p, false
	}
	var d map[string]json.RawMessage
	ok := json.Unmarshal(orNull(m["name"]), &p.Name) == nil && json.Unmarshal(orNull(m["delivery"]), &d) == nil
	p.Arguments, p.TTL = m["arguments"], m["ttlMs"]
	p.Delivery.Mode, p.Delivery.ModeSent = d["mode"]
	ok = ok && json.Unmarshal(orNull(d["url"]), &p.Delivery.URL) == nil && json.Unmarshal(orNull(d["secret"]), &p.Delivery.Secret) == nil
	return p, ok
}

// orNull is raw, or null when the member was absent.
func orNull(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return json.RawMessage("null")
	}
	return raw
}

// identity checks the event, arguments and delivery that subscribe and
// unsubscribe share, and returns the handle and the subscription's id.
// Subscribe must name the webhook mode; unsubscribe may leave it out.
func identity(grant string, p subscribeParams, needMode bool) (handle, id string, _ *Error) {
	if p.Name != EventName {
		return "", "", unknownEvent(p.Name)
	}
	args, canonical, err := webhookShape.ParseArguments(p.Arguments)
	if err != nil {
		return "", "", invalidParams(err.Error())
	}
	var mode string
	sent := p.Delivery.ModeSent
	switch {
	case !sent && needMode,
		sent && (json.Unmarshal(p.Delivery.Mode, &mode) != nil || mode == ""):
		return "", "", invalidParams("delivery.mode must be webhook")
	case sent && mode != "webhook":
		return "", "", rpcError(CodeUnsupported, "Unsupported: delivery mode "+strconv.Quote(mode)+"; events/subscribe takes webhook only",
			map[string]string{"feature": "deliveryMode", "value": mode})
	}
	if err := CheckURL(p.Delivery.URL); err != nil {
		return "", "", invalidParams(err.Error())
	}
	return args.Handle, SubscriptionID(grant, p.Delivery.URL, p.Name, canonical), nil
}

// subscribe checks the request, the handle's grant and the callback, in
// that order, then stores the subscription or refreshes it.
// Subscribe serves events/subscribe for host's caller.
func (p *Webhook) Subscribe(ctx context.Context, host Host, raw json.RawMessage) (map[string]any, *Error) {
	in, ok := readSubscribe(raw)
	if !ok {
		return nil, invalidParams("events/subscribe takes name, arguments and delivery")
	}
	handle, id, rpcErr := identity(host.Grant(), in, true)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if _, err := ParseSecret(in.Delivery.Secret); err != nil {
		return nil, invalidParams(err.Error())
	}
	lifetime, rpcErr := grantLifetime(in.TTL)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if err := Forbidden(host.CheckHandle(ctx, handle)); err != nil {
		return nil, err
	}
	t := target{URL: in.Delivery.URL, Secret: in.Delivery.Secret}
	old, err := host.Subscription(ctx, id)
	switch {
	case errors.Is(err, ErrNoSubscription):
	case err != nil:
		return nil, AsError(err)
	default:
		var was target
		_ = json.Unmarshal(old.Target, &was)
		t.OldSecret, t.OldUntil = was.OldSecret, was.OldUntil
		if was.Secret != t.Secret {
			// A replaced secret signs too while the rotation lasts.
			t.OldSecret, t.OldUntil = was.Secret, task.Stamp(time.Now().Add(rotation))
		}
	}
	if err := p.verify(ctx, host.Grant(), id, t); err != nil {
		var v *verifyError
		switch {
		case errors.Is(err, errChallengeLimit):
			return nil, rpcError(CodeResourceExhausted, "ResourceExhausted: too many callback verifications to this host; try again in a minute",
				map[string]string{"limit": "verifications"})
		case !errors.As(err, &v):
			return nil, &Error{Code: CodeInternal, Message: "internal error: the callback was not verified"}
		}
		return nil, rpcError(CodeCallbackEndpoint, "CallbackEndpointError: the callback was not verified: "+v.reason, map[string]string{"reason": v.reason})
	}
	record, _ := json.Marshal(t)
	stored, err := host.Subscribe(ctx, Subscription{ID: id, Handle: handle, Target: record, Expires: time.Now().Add(lifetime)})
	if err != nil {
		// The handle may have left since its check.
		return nil, Forbidden(err)
	}
	return map[string]any{"id": stored.ID, "refreshBefore": stored.Expires.UTC().Format(time.RFC3339), "cursor": nil, "truncated": false}, nil
}

// grantLifetime is the lifetime granted for a ttlMs suggestion: absent or
// null is the default (no expiry is never granted); an integer is clamped
// in milliseconds to minLifetime..defaultLifetime, never refused (the
// spec's "Subscription TTL"); anything else is not an integer.
func grantLifetime(raw json.RawMessage) (time.Duration, *Error) {
	ttl := string(bytes.TrimSpace(raw))
	if ttl == "" || ttl == "null" {
		return defaultLifetime, nil
	}
	if !integer.MatchString(ttl) {
		return 0, invalidParams("ttlMs must be an integer number of milliseconds or null")
	}
	lo, hi := minLifetime.Milliseconds(), defaultLifetime.Milliseconds()
	ms, err := strconv.ParseInt(ttl, 10, 64)
	switch {
	case err != nil && ttl[0] == '-', err == nil && ms < lo:
		ms = lo // below the floor, or below int64
	case err != nil, ms > hi:
		ms = hi // above the grant, or above int64
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// integer is a JSON integer literal.
var integer = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// Unsubscribe serves events/unsubscribe: it ends the caller's subscription
// with the key of the request. No such subscription is NotFound (the
// spec's "Error Handling").
func (p *Webhook) Unsubscribe(ctx context.Context, host Host, raw json.RawMessage) (map[string]any, *Error) {
	in, ok := readSubscribe(raw)
	if !ok {
		return nil, invalidParams("events/unsubscribe takes name, arguments and delivery")
	}
	_, id, rpcErr := identity(host.Grant(), in, false)
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch _, err := host.Subscription(ctx, id); {
	case errors.Is(err, ErrNoSubscription):
		return nil, rpcError(CodeNotFound, "NotFound: no subscription has this event, arguments and delivery.url", map[string]string{"kind": "subscription"})
	case err != nil:
		return nil, AsError(err)
	}
	if err := host.Unsubscribe(ctx, id); err != nil {
		return nil, AsError(err)
	}
	return map[string]any{}, nil
}

// Push sends one digest as one signed event. The target's 2xx is the
// receipt; 410 and 413 refuse this event for good, and the subscription
// stays; any other answer or a failed request may pass (the
// spec's "Webhook event delivery").
//
// nil is the receipt; an error wrapping harness.ErrRejected proves the
// target never takes the event (it is not tried again); any other error may
// pass, and it is tried again under the same digest id.
func (p *Webhook) Push(ctx context.Context, push Push) error {
	body, err := eventBody(push.DigestID, push.Subscription.Handle, push.Text, push.At)
	if err != nil {
		return fmt.Errorf("%v: %w", err, harness.ErrRejected)
	}
	if len(body) > MaxBody {
		return fmt.Errorf("the event exceeds %d bytes: %w", MaxBody, harness.ErrRejected)
	}
	return p.send(ctx, push.Subscription, MessageID(push.Subscription.ID, push.DigestID), body)
}

// Terminate tells the subscriber that its subscription ended for good,
// with reason (the spec's "Subscription Termination", SHOULD): one signed
// terminated envelope, answered as an event is (Push). Its webhook-id is
// messageID, a control body's msg_terminated_ and a random suffix (the
// spec's "Signature scheme"), which the ledger made once so every attempt
// sends the same one.
func (p *Webhook) Terminate(ctx context.Context, sub Subscription, messageID, reason string) error {
	if !terminatedID.MatchString(messageID) {
		return fmt.Errorf("the terminated envelope has no msg_terminated_ id: %w", harness.ErrRejected)
	}
	body, err := terminatedBody(reason)
	if err != nil {
		return fmt.Errorf("%v: %w", err, harness.ErrRejected)
	}
	return p.send(ctx, sub, messageID, body)
}

// terminatedID is a terminated envelope's webhook-id.
var terminatedID = regexp.MustCompile(`^msg_terminated_[0-9a-f]{32}$`)

// send POSTs body as message id to the subscription's target. The status
// decides, whatever the answer's body (a too large one too): only a request
// without an answer is its error.
func (p *Webhook) send(ctx context.Context, sub Subscription, id string, body []byte) error {
	var t target
	if err := json.Unmarshal(sub.Target, &t); err != nil {
		return fmt.Errorf("the subscription's target does not read: %w", harness.ErrRejected)
	}
	resp, err := p.post(ctx, sub.ID, t, id, body, maxResponse)
	switch {
	case resp.Status == 0:
		return err
	case resp.Status/100 == 2:
		return nil
	case resp.Status == http.StatusGone, resp.Status == http.StatusRequestEntityTooLarge:
		return fmt.Errorf("HTTP %d: %w", resp.Status, harness.ErrRejected)
	}
	return fmt.Errorf("HTTP %d", resp.Status)
}

// post sends one POST of body to the target, signed now with its secrets. No
// error names the URL, which can be a capability: a failed request is a
// *safehttp.Error, its class only.
func (p *Webhook) post(ctx context.Context, sub string, t target, id string, body []byte, limit int64) (safehttp.Response, error) {
	keys, err := t.keys()
	if err != nil {
		return safehttp.Response{}, fmt.Errorf("%v: %w", err, harness.ErrRejected)
	}
	// The parse error would quote the URL.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		return safehttp.Response{}, fmt.Errorf("the target URL does not parse: %w", harness.ErrRejected)
	}
	now := time.Now()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerID, id)
	req.Header.Set(headerTimestamp, fmt.Sprint(now.Unix()))
	req.Header.Set(headerSignature, Sign(keys, id, now, body))
	req.Header.Set(headerSubscription, sub)
	timeout := requestTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	return p.http.Do(req, timeout, limit)
}

// keys are the target's secret and, while its rotation lasts, the one it
// replaced.
func (t target) keys() ([][]byte, error) {
	key, err := ParseSecret(t.Secret)
	if err != nil {
		return nil, err
	}
	keys := [][]byte{key}
	if t.OldSecret != "" && t.OldUntil > task.Stamp(time.Now()) {
		if old, err := ParseSecret(t.OldSecret); err == nil {
			keys = append(keys, old)
		}
	}
	return keys, nil
}

// verifyError is a failed callback verification: its reason, one of the
// extension's lastError categories. It keeps no request error's text,
// which names the URL, and no status or body of the answer.
type verifyError struct{ reason string }

func (e *verifyError) Error() string { return e.reason }

// errChallengeLimit: the destination host had its verification requests
// for the window.
var errChallengeLimit = errors.New("too many verifications to the host")

// verify challenges a callback URL before a subscription is stored: a
// signed verification request with a fresh single-use challenge, which a
// 2xx answer must echo. A URL verified for the same grant within the hour
// is not challenged again; one destination host gets at most `challenges`
// verification requests a minute.
func (p *Webhook) verify(ctx context.Context, grant, id string, t target) error {
	key := grant + "\n" + t.URL
	u, _ := url.Parse(t.URL) // CheckURL parsed it
	dest := safehttp.Host(u.Hostname())
	now := time.Now()
	p.mu.Lock()
	until, ok := p.verified[key]
	if ok && now.Before(until) {
		p.mu.Unlock()
		return nil
	}
	w := p.challenged[dest]
	if now.Sub(w.start) >= challengeWindow {
		// A soft bound: a full table starts again empty.
		if len(p.challenged) >= 1024 {
			p.challenged = map[string]window{}
		}
		w = window{start: now}
	}
	if w.n >= challenges {
		p.mu.Unlock()
		return errChallengeLimit
	}
	w.n++
	p.challenged[dest] = w
	p.mu.Unlock()
	b := make([]byte, 40)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	// The message id and the challenge are separate random values.
	challenge := hex.EncodeToString(b[:24])
	body, _ := json.Marshal(map[string]string{"type": "verification", "challenge": challenge})
	resp, err := p.post(ctx, id, t, "msg_verification_"+hex.EncodeToString(b[24:]), body, maxResponse)
	var failed *safehttp.Error
	switch {
	case resp.Status/100 == 5:
		return &verifyError{reason: "http_5xx"}
	case resp.Status != 0 && resp.Status/100 != 2:
		return &verifyError{reason: "http_4xx"}
	case resp.Status != 0 && err != nil:
		// A 2xx whose body did not read (too large, broken): no echo.
		return &verifyError{reason: "challenge_failed"}
	case errors.As(err, &failed) && failed.Class == safehttp.TLSFailed:
		return &verifyError{reason: "tls_error"}
	case errors.As(err, &failed) && failed.Class == safehttp.Timeout, errors.Is(err, context.DeadlineExceeded):
		return &verifyError{reason: "timeout"}
	case err != nil:
		// A destination that is not public is refused as one that
		// refuses: the categories have no other word for it.
		return &verifyError{reason: "connection_refused"}
	}
	var answer struct {
		Challenge string `json:"challenge"`
	}
	if json.Unmarshal(resp.Body, &answer) != nil || subtle.ConstantTimeCompare([]byte(answer.Challenge), []byte(challenge)) != 1 {
		return &verifyError{reason: "challenge_failed"}
	}
	p.mu.Lock()
	if len(p.verified) >= 1024 {
		p.verified = map[string]time.Time{}
	}
	p.verified[key] = time.Now().Add(verifiedFor)
	p.mu.Unlock()
	return nil
}
