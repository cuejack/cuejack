package table

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// Protocol is the Noise prologue label of a table channel: a table channel
// never completes with an owner relay peer, nor one with it.
const Protocol = "cuejack-table/v1"

// admitTimeout bounds a player's dial and first exchange, and on the host the
// wait for a channel's first message after its handshake. Tests shorten it.
var admitTimeout = relay.HandshakeTimeout

// Bounds of a table channel.
const (
	// maxChannels is how many channels the room's socket carries at once: 32
	// players and 16 more before their first message. The relay's cap of a
	// room's player sockets is the same.
	maxChannels = 48
	// maxPerKey is how many connections one owner key holds at once.
	maxPerKey = 8
	// maxMessage bounds one message of a table channel: a directory of
	// every seat, or one table message of 16 KiB with its JSON escapes.
	maxMessage = 256 << 10
	// pingEvery is the player's ping interval; idleTimeout ends a link
	// that received nothing for that long, on both sides.
	pingEvery   = 30 * time.Second
	idleTimeout = 90 * time.Second
	// sendTimeout bounds one send on a link.
	sendTimeout = 10 * time.Second
)

// Operations of a table channel. A player's first message is preview, join,
// hello or leave; then ping, seats, a2a and leave. The host answers preview,
// welcome or refused, then sends roster, directory, a2a, pong and end.
const (
	opPreview = "preview"
	opJoin    = "join"
	opHello   = "hello"
	opLeave   = "leave"
	opPing    = "ping"
	opPong    = "pong"
	opWelcome = "welcome"
	opRoster  = "roster"
	opRefused = "refused"
	opEnd     = "end"
	// opSeats carries a player's seated sessions; opDirectory every seat at
	// the table, as A2A Agent Cards.
	opSeats     = "seats"
	opDirectory = "directory"
	// opA2A carries one JSON-RPC 2.0 object of A2A.
	opA2A = "a2a"
)

// Reasons of refused and end.
const (
	reasonUnknownInvitation = "unknown-invitation"
	reasonInvitationExpired = "invitation-expired"
	reasonTableExpired      = "expired"
	reasonUnknownTable      = "unknown-table"
	reasonNotAtTable        = "not-at-table"
	reasonFull              = "full"
	reasonInvalid           = "invalid"
	reasonClosed            = "closed"
	reasonKicked            = "kicked"
	reasonRemoved           = "removed"
	reasonLeft              = "left"
	reasonReplaced          = "replaced"
	// reasonIdle is a player's own end of a table whose host it has not
	// reached for idleClear; it is never on the wire.
	reasonIdle = "idle"
)

// frame is one message of a table channel: JSON, one per channel
// message.
type frame struct {
	Op     string `json:"op"`
	Table  string `json:"table,omitempty"`
	Secret string `json:"secret,omitempty"`
	Name   string `json:"name,omitempty"`
	Info   *info  `json:"info,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Cards are seats (opSeats, opDirectory); RPC an A2A object (opA2A).
	Cards []AgentCard `json:"cards,omitempty"`
	RPC   *rpc        `json:"rpc,omitempty"`
}

// info is a table as the host shows it to its players.
type info struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	ExpiresAt string   `json:"expiresAt,omitempty"`
	Host      member   `json:"host"`
	Players   []member `json:"players"`
}

type member struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	Connected bool   `json:"connected"`
}

// valid checks a host's info before a player keeps it.
func (i *info) valid() bool {
	if i == nil || !task.TableIDValid(i.ID) || !task.DisplayNameValid(i.Name) || len(i.Players) > task.MaxTablePlayers {
		return false
	}
	if i.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, i.ExpiresAt); err != nil {
			return false
		}
	}
	for _, m := range append([]member{i.Host}, i.Players...) {
		if !task.DisplayNameValid(m.Name) || !hexKey.MatchString(m.Key) {
			return false
		}
	}
	return true
}

// encode writes a message without HTML escapes, so a 16 KiB body of
// '<' stays within maxMessage.
func encode(f frame) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(f)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// recvFrame reads one message and decodes it.
func recvFrame(ctx context.Context, c *relay.Conn) (frame, error) {
	msg, err := c.Recv(ctx)
	if err != nil {
		return frame{}, err
	}
	var f frame
	if len(msg) > maxMessage {
		return f, errTooLarge
	}
	if err := decodeStrict(msg, &f); err != nil || f.Op == "" {
		return f, errProtocol
	}
	return f, nil
}

var (
	errTooLarge = errors.New("table: message too large")
	errProtocol = errors.New("table: not a table message")
)

// dial opens a table channel to a host: a WebSocket to the table's room at
// the relay, then Noise IK to the host key the code pinned.
func (r *Runtime) dial(ctx context.Context, room, hostKey string) (*relay.Conn, error) {
	raw, err := hex.DecodeString(hostKey)
	if err != nil {
		return nil, err
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, err
	}
	key, err := r.ownerKey()
	if err != nil {
		return nil, err
	}
	return connector.DialRoom(ctx, connector.Player{URL: room, HostKey: pub, Key: key.Private(), Protocol: Protocol})
}

// exchange dials, sends the first message and reads the host's answer
// within admitTimeout. A refused answer is a *RefusedError, and the
// channel is closed; otherwise the channel stays open for the caller.
func (r *Runtime) exchange(ctx context.Context, room, hostKey string, first frame) (*relay.Conn, frame, error) {
	ctx, cancel := context.WithTimeout(ctx, admitTimeout)
	defer cancel()
	conn, err := r.dial(ctx, room, hostKey)
	if err != nil {
		return nil, frame{}, err
	}
	if err := conn.Send(ctx, encode(first)); err != nil {
		return nil, frame{}, err
	}
	answer, err := recvFrame(ctx, conn)
	if err != nil {
		conn.Close(context.Background(), relay.CloseProtocol)
		return nil, frame{}, err
	}
	if answer.Op == opRefused {
		conn.Close(context.Background(), relay.CloseNormal)
		return nil, answer, &RefusedError{Reason: answer.Reason}
	}
	return conn, answer, nil
}

// RefusedError is the host's authenticated refusal.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "the host refused: " + describe(e.Reason) }

// describe says a reason in words.
func describe(reason string) string {
	switch reason {
	case reasonUnknownInvitation:
		return "the invitation is unknown or used up"
	case reasonInvitationExpired:
		return "the invitation expired"
	case reasonTableExpired:
		return "the table expired"
	case reasonUnknownTable:
		return "the table does not exist"
	case reasonNotAtTable:
		return "you are not at the table"
	case reasonFull:
		return "the table is full"
	case reasonClosed:
		return "the host closed the table"
	case reasonKicked:
		return "the host removed you from the table"
	case reasonRemoved:
		return "you were removed from this table"
	case reasonLeft:
		return "you left the table"
	case reasonIdle:
		return "no contact with the host for 30 days"
	}
	return "the request is not valid"
}
