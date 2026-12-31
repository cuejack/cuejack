package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

const (
	// SendTimeout bounds one send, from the connect to Apple's answer.
	SendTimeout = 10 * time.Second
	// tokenLife is how long one provider token is used. Apple refuses one
	// older than 60 minutes.
	tokenLife = 50 * time.Minute
	// tokenFloor is the least age of a provider token before a refusal
	// makes a new one: Apple refuses updates more often than every 20
	// minutes.
	tokenFloor = 20 * time.Minute
	// MaxPayload is Apple's bound of a notification payload.
	MaxPayload = 4096
	// maxAnswer bounds what is read of Apple's answer.
	maxAnswer = 4 << 10
)

// APNs hosts by environment.
var apnsHosts = map[string]string{
	task.PushProduction: "https://api.push.apple.com",
	task.PushSandbox:    "https://api.sandbox.push.apple.com",
}

// Push types (the apns-push-type header).
const (
	TypeAlert        = "alert"
	TypeLiveActivity = "liveactivity"
)

// Request is one notification for one device token. The sender adds the
// topic and the provider token.
type Request struct {
	// Token is the device token, a secret by type.
	Token redact.Secret
	Env   string
	// Type is TypeAlert or TypeLiveActivity; the Live Activity type uses
	// the topic with its suffix.
	Type string
	// Priority is 10 (now) or 5 (may wait).
	Priority int
	// CollapseID, when set, makes a resend replace the shown notification.
	CollapseID string
	// Expiration is when Apple stops trying to deliver it.
	Expiration time.Time
	Payload    []byte
}

// Outcome is what a send means for its row.
type Outcome int

const (
	// Sent: Apple took it.
	Sent Outcome = iota
	// Retry: no answer, or one that a later try can change (429, 5xx).
	Retry
	// Refused: Apple refused this notification for good.
	Refused
	// TokenGone: the device token is not valid any more; it is deleted.
	TokenGone
	// KeyRefused: Apple refused the provider token. Nothing is wrong with
	// the notification; a later try after the key is fixed can pass.
	KeyRefused
)

// Result is Apple's answer to one send, as typed data. An answer is not
// trusted text: Reason is "" or one of Apple's documented
// reason codes (reasons), never a word the answer chose freely, and
// APNsID is "" or a UUID in its canonical form, so neither can carry the
// request's device token or any other text back into a log, the health
// or a row. Cause, for a send without an answer, is the error's class in
// fixed words (redact.Cause).
type Result struct {
	Outcome Outcome
	Status  int
	Reason  string
	APNsID  string
	Cause   string
}

// reasons are the reason codes of Apple's APNs provider API. A reason
// outside the list is not kept.
var reasons = map[string]bool{
	"BadCollapseId": true, "BadDeviceToken": true, "BadExpirationDate": true, "BadMessageId": true, "BadPriority": true, "BadTopic": true,
	"DeviceTokenNotForTopic": true, "DuplicateHeaders": true, "IdleTimeout": true, "InvalidPushType": true, "MissingDeviceToken": true,
	"MissingTopic": true, "PayloadEmpty": true, "TopicDisallowed": true, "BadCertificate": true, "BadCertificateEnvironment": true,
	"ExpiredProviderToken": true, "Forbidden": true, "InvalidProviderToken": true, "MissingProviderToken": true, "UnrelatedKeyIdInToken": true,
	"BadEnvironmentKeyIdInToken": true, "BadPath": true, "MethodNotAllowed": true, "ExpiredToken": true, "Unregistered": true,
	"PayloadTooLarge": true, "TooManyProviderTokenUpdates": true, "TooManyRequests": true, "InternalServerError": true,
	"ServiceUnavailable": true, "Shutdown": true,
}

// apnsIDForm is an apns-id: a UUID, 8-4-4-4-12 hex digits.
var apnsIDForm = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// Sender sends notifications to APNs with one key.
type Sender struct {
	key    *Key
	client *http.Client
	hosts  map[string]string
	now    func() time.Time

	mu sync.Mutex
	// bearer is the provider token in use, a secret by type: a Sender
	// formatted by value or by pointer shows none of it.
	bearer   redact.Secret
	signedAt time.Time
}

// NewSender makes the sender of key against Apple's hosts.
func NewSender(key *Key) *Sender {
	return &Sender{key: key, hosts: apnsHosts, now: time.Now, client: &http.Client{CheckRedirect: noRedirect, Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   SendTimeout,
		ResponseHeaderTimeout: SendTimeout,
		IdleConnTimeout:       5 * time.Minute,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       2,
	}}}
}

// noRedirect makes the client follow no redirect: only the
// answer to the POST itself is an answer about the notification. A
// followed redirect would be a GET whose 200 says nothing about it.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Key is the sender's key.
func (s *Sender) Key() *Key { return s.key }

// Close drops the sender's idle connections.
func (s *Sender) Close() { s.client.CloseIdleConnections() }

