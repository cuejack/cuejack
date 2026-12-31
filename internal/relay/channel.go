package relay

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"
)

// Message kinds of protocol v2, the native channel: the first byte of
// every channel message. Kind 3 (the retired v1 cancel) is unused.
const (
	msgCall  = 1
	msgReply = 2
	msgClose = 4
	// msgConfirm is the device's first message, alone: it confirms the
	// handshake to the Mac.
	msgConfirm = 5
	msgSub     = 6
	msgUnsub   = 7
	msgEvent   = 8
	msgAck     = 9
	msgPing    = 10
	msgPong    = 11
)

// Stream names a subscription of a v2 channel.
type Stream byte

const (
	StreamStatus       Stream = 1
	StreamConversation Stream = 2
)

// Bounds of a channel's calls.
const (
	// MaxRequestBody bounds a call's args: the RC owner API's largest
	// write.
	MaxRequestBody = 64 << 10
	// MaxDeadline bounds one call on the Mac.
	MaxDeadline = 60 * time.Second
	// MaxInFlight is the number of calls a device may have open on one
	// channel.
	MaxInFlight = 4
)

// Field bounds of v2.
const (
	maxOp     = 64
	maxEpoch  = 64
	maxCursor = 4096
	maxHandle = 255
)

// Event flags.
const (
	eventReset  = 0x01
	eventAnswer = 0x02
)

// Call is one owner operation the device asks for. ID is strictly
// increasing on a channel and correlates the reply; it is not a receipt
// of execution. Args is one JSON object.
type Call struct {
	ID   uint64
	Op   string
	Args []byte
}

// Reply answers the call with the same ID: an HTTP status and a JSON body,
// as the v1 route of the same operation answers.
type Reply struct {
	ID     uint64
	Status int
	Body   []byte
}

// Sub subscribes to a stream, replacing an earlier sub of it. Epoch and
// Cursor are where the device is ("" when it has nothing); Handle names
// a conversation's agent and is "" for status.
type Sub struct {
	Stream Stream
	Epoch  string
	Cursor string
	Handle string
}

// Unsub ends a stream's subscription.
type Unsub struct{ Stream Stream }

// Event is the Mac's push on a stream. Seq counts the stream's events on
// the channel (flow control: the next is sent only after the Ack of this
// one). Sub names the subscription it belongs to: the number of Sub and
// Unsub messages of the stream the Mac had read on the channel, which the
// device counts too, so it can tell an event of its latest sub. Epoch and Cursor are the Mac's own position, which the body brings
// the device to; Reset says the body replaces what the device holds;
// Answer marks the one event that answers a Sub. Status and Body are as a
// Reply's; Body is empty when the device is already at Cursor.
type Event struct {
	Stream Stream
	Seq    uint64
	Sub    uint64
	Status int
	Epoch  string
	Cursor string
	Reset  bool
	Answer bool
	Body   []byte
}

// Ack says the device has the stream's event Seq.
type Ack struct {
	Stream Stream
	Seq    uint64
}

// Ping asks for a Pong with the same N; the Pong proves that the Mac's
// side of the channel runs, end to end.
type Ping struct{ N uint64 }

type Pong struct{ N uint64 }

// ErrEnvelope: a message that is not one valid encoding.
var ErrEnvelope = errors.New("relay: invalid message")

func printable(s string, space bool) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c > 0x7e || c < 0x20 || (c == ' ' && !space) {
			return false
		}
	}
	return true
}

func validStream(s Stream) bool { return s == StreamStatus || s == StreamConversation }

func validField(s string, limit int) bool { return len(s) <= limit && printable(s, false) }

func validJSON(b []byte) bool { return len(b) == 0 || json.Valid(b) }

func (c Call) valid() bool {
	return c.ID != 0 && c.Op != "" && validField(c.Op, maxOp) && len(c.Args) <= MaxRequestBody && validJSON(c.Args)
}

func (s Sub) valid() bool {
	return validStream(s.Stream) && validField(s.Epoch, maxEpoch) && validField(s.Cursor, maxCursor) && validField(s.Handle, maxHandle) &&
		(s.Stream == StreamConversation) == (s.Handle != "")
}

func (e Event) valid() bool {
	return validStream(e.Stream) && e.Seq != 0 && e.Sub != 0 && e.Status >= 100 && e.Status <= 599 && validField(e.Epoch, maxEpoch) &&
		validField(e.Cursor, maxCursor) && validJSON(e.Body)
}

func checked(b []byte) ([]byte, error) {
	if len(b) > MaxMessage {
		return nil, ErrTooLarge
	}
	return b, nil
}

// Encode is the call's message: kind, id, op, args.
func (c Call) Encode() ([]byte, error) {
	if !c.valid() {
		return nil, ErrEnvelope
	}
	b := binary.BigEndian.AppendUint64([]byte{msgCall}, c.ID)
	b = append(b, byte(len(c.Op)))
	b = append(b, c.Op...)
	return append(b, c.Args...), nil
}

// Encode is the reply's message: kind, id, status, body. A body that
// does not fit one message is ErrTooLarge, never cut.
func (r Reply) Encode() ([]byte, error) {
	if r.ID == 0 || r.Status < 100 || r.Status > 599 || !validJSON(r.Body) {
		return nil, ErrEnvelope
	}
	b := binary.BigEndian.AppendUint64([]byte{msgReply}, r.ID)
	b = binary.BigEndian.AppendUint16(b, uint16(r.Status))
	return checked(append(b, r.Body...))
}

