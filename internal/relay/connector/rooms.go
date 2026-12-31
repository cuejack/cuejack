package connector

import (
	"context"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// The room helper that tables and federation share: the host's keeper of
// one room socket and a player's dial. A room's secret is derived from the
// host's key and a label, never stored.

// roomDialTimeout bounds a host's WebSocket upgrade.
const roomDialTimeout = relay.HandshakeTimeout

// RoomSecret is the secret that opens a room's host socket: HMAC-SHA256
// under the host key's private key of label, base64url without padding.
func RoomSecret(key *relay.MacKey, label string) string {
	m := hmac.New(sha256.New, key.Private().Bytes())
	m.Write([]byte(label))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// RoomID is the room that a secret proves at the relay: the SHA-256
// (hex) of the secret's text.
func RoomID(secret string) string { return relay.CredentialHash(secret) }

// RoomURL is the URL players dial to reach a room at a relay.
func RoomURL(base, room string) string {
	return strings.TrimSuffix(base, "/") + "/v1/table/" + room
}

// RoomBackoff is the wait before the n-th reconnect in a row of a room's
// host socket or a player's link: 1 s doubling to 60 s, times 0.5 to 1.5.
func RoomBackoff(n int) time.Duration { return delay(n, rand.Float64()) }

// RoomError is the relay's refusal or close of a room socket: its HTTP
// status (0 for a close), its WebSocket close code (for a close; not in
// Error, for logs) and its reason.
type RoomError struct {
	Status int
	Code   int
	Reason string
}

func (e *RoomError) Error() string {
	why := e.Reason
	if why == "host away" {
		why = "the host is away (its Cuejack is not connected to the relay)"
	}
	if e.Status != 0 {
		return fmt.Sprintf("the relay refused (%d): %s", e.Status, why)
	}
	return "the relay closed the connection: " + why
}

// relayReasons are the reasons the relays give (relay/src, devrelay).
var relayReasons = map[string]bool{
	"host away": true, "room full": true, "frame rate limit": true, "frame too big": true,
	"socket age limit": true, "closed": true, "replaced": true, "room secret refused": true,
	"ingress secret refused": true, "too many open rooms from this address": true,
	"too many room opens from this address": true, "unknown path": true,
	"unknown socket": true, "method not allowed": true, "bad frame header": true, "binary frames only": true, "channel id in use": true,
	"frame of another kind or channel": true, "the first frame must be a client hello": true,
	"bad ingress frame": true,
}

// ReasonClass is a relay's refusal body or close reason as a log may
// show it: one of the relays' own reasons, else "other". The text is
// untrusted: the relay, or anything before it, sees the upgrade and its
// Authorization in plaintext and can reflect them.
func ReasonClass(reason string) string {
	if relayReasons[reason] {
		return reason
	}
	return "other"
}

// A Host keeps one room's host socket open: it dials the room with the
// secret of Label under Key, serves it with ServeRoom, and dials again
// after a drop with RoomBackoff, at least the relay's Retry-After (at most
// 15 minutes); a socket open for 60 s resets the backoff.
type Host struct {
	// Name starts the keeper's log lines ("table <id>", "federation").
	Name string
	// URL is the relay's base URL, read at each dial.
	URL func(context.Context) (string, error)
	// Key is the host key, read at each dial.
	Key func() (*relay.MacKey, error)
	// Label is the room secret's label.
	Label string
	// Room is how the socket is served; its Key is set at each dial.
	Room Room
	// Logf writes a log line; nil writes none.
	Logf func(format string, args ...any)
	// Now is the clock of the backoff's reset and of State; nil is the
	// wall clock.
	Now func() time.Time
	// State, when set, hears each change: connected, or the last error.
	State func(connected bool, err error)

	// wait replaces the backoff (tests).
	wait func(failures int) time.Duration
}

// hostPath is the host socket's path at a relay that id's secret opens.
func (h *Host) hostPath(id string) string {
	if h.Room.ingress != nil {
		return "/v1/ingress/" + id
	}
	return "/v1/table/" + id + "/host"
}

func (h *Host) now() time.Time {
	if h.Now == nil {
		return time.Now()
	}
	return h.Now()
}

func (h *Host) logf(format string, args ...any) {
	if h.Logf != nil {
		h.Logf(format, args...)
	}
}

// KeepRoom runs the room's host socket until ctx ends or the room's
// drain closes.
func KeepRoom(ctx context.Context, h Host) {
	if h.wait == nil {
		h.wait = RoomBackoff
	}
	// down: the outage has its line in the log.
	failures, down := 0, false
	for {
		started := h.now()
		// A wake during the dial or the wait cuts the wait.
		wake := WakeC()
		retry, err := h.serve(ctx, wake)
		if ctx.Err() != nil || closed(h.Room.Drain) {
			return
		}
		if h.State != nil {
			h.State(false, err)
		}
		var reach *ReachError
		if !errors.As(err, &reach) {
			down = false
		} else if !down {
			down = true
			h.logf("%s: cannot connect: class=%s", h.Name, transportClass(reach.Err))
		}
		if h.now().Sub(started) >= healthyAfter {
			failures = 0
		}
		failures++
		wait := max(h.wait(failures), min(retry, maxRetryAfter))
		if retry > 0 {
			wake = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-h.Room.Drain:
			return
		case <-wake:
		case <-time.After(wait):
		}
	}
}

func closed(c <-chan struct{}) bool {
	if c == nil {
		return false
	}
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// serve opens the room's socket once and serves it until it ends. It
// gives a refusal's Retry-After.
func (h *Host) serve(ctx context.Context, wake <-chan struct{}) (time.Duration, error) {
	base, err := h.URL(ctx)
	if err != nil {
		return 0, err
	}
	key, err := h.Key()
	if err != nil {
		return 0, err
	}
	secret := RoomSecret(key, h.Label)
	dctx, cancel := context.WithTimeout(ctx, roomDialTimeout)
	dctx, cut := cutOnWake(dctx, wake, probeTimeout)
	defer cut()
	ws, resp, err := websocket.Dial(dctx, strings.TrimSuffix(base, "/")+h.hostPath(RoomID(secret)),
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + secret}}})
	cancel()
	if err != nil {
		if resp == nil {
			return 0, &ReachError{Err: err}
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		n, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		rerr := &RoomError{Status: resp.StatusCode, Reason: strings.TrimSpace(string(b))}
		h.logf("%s: the relay refused its room (HTTP %d, %s)", h.Name, rerr.Status, ReasonClass(rerr.Reason))
		return time.Duration(n) * time.Second, rerr
	}
	up := time.Now()
	if h.State != nil {
		h.State(true, nil)
	}
	h.logf("%s: room connected at %s", h.Name, up.UTC().Format(time.RFC3339))
	room := h.Room
	room.Key = key
	cause := ServeRoom(ctx, ws, room)
	down := time.Now()
	h.logf("%s: room connection lost at %s after %s: %s", h.Name, down.UTC().Format(time.RFC3339), down.Sub(up).Round(time.Second), cause)
	return 0, errors.New("the connection to the relay ended: " + cause)
}

// A Player is one player socket's dial of a room.
type Player struct {
	// URL is the room's URL (RoomURL).
	URL string
	// HostKey is the host's static key that the player pins.
	HostKey *ecdh.PublicKey
	// Key is the player's own static key.
	Key *ecdh.PrivateKey
	// Protocol is the channel's Noise prologue label.
	Protocol string
	// KeepAlive gives the socket the Mac socket's liveness: protocol pings
	// beside the writes, the end of a silent socket, a probe after a wake;
	// and a bound on each write.
	KeepAlive bool
	// Confirm is the handshake's confirm gate; nil confirms.
	Confirm func() bool
}

// DialRoom opens a player socket to a room and runs Noise IK to the
// host key in it. A refusal of the upgrade is a *RoomError.
func DialRoom(ctx context.Context, p Player) (*relay.Conn, error) {
	// A wake during the upgrade gives it probeTimeout more: an upgrade on
	// the old path is dropped, and its caller dials again.
	dctx, cut := cutOnWake(ctx, WakeC(), probeTimeout)
	defer cut()
	ws, resp, err := websocket.Dial(dctx, p.URL, nil)
	if err != nil {
		if resp != nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
			return nil, &RoomError{Status: resp.StatusCode, Reason: strings.TrimSpace(string(b))}
		}
		return nil, &ReachError{Err: err}
	}
	s := newPlayerSocket(ws, p.KeepAlive)
	conn, err := relay.Dial(ctx, s, relay.ClientConfig{Key: p.Key, MacKey: p.HostKey, Protocol: p.Protocol, Confirm: p.Confirm})
	if err != nil {
		return nil, fmt.Errorf("open the channel to the host: %w", err)
	}
	return conn, nil
}

