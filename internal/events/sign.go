package events

// Webhook delivery's signing (the spec's "Webhook security"): a
// subscription's identity, its Standard Webhooks secret and signature, the
// message id and the bodies.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ParseSecret reads a Standard Webhooks secret: "whsec_" and base64 of 24
// to 64 bytes.
func ParseSecret(s string) ([]byte, error) {
	rest, ok := strings.CutPrefix(s, "whsec_")
	key, err := base64.StdEncoding.DecodeString(rest)
	if !ok || err != nil || len(key) < 24 || len(key) > 64 {
		return nil, errors.New("delivery.secret must be whsec_ and the base64 of 24 to 64 bytes")
	}
	return key, nil
}

// CheckURL checks a callback URL's form: absolute https, no user part, no
// fragment, at most 2048 bytes. Its host is checked by safehttp at each
// request.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("delivery.url must be an absolute https URL")
	}
	return nil
}

// SubscriptionID is a subscription's deterministic identity: the
// principal (the grant), the callback URL, the event name and the
// canonical arguments.
func SubscriptionID(grant, callback, name, canonical string) string {
	h := sha256.New()
	for _, part := range []string{grant, callback, name, canonical} {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{':'})
		h.Write([]byte(part))
	}
	return "sub_" + hex.EncodeToString(h.Sum(nil))[:32]
}

// Sign is the Standard Webhooks signature header value of body sent as
// message id at ts: "v1,<base64 HMAC-SHA256>" for each key, space-separated
// (two keys while a rotation lasts).
func Sign(keys [][]byte, id string, ts time.Time, body []byte) string {
	sigs := make([]string, 0, len(keys))
	for _, key := range keys {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(id + "." + strconv.FormatInt(ts.Unix(), 10) + "."))
		mac.Write(body)
		sigs = append(sigs, "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	return strings.Join(sigs, " ")
}

// MessageID is the webhook-id of one event on one subscription: "msg_" and
// 128 bits of the SHA-256 of the subscription id and the digest id. It is
// header-safe; the same message on a retry, or after a restart, has the
// same id; the same digest on another subscription has another one; it is
// never the event id. That meets each purpose the spec's "Signature
// scheme" gives for not deriving it from the event id: our event id is
// our own digest id, not upstream data.
func MessageID(subscription, digest string) string {
	h := sha256.New()
	for _, part := range []string{"webhook-id", subscription, digest} {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{':'})
		h.Write([]byte(part))
	}
	return "msg_" + hex.EncodeToString(h.Sum(nil))[:32]
}

// The request headers of a signed POST.
const (
	headerID           = "webhook-id"
	headerTimestamp    = "webhook-timestamp"
	headerSignature    = "webhook-signature"
	headerSubscription = "X-MCP-Subscription-Id"
)

// Occurrence is one event (the spec's EventOccurrence): one digest of the
// caller's notices. Handle is set where the event's arguments name one.
// Cursor is the position after it, nil where the mode has none.
func Occurrence(digestID, handle, text string, at time.Time, cursor any) map[string]any {
	data := map[string]string{"digestId": digestID, "text": text}
	if handle != "" {
		data["handle"] = handle
	}
	return map[string]any{
		"eventId":   digestID,
		"name":      EventName,
		"timestamp": at.UTC().Format(time.RFC3339),
		"data":      data,
		"cursor":    cursor,
	}
}

// eventBody is one webhook event: the digest of the handle's notices. A
// webhook event has no cursor: its receipt is its 2xx.
func eventBody(digestID, handle, text string, at time.Time) ([]byte, error) {
	return json.Marshal(Occurrence(digestID, handle, text, at, nil))
}

// terminatedBody is the control body that tells a subscriber its
// subscription ended for good (the spec's "Subscription Termination"):
// Forbidden, with why.
func terminatedBody(reason string) ([]byte, error) {
	return json.Marshal(map[string]any{"type": "terminated",
		"error": map[string]any{"code": CodeForbidden, "message": "Forbidden", "data": map[string]string{"reason": reason}}})
}
