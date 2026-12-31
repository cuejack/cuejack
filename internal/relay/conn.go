package relay

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdh"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/wire"
)

// Limits of version 1.
const (
	// MaxFrame bounds one frame on the wire, header and tag included.
	MaxFrame = 64 << 10
	// dataHeaderSize is the frame header plus sequence and flags; it is
	// the AEAD's additional data.
	dataHeaderSize = headerSize + 8 + 1
	// MaxFragment is the most plaintext one data frame carries.
	MaxFragment = MaxFrame - dataHeaderSize - tagSize
	// MaxMessage bounds one reassembled message.
	MaxMessage = 1 << 20
	// HandshakeTimeout is the absolute deadline of Dial and Accept,
	// the device's confirmation included.
	HandshakeTimeout = 10 * time.Second
	// PlayerRate and PlayerBurst are a room player socket's frame budget
	// at the relay: frames per second and the token bucket's size.
	PlayerRate  = 20
	PlayerBurst = 200

	flagFinal = 0x01
)

// Transport carries whole frames in order, keeping their boundaries (a
// WebSocket's binary messages). It need not be trusted: the relay
// behind it may drop, repeat, reorder or change frames.
type Transport interface {
	Send(ctx context.Context, frame []byte) error
	Recv(ctx context.Context) ([]byte, error)
	Close() error
}

// CloseCode is the reason in an encrypted close message.
type CloseCode byte

const (
	CloseNormal   CloseCode = 0 // the sender ends the channel
	CloseProtocol CloseCode = 1 // the peer broke a protocol rule
	CloseLimit    CloseCode = 2 // the peer passed a limit
	CloseRevoked  CloseCode = 3 // the device was revoked
	CloseShutdown CloseCode = 4 // the Mac stops serving the relay
)

// CloseError is a close message the authenticated peer sent.
type CloseError struct{ Code CloseCode }

func (e *CloseError) Error() string {
	return fmt.Sprintf("relay: the peer closed the channel (code %d)", e.Code)
}

var (
	ErrTooLarge = errors.New("relay: frame or message too large")
	ErrSequence = errors.New("relay: frame out of sequence")
	ErrClosed   = errors.New("relay: channel closed")
	// ErrUnconfirmed: the device's Confirm declined a verified handshake;
	// the transport is closed and no Conn exists.
	ErrUnconfirmed = errors.New("relay: the handshake was not confirmed")
	// ErrOverload is the cause with which a transport stops its channel's
	// handler when the device sent more than the channel read;
	// the handler then closes with CloseLimit.
	ErrOverload = errors.New("relay: the device sent more than the channel read")
)

// Conn is an established channel. Send and Recv each serialize their own
// callers; one Send's fragments are contiguous. The first error of
// either direction ends the channel for both, and every later call
// returns it: a channel never recovers. The end is ordered against
// completion: a Send or Recv that completes after it returns the error,
// not a message or success.
type Conn struct {
	t Transport
	// peerWire is the wire version the device's confirmation named, on
	// the Mac's side of the owner relay (0: none).
	peerWire int
	channel  [ChannelIDSize]byte
	peer     *ecdh.PublicKey

	mu  sync.Mutex
	err error

	sendMu sync.Mutex
	send   *cipherState

	recvMu sync.Mutex
	recv   *cipherState
}

func newConn(t Transport, channel [ChannelIDSize]byte, peer *ecdh.PublicKey, send, recv *cipherState) *Conn {
	return &Conn{t: t, channel: channel, peer: peer, send: send, recv: recv}
}

// PeerKey is the peer's authenticated static key: on the Mac, the
// device's key that Authorize accepted.
func (c *Conn) PeerKey() *ecdh.PublicKey { return c.peer }

func (c *Conn) failed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// fail ends the channel with err unless it already ended.
func (c *Conn) fail(err error) error {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
		c.t.Close()
	}
	err = c.err
	c.mu.Unlock()
	return err
}

// Send encrypts msg (1 byte to MaxMessage) in fragments of at most
// MaxFragment bytes and sends them as consecutive frames. After the
// channel ended it returns the first error, whatever msg is.
func (c *Conn) Send(ctx context.Context, msg []byte) error {
	if err := c.failed(); err != nil {
		return err
	}
	if len(msg) == 0 || len(msg) > MaxMessage {
		return ErrTooLarge
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.sendLocked(ctx, msg)
}

// sendLocked checks the channel before each fragment and once more at
// the end, so a Send that the other direction's failure overtook
// reports that failure.
func (c *Conn) sendLocked(ctx context.Context, msg []byte) error {
	for len(msg) > 0 {
		if err := c.failed(); err != nil {
			return err
		}
		n := min(len(msg), MaxFragment)
		var flags byte
		if n == len(msg) {
			flags = flagFinal
		}
		frame := frameHeader(kindData, c.channel)
		frame = binary.BigEndian.AppendUint64(frame, c.send.n)
		frame = append(frame, flags)
		// The header is the additional data; Seal's dst must not overlap it.
		frame, err := c.send.encryptWithAd(frame, bytes.Clone(frame), msg[:n])
		if err != nil {
			return c.fail(err)
		}
		if err := c.t.Send(ctx, frame); err != nil {
			return c.fail(err)
		}
		msg = msg[n:]
	}
	return c.failed()
}

// PeerWire is the wire version the device's confirmation named: 0 for
// none (an app before the version, or another protocol's peer).
func (c *Conn) PeerWire() int { return c.peerWire }

// Recv returns the next whole message. A close message from the peer
// ends the channel with a *CloseError.
func (c *Conn) Recv(ctx context.Context) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	msg, err := c.recvMessage(ctx)
	if err != nil {
		return nil, err
	}
	if msg[0] == msgConfirm {
		// Only the first message of the device, read by Accept.
		return nil, c.fail(ErrMalformed)
	}
	if msg[0] == msgClose {
		if len(msg) != 2 {
			return nil, c.fail(ErrMalformed)
		}
		return nil, c.fail(&CloseError{Code: CloseCode(msg[1])})
	}
	return msg, nil
}

