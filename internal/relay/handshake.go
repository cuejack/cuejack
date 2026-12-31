// Package relay implements the owner relay's end-to-end channel: a Noise_IK_25519_AESGCM_SHA256 handshake
// between a paired device and a Mac whose static key the device pinned,
// and an encrypted, framed, ordered message channel over any transport
// that keeps message boundaries. The relay between them sees only the
// outer frame header and sizes.
package relay

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
)

// Version is the only frame version: a frame with another version byte
// is refused. The protocol version is the prologue's label (ProtocolV2),
// which a relay cannot read.
const Version = 1

// Outer frame kinds.
const (
	kindClientHello = 1
	kindMacHello    = 2
	kindReject      = 3
	kindData        = 4
)

const (
	// ChannelIDSize is the length of a channel id: random per connection,
	// chosen by the device, so it is also the connection's incarnation.
	ChannelIDSize = 16
	// headerSize is the plaintext prefix of every frame: version, kind,
	// channel id. It is all a relay reads.
	headerSize      = 2 + ChannelIDSize
	clientHelloSize = headerSize + ikMessage1Min // empty payload
	macHelloSize    = headerSize + ikMessage2Min // empty payload
	rejectSize      = headerSize + 1
)

// ProtocolV2 is the owner relay's only protocol version: the label that
// starts the Noise prologue (the channel id follows), so the version is
// bound into the handshake. The frame's version byte stays Version, so a
// relay sees no protocol.
const ProtocolV2 = "cuejack-owner-relay/v2"

// RejectCode is the reason a Mac refuses a client hello. A reject is
// unauthenticated: a relay can forge one, so it is shown as a hint and
// never changes stored state or the version used.
type RejectCode byte

const (
	RejectVersion    RejectCode = 1 // the hello's version is not supported
	RejectUnknownKey RejectCode = 2 // the device key is not registered
	RejectBusy       RejectCode = 3 // the Mac has no free channel
	RejectMalformed  RejectCode = 4 // the hello is not well formed or does not decrypt
)

// RejectError is the Mac's refusal, as the device receives it.
type RejectError struct{ Code RejectCode }

func (e *RejectError) Error() string {
	return fmt.Sprintf("relay: the Mac refused the hello (code %d)", e.Code)
}

var (
	ErrMalformed = errors.New("relay: malformed frame")
	ErrVersion   = errors.New("relay: unsupported protocol version")
	ErrAuth      = errors.New("relay: authentication failed")
)

func frameHeader(kind byte, channel [ChannelIDSize]byte) []byte {
	b := make([]byte, headerSize, headerSize+64)
	b[0], b[1] = Version, kind
	copy(b[2:], channel[:])
	return b
}

// prologue binds the protocol label and the channel id into the
// handshake hash. label is the configuration's Protocol; "" is the owner
// relay's ProtocolV2.
func prologue(label string, channel [ChannelIDSize]byte) []byte {
	if label == "" {
		label = ProtocolV2
	}
	return append([]byte(label), channel[:]...)
}

func randomBytes(r io.Reader, n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, fmt.Errorf("relay: read randomness: %w", err)
	}
	return b, nil
}

func newEphemeral(r io.Reader) (*ecdh.PrivateKey, error) {
	seed, err := randomBytes(r, dhLen)
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(seed)
}

// checkHeader checks the version, kind, exact size and channel of a
// handshake frame.
func checkHeader(msg []byte, kind byte, size int, channel *[ChannelIDSize]byte) error {
	if len(msg) < headerSize {
		return ErrMalformed
	}
	if msg[0] != Version {
		return ErrVersion
	}
	if msg[1] != kind || len(msg) != size {
		return ErrMalformed
	}
	if channel != nil && !hmac.Equal(msg[2:headerSize], channel[:]) {
		return ErrMalformed
	}
	return nil
}

// ClientConfig is a device's side: its own static key and the Mac key it
// pinned at pairing.
type ClientConfig struct {
	Key    *ecdh.PrivateKey
	MacKey *ecdh.PublicKey
	// Protocol starts the prologue in place of the owner relay's label,
	// for another protocol over the same channel (Tables); both ends must
	// name the same one.
	Protocol string
	// Confirm, when set, runs once after the Mac's answer verified and
	// before the confirmation is sent: false makes Dial return
	// ErrUnconfirmed. Nil confirms.
	Confirm func() bool
	// Wire is the wire version the confirmation names on the owner relay;
	// 0 is this build's (wire.Version). Tests set another.
	Wire int
	rand io.Reader // tests only; crypto/rand otherwise
}

type clientHandshake struct {
	noise   *ikHandshake
	channel [ChannelIDSize]byte
	hello   []byte
}