// PlayerSocket is a relay.Transport over a player's WebSocket to a room:
// one binary message per frame, paced below the relay's frame budget.
type PlayerSocket struct {
	ws *websocket.Conn
	// live, with KeepAlive, carries the socket's reads and writes under
	// the relay socket rules.
	live *Live
	pace *pacer
}

// NewPlayerSocket is the transport of a player socket that the caller
// dialed (tests).
func NewPlayerSocket(ws *websocket.Conn) *PlayerSocket { return newPlayerSocket(ws, false) }

func newPlayerSocket(ws *websocket.Conn, keepAlive bool) *PlayerSocket {
	ws.SetReadLimit(relay.MaxFrame)
	s := &PlayerSocket{ws: ws, pace: newPacer(paceRate, paceBurst)}
	if keepAlive {
		s.live = NewLive(context.Background(), ws)
	}
	return s
}

// Send waits for a frame of the budget, then writes f. The write bound
// of KeepAlive starts after the wait: it bounds the network, not the
// budget.
func (s *PlayerSocket) Send(ctx context.Context, f []byte) error {
	if err := s.pace.wait(ctx); err != nil {
		return err
	}
	var err error
	if s.live != nil {
		err = s.live.Write(ctx, f)
	} else {
		err = s.ws.Write(ctx, websocket.MessageBinary, f)
	}
	return roomError(err)
}

func (s *PlayerSocket) Recv(ctx context.Context) ([]byte, error) {
	var typ websocket.MessageType
	var b []byte
	var err error
	if s.live != nil {
		typ, b, err = s.live.Read(ctx)
	} else {
		typ, b, err = s.ws.Read(ctx)
	}
	if err != nil {
		return nil, roomError(err)
	}
	if typ != websocket.MessageBinary {
		return nil, errNotBinary
	}
	return b, nil
}

// roomError is the one boundary of a player socket's errors, for Send and
// Recv alike: the relay's close is a *RoomError with its code and reason,
// as the relay says why it closed ("host away", an age or rate limit). A
// KeepAlive socket's later calls return its first end, so either direction
// may carry it. Other errors, the typed ends of Live included, pass as they
// are.
func roomError(err error) error {
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		return &RoomError{Code: int(ce.Code), Reason: ce.Reason}
	}
	return err
}

func (s *PlayerSocket) Close() error {
	if s.live != nil {
		return s.live.Close()
	}
	return s.ws.CloseNow()
}