// recvMessage reassembles one message. It checks the channel after each
// transport read, and returns a completed message only while holding
// the state lock with no error set: the message is delivered before any
// end, or the end's error is returned.
func (c *Conn) recvMessage(ctx context.Context) ([]byte, error) {
	var msg []byte
	for {
		if err := c.failed(); err != nil {
			return nil, err
		}
		frame, err := c.t.Recv(ctx)
		if err != nil {
			return nil, c.fail(err)
		}
		if err := c.failed(); err != nil {
			return nil, err
		}
		fragment, final, err := c.open(frame)
		if err != nil {
			return nil, c.fail(err)
		}
		if len(msg)+len(fragment) > MaxMessage {
			return nil, c.fail(ErrTooLarge)
		}
		msg = append(msg, fragment...)
		if final {
			break
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}
	return msg, nil
}

// open checks one data frame against the receive state's nonce and
// decrypts it. Any change of version, kind, channel, sequence, flags or
// ciphertext fails.
func (c *Conn) open(frame []byte) ([]byte, bool, error) {
	if len(frame) > MaxFrame {
		return nil, false, ErrTooLarge
	}
	if len(frame) < dataHeaderSize+tagSize+1 {
		return nil, false, ErrMalformed
	}
	if frame[0] != Version {
		return nil, false, ErrVersion
	}
	if frame[1] != kindData || [ChannelIDSize]byte(frame[2:headerSize]) != c.channel {
		return nil, false, ErrMalformed
	}
	if seq := binary.BigEndian.Uint64(frame[headerSize:]); seq != c.recv.n {
		return nil, false, ErrSequence
	}
	flags := frame[dataHeaderSize-1]
	if flags&^flagFinal != 0 {
		return nil, false, ErrMalformed
	}
	plain, err := c.recv.decryptWithAd(frame[:dataHeaderSize], frame[dataHeaderSize:])
	if err != nil {
		return nil, false, err
	}
	return plain, flags&flagFinal != 0, nil
}

// Close sends an encrypted close message with code, unless the channel
// already ended, and closes the transport.
func (c *Conn) Close(ctx context.Context, code CloseCode) error {
	c.sendMu.Lock()
	err := c.failed()
	if err == nil {
		err = c.sendLocked(ctx, []byte{msgClose, byte(code)})
	}
	c.sendMu.Unlock()
	c.fail(ErrClosed)
	return err
}

// Dial runs the device's side of the handshake over t, then sends the
// confirmation message unless cfg.Confirm declines it. It fails closed: on any error the transport is
// closed and no Conn exists.
func Dial(ctx context.Context, t Transport, cfg ClientConfig) (*Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, HandshakeTimeout)
	defer cancel()
	conn, err := dial(ctx, t, cfg)
	if err != nil {
		t.Close()
	}
	return conn, err
}

func dial(ctx context.Context, t Transport, cfg ClientConfig) (*Conn, error) {
	h, err := startClient(cfg)
	if err != nil {
		return nil, err
	}
	if err := t.Send(ctx, h.hello); err != nil {
		return nil, err
	}
	reply, err := t.Recv(ctx)
	if err != nil {
		return nil, err
	}
	send, recv, err := h.finish(reply)
	if err != nil {
		return nil, err
	}
	if cfg.Confirm != nil && !cfg.Confirm() {
		return nil, ErrUnconfirmed
	}
	c := newConn(t, h.channel, cfg.MacKey, send, recv)
	confirm := []byte{msgConfirm}
	if cfg.Protocol == "" || cfg.Protocol == ProtocolV2 {
		// The owner relay's device names its wire version; the
		// other protocols over this channel (federation, tables) do not.
		w := cmp.Or(cfg.Wire, wire.Version)
		confirm = append(confirm, byte(w>>8), byte(w))
	}
	if err := c.Send(ctx, confirm); err != nil {
		return nil, err
	}
	return c, nil
}

// Accept runs the Mac's side of the handshake over t. It returns a Conn
// only after the device's confirmation message decrypts: until then the
// Mac has no channel to read requests from or answer on, so a replayed
// client hello gets nothing.
func Accept(ctx context.Context, t Transport, cfg MacConfig) (*Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, HandshakeTimeout)
	defer cancel()
	conn, err := accept(ctx, t, cfg)
	if err != nil {
		t.Close()
	}
	return conn, err
}

func accept(ctx context.Context, t Transport, cfg MacConfig) (*Conn, error) {
	hello, err := t.Recv(ctx)
	if err != nil {
		return nil, err
	}
	h, reply, err := respondMac(cfg, hello)
	if reply != nil {
		if sendErr := t.Send(ctx, reply); err == nil {
			err = sendErr
		}
	}
	if err != nil {
		return nil, err
	}
	c := newConn(t, h.channel, h.device, h.send, h.recv)
	first, err := c.recvMessage(ctx)
	if err != nil {
		return nil, err
	}
	// The confirmation names the device's wire version:
	// two bytes, big endian; an app before the version sends none (0).
	switch {
	case len(first) == 1 && first[0] == msgConfirm:
	case len(first) == 3 && first[0] == msgConfirm:
		c.peerWire = int(first[1])<<8 | int(first[2])
	default:
		return nil, c.fail(ErrMalformed)
	}
	return c, nil
}