// token is the provider token (a JWT, ES256): the one in use while it is
// younger than tokenLife, else a new one. fresh asks for a new one, which
// is made only when the one in use is older than tokenFloor.
func (s *Sender) token(fresh bool) (redact.Secret, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := s.now()
	age := at.Sub(s.signedAt)
	if !s.bearer.Empty() && age < tokenLife && !(fresh && age >= tokenFloor) {
		return s.bearer, nil
	}
	signed, err := sign(s.key, at)
	if err != nil {
		return redact.Secret{}, err
	}
	s.bearer, s.signedAt = redact.NewSecret(signed), at
	return s.bearer, nil
}

// sign makes the provider token of key at at: header alg ES256 and kid,
// claims iss (the team) and iat, and the signature as r and s, 32 bytes
// each.
func sign(key *Key, at time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": key.id})
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{key.team, at.Unix()})
	unsigned := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	r, sv, err := ecdsa.Sign(rand.Reader, key.priv, sum[:])
	if err != nil {
		return "", redact.Fixed("the provider token could not be signed")
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return unsigned + "." + enc.EncodeToString(sig), nil
}

// Send sends one notification within SendTimeout and classifies Apple's
// answer. It never returns an error: a send without an answer is Retry
// with its Cause.
func (s *Sender) Send(ctx context.Context, req Request) Result {
	ctx, cancel := context.WithTimeout(ctx, SendTimeout)
	defer cancel()
	res := s.send(ctx, req, false)
	// An expired provider token is this sender's own state: one more try
	// with a new token, when Apple allows a new one.
	if res.Status == http.StatusForbidden && res.Reason == "ExpiredProviderToken" {
		res = s.send(ctx, req, true)
	}
	return res
}

func (s *Sender) send(ctx context.Context, req Request, fresh bool) Result {
	host, ok := s.hosts[req.Env]
	if !ok || !task.PushToken(req.Token.Reveal()) {
		return Result{Outcome: Refused, Reason: "BadRequest"}
	}
	if len(req.Payload) > MaxPayload {
		return Result{Outcome: Refused, Reason: "PayloadTooLarge"}
	}
	bearer, err := s.token(fresh)
	if err != nil {
		return Result{Outcome: KeyRefused, Reason: "NotSigned", Cause: redact.Cause(err)}
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+req.Token.Reveal(), bytes.NewReader(req.Payload))
	if err != nil {
		return Result{Outcome: Refused, Reason: "BadRequest"}
	}
	topic := s.key.topic
	if req.Type == TypeLiveActivity {
		topic += ".push-type.liveactivity"
	}
	r.Header.Set("authorization", "bearer "+bearer.Reveal())
	r.Header.Set("apns-topic", topic)
	r.Header.Set("apns-push-type", req.Type)
	r.Header.Set("apns-priority", strconv.Itoa(req.Priority))
	if req.CollapseID != "" {
		r.Header.Set("apns-collapse-id", req.CollapseID)
	}
	if !req.Expiration.IsZero() {
		r.Header.Set("apns-expiration", strconv.FormatInt(req.Expiration.Unix(), 10))
	}
	r.Header.Set("content-type", "application/json")
	resp, err := s.client.Do(r)
	if err != nil {
		// The error's text holds the URL with the device token: only its
		// class is kept.
		return Result{Outcome: Retry, Reason: "NoAnswer", Cause: redact.Cause(err)}
	}
	defer resp.Body.Close()
	out := Result{Status: resp.StatusCode}
	if id := resp.Header.Get("apns-id"); apnsIDForm.MatchString(id) {
		out.APNsID = id
	}
	var answer struct {
		Reason string `json:"reason"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if json.Unmarshal(body, &answer) == nil && reasons[answer.Reason] {
		out.Reason = answer.Reason
	}
	out.Outcome = classify(out.Status, out.Reason)
	return out
}

// classify is what a status and reason mean for the row.
func classify(status int, reason string) Outcome {
	switch {
	case status == http.StatusOK:
		return Sent
	case status == http.StatusGone:
		return TokenGone
	case status == http.StatusBadRequest && (reason == "BadDeviceToken" || reason == "DeviceTokenNotForTopic"):
		return TokenGone
	case status == http.StatusForbidden:
		return KeyRefused
	case status == http.StatusTooManyRequests || status >= 500:
		return Retry
	case status >= 300 && status < 400:
		// A redirect is not Apple's answer about the notification; a
		// proxy on the path can give one. A later try can pass.
		return Retry
	}
	return Refused
}

// Describe is a result in one line of fixed words and codes, for a log
// line or a health field.
func (r Result) Describe() string {
	switch {
	case r.Outcome == Sent:
		return "sent"
	case r.Status == 0 && r.Cause != "":
		return "no answer from Apple (" + r.Cause + ")"
	case r.Status == 0 && r.Reason != "":
		// No request was made: the sender or the worker refused it.
		return "not sent (" + r.Reason + ")"
	case r.Reason != "":
		return fmt.Sprintf("Apple answered %d %s", r.Status, r.Reason)
	}
	return fmt.Sprintf("Apple answered %d without a known reason", r.Status)
}