// startClient makes the client hello: header, then Noise message 1
// ("-> e, es, s, ss") with an empty payload.
func startClient(cfg ClientConfig) (*clientHandshake, error) {
	if cfg.Key == nil || cfg.MacKey == nil || cfg.Key.Curve() != ecdh.X25519() || cfg.MacKey.Curve() != ecdh.X25519() {
		return nil, errors.New("relay: client needs X25519 keys")
	}
	r := cfg.rand
	if r == nil {
		r = rand.Reader
	}
	h := &clientHandshake{}
	id, err := randomBytes(r, ChannelIDSize)
	if err != nil {
		return nil, err
	}
	copy(h.channel[:], id)
	e, err := newEphemeral(r)
	if err != nil {
		return nil, err
	}
	h.noise = newIKInitiator(prologue(cfg.Protocol, h.channel), cfg.Key, cfg.MacKey.Bytes())
	if h.hello, err = h.noise.writeMessage1(e, nil); err != nil {
		return nil, err
	}
	h.hello = append(frameHeader(kindClientHello, h.channel), h.hello...)
	return h, nil
}

// finish reads the Mac hello (Noise message 2) and returns the device's
// send and receive cipher states. A Mac hello that decrypts proves the
// Mac holds the pinned key.
func (h *clientHandshake) finish(msg []byte) (send, recv *cipherState, err error) {
	if len(msg) == rejectSize && msg[1] == kindReject {
		// Any version byte: a reject also answers a hello of another version.
		return nil, nil, &RejectError{Code: RejectCode(msg[headerSize])}
	}
	if err := checkHeader(msg, kindMacHello, macHelloSize, &h.channel); err != nil {
		return nil, nil, err
	}
	_, send, recv, err = h.noise.readMessage2(msg[headerSize:])
	return send, recv, err
}

// ErrBusy, returned by Authorize, rejects the hello with RejectBusy: the
// key is known but the Mac has no free channel for it.
var ErrBusy = errors.New("relay: the Mac has no free channel")

// MacConfig is the Mac's side: its static key and the check of a device
// key. Authorize runs on the device key that message 1 authenticated,
// before the Mac answers; an error rejects the hello with
// RejectUnknownKey, or RejectBusy for ErrBusy.
type MacConfig struct {
	Key       *MacKey
	Authorize func(device *ecdh.PublicKey) error
	// Protocol starts the prologue in place of the owner relay's label,
	// as ClientConfig's does: a hello made with another label
	// does not decrypt.
	Protocol string
	rand     io.Reader // tests only; crypto/rand otherwise
}

type macHandshake struct {
	channel    [ChannelIDSize]byte
	device     *ecdh.PublicKey
	recv, send *cipherState
}

func reject(channel [ChannelIDSize]byte, code RejectCode) []byte {
	return append(frameHeader(kindReject, channel), byte(code))
}

// respondMac reads a client hello and returns the Mac hello, or a
// reject frame (nil when the hello names no channel) with the error.
func respondMac(cfg MacConfig, msg []byte) (*macHandshake, []byte, error) {
	if cfg.Key == nil || cfg.Authorize == nil {
		return nil, nil, errors.New("relay: Mac needs a key and an Authorize check")
	}
	h := &macHandshake{}
	if len(msg) < headerSize {
		return nil, nil, ErrMalformed
	}
	copy(h.channel[:], msg[2:headerSize])
	if err := checkHeader(msg, kindClientHello, clientHelloSize, nil); err != nil {
		code := RejectMalformed
		if err == ErrVersion {
			code = RejectVersion
		}
		return nil, reject(h.channel, code), err
	}
	noise := newIKResponder(prologue(cfg.Protocol, h.channel), cfg.Key.priv)
	if _, err := noise.readMessage1(msg[headerSize:]); err != nil {
		// Tampered, low-order, made for another Mac key, or of a version
		// this Mac does not accept.
		return nil, reject(h.channel, RejectMalformed), err
	}
	device, err := ecdh.X25519().NewPublicKey(noise.rs)
	if err != nil {
		return nil, reject(h.channel, RejectMalformed), ErrMalformed
	}
	if err := cfg.Authorize(device); err != nil {
		code := RejectUnknownKey
		if errors.Is(err, ErrBusy) {
			code = RejectBusy
		}
		return nil, reject(h.channel, code), fmt.Errorf("relay: device key refused: %w", err)
	}
	r := cfg.rand
	if r == nil {
		r = rand.Reader
	}
	e, err := newEphemeral(r)
	if err != nil {
		return nil, nil, err
	}
	reply, recv, send, err := noise.writeMessage2(e, nil)
	if err != nil {
		return nil, reject(h.channel, RejectMalformed), err
	}
	h.device, h.recv, h.send = device, recv, send
	return h, append(frameHeader(kindMacHello, h.channel), reply...), nil
}