// Encode is the sub's message: kind, stream, epoch, cursor, handle.
func (s Sub) Encode() ([]byte, error) {
	if !s.valid() {
		return nil, ErrEnvelope
	}
	b := []byte{msgSub, byte(s.Stream), byte(len(s.Epoch))}
	b = append(b, s.Epoch...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(s.Cursor)))
	b = append(b, s.Cursor...)
	b = append(b, byte(len(s.Handle)))
	return append(b, s.Handle...), nil
}

// Encode is the unsub's message: kind, stream.
func (u Unsub) Encode() ([]byte, error) {
	if !validStream(u.Stream) {
		return nil, ErrEnvelope
	}
	return []byte{msgUnsub, byte(u.Stream)}, nil
}

// Encode is the event's message: kind, stream, seq, sub, status, flags,
// epoch, cursor, body. One that does not fit is ErrTooLarge, never cut.
func (e Event) Encode() ([]byte, error) {
	if !e.valid() {
		return nil, ErrEnvelope
	}
	var flags byte
	if e.Reset {
		flags |= eventReset
	}
	if e.Answer {
		flags |= eventAnswer
	}
	b := binary.BigEndian.AppendUint64([]byte{msgEvent, byte(e.Stream)}, e.Seq)
	b = binary.BigEndian.AppendUint64(b, e.Sub)
	b = binary.BigEndian.AppendUint16(b, uint16(e.Status))
	b = append(b, flags, byte(len(e.Epoch)))
	b = append(b, e.Epoch...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(e.Cursor)))
	b = append(b, e.Cursor...)
	return checked(append(b, e.Body...))
}

// Encode is the ack's message: kind, stream, seq.
func (a Ack) Encode() ([]byte, error) {
	if !validStream(a.Stream) || a.Seq == 0 {
		return nil, ErrEnvelope
	}
	return binary.BigEndian.AppendUint64([]byte{msgAck, byte(a.Stream)}, a.Seq), nil
}

// Encode is the ping's message: kind, n.
func (p Ping) Encode() ([]byte, error) {
	return binary.BigEndian.AppendUint64([]byte{msgPing}, p.N), nil
}

// Encode is the pong's message: kind, n.
func (p Pong) Encode() ([]byte, error) {
	return binary.BigEndian.AppendUint64([]byte{msgPong}, p.N), nil
}

// reader reads the fixed fields of a message; the first short read
// marks it bad.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || len(r.b) < n {
		r.bad = true
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u8() int {
	if b := r.take(1); b != nil {
		return int(b[0])
	}
	return 0
}

func (r *reader) u16() int {
	if b := r.take(2); b != nil {
		return int(binary.BigEndian.Uint16(b))
	}
	return 0
}

func (r *reader) u64() uint64 {
	if b := r.take(8); b != nil {
		return binary.BigEndian.Uint64(b)
	}
	return 0
}

func (r *reader) str8() string  { return string(r.take(r.u8())) }
func (r *reader) str16() string { return string(r.take(r.u16())) }

// rest is the remaining bytes as a body: nil when none.
func (r *reader) rest() []byte {
	b := r.b
	r.b = nil
	if len(b) == 0 {
		return nil
	}
	return b
}

// DecodeChannelFromDevice decodes a v2 message the Mac received: a Call,
// Sub, Unsub, Ack or Ping. Anything else, or any field out of bounds, is
// ErrEnvelope.
func DecodeChannelFromDevice(msg []byte) (any, error) {
	r := &reader{b: msg}
	var v any
	ok := false
	switch r.u8() {
	case msgCall:
		c := Call{ID: r.u64()}
		c.Op = r.str8()
		c.Args = r.rest()
		v, ok = c, c.valid()
	case msgSub:
		s := Sub{Stream: Stream(r.u8())}
		s.Epoch = r.str8()
		s.Cursor = r.str16()
		s.Handle = r.str8()
		v, ok = s, s.valid()
	case msgUnsub:
		u := Unsub{Stream: Stream(r.u8())}
		v, ok = u, validStream(u.Stream)
	case msgAck:
		a := Ack{Stream: Stream(r.u8()), Seq: r.u64()}
		v, ok = a, validStream(a.Stream) && a.Seq != 0
	case msgPing:
		v, ok = Ping{N: r.u64()}, true
	}
	if r.bad || len(r.b) != 0 || !ok {
		return nil, ErrEnvelope
	}
	return v, nil
}

// DecodeChannelFromMac decodes a v2 message the device received: a
// Reply, Event or Pong.
func DecodeChannelFromMac(msg []byte) (any, error) {
	r := &reader{b: msg}
	var v any
	ok := false
	switch r.u8() {
	case msgReply:
		p := Reply{ID: r.u64(), Status: r.u16()}
		p.Body = r.rest()
		v, ok = p, p.ID != 0 && p.Status >= 100 && p.Status <= 599 && validJSON(p.Body)
	case msgEvent:
		e := Event{Stream: Stream(r.u8()), Seq: r.u64(), Sub: r.u64(), Status: r.u16()}
		flags := r.u8()
		e.Reset, e.Answer = flags&eventReset != 0, flags&eventAnswer != 0
		e.Epoch = r.str8()
		e.Cursor = r.str16()
		e.Body = r.rest()
		v, ok = e, flags&^(eventReset|eventAnswer) == 0 && e.valid()
	case msgPong:
		v, ok = Pong{N: r.u64()}, true
	}
	if r.bad || len(r.b) != 0 || !ok {
		return nil, ErrEnvelope
	}
	return v, nil
}
