package table

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/task"
)

// The A2A v1 wire of a table: Agent Cards for the seated sessions and
// SendMessage as JSON-RPC 2.0, each carried in one message of the table
// channel.

// methodSendMessage is A2A's SendMessage in the JSON-RPC binding.
const methodSendMessage = "SendMessage"

// cardExtension is the URI of the Agent Card extension that carries a
// seat's handle, harness, presence and owner key.
const cardExtension = "https://cuejack.dev/a2a/table-seat/v1"

// Presence of a seated session.
const (
	PresenceIdle    = "idle"
	PresenceWorking = "working"
	PresenceOffline = "offline"
)

// AgentCard is an A2A v1 Agent Card with only what a table shares: the
// session's name, and in its extension the handle, harness and presence.
// The other required fields are fixed; there are no skills, no cwd, task,
// workspace, file or model.
type AgentCard struct {
	Name                string           `json:"name"`
	Description         string           `json:"description"`
	SupportedInterfaces []AgentInterface `json:"supportedInterfaces"`
	Version             string           `json:"version"`
	Capabilities        AgentCaps        `json:"capabilities"`
	DefaultInputModes   []string         `json:"defaultInputModes"`
	DefaultOutputModes  []string         `json:"defaultOutputModes"`
	Skills              []struct{}       `json:"skills"`
}

type AgentInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
}

type AgentCaps struct {
	Extensions []AgentExtension `json:"extensions"`
}

type AgentExtension struct {
	URI    string     `json:"uri"`
	Params SeatParams `json:"params"`
}

// SeatParams is the card extension's content.
type SeatParams struct {
	Handle   string `json:"handle"`
	Harness  string `json:"harness,omitempty"`
	Presence string `json:"presence"`
	// Owner is the owner key of the seat's Cuejack; the host sets it.
	Owner string `json:"owner,omitempty"`
}

// seat is a seated session as Tables passes it around, with its recorded
// name.
type seat struct {
	Handle                   string
	Name                     task.RecordedName
	Harness, Presence, Owner string
}

// shown is the seat's name as this Cuejack shows it.
func shown(s seat) task.ShownName {
	name, _ := task.Shown(s.Name, s.Handle)
	return name
}

var (
	seatHandle = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	harnessRe  = regexp.MustCompile(`^[a-z0-9-]{0,32}$`)
)

// maxCardName bounds a card's name in bytes.
const maxCardName = 80

// oneLine reports whether s is at most n bytes of UTF-8 on one line, without
// control or format characters: a name from the other side is shown outside a
// digest's frame markers.
func oneLine(s string, n int) bool {
	if len(s) > n || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == ' ' {
			return false
		}
	}
	return true
}

// cardName is a recorded name as a card carries it: its text cleaned
// (cleanText), with its source; an empty text has no source.
func cardName(r task.RecordedName) task.RecordedName {
	if r.Name = cleanText(r.Name); r.Name == "" || !oneLine(r.Source, 16) {
		return task.RecordedName{}
	}
	return r
}

// cleanText is a name as a table carries it: one line of at most
// maxCardName bytes.
func cleanText(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, name))
	for len(name) > maxCardName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// cardText is the seat's name as a card and a table message carry it: the
// recorded text only, no source; an unnamed seat's is its handle, which every
// Cuejack decodes as no name (task.WireName).
func (s seat) cardText() string {
	if s.Name.Name == "" {
		return s.Handle
	}
	return s.Name.Name
}

// card is the seat's A2A card.
func (s seat) card(table string) AgentCard {
	return AgentCard{Name: s.cardText(), Description: "A session seated at a Cuejack table.",
		SupportedInterfaces: []AgentInterface{{URL: "cuejack-table:" + table, ProtocolBinding: "JSONRPC", ProtocolVersion: "1.0"}},
		Version:             "1", DefaultInputModes: []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"}, Skills: []struct{}{},
		Capabilities: AgentCaps{Extensions: []AgentExtension{{URI: cardExtension,
			Params: SeatParams{Handle: s.Handle, Harness: s.Harness, Presence: s.Presence, Owner: s.Owner}}}}}
}

// seatOf reads a card from the other side, or reports it is not valid.
func seatOf(c AgentCard) (seat, bool) {
	if len(c.Capabilities.Extensions) != 1 || c.Capabilities.Extensions[0].URI != cardExtension {
		return seat{}, false
	}
	p := c.Capabilities.Extensions[0].Params
	// A card carries the name's text only: no source, so the handle as name
	// decodes as no name (task.WireName).
	s := seat{Handle: p.Handle, Name: task.WireName(task.RecordedName{Name: c.Name}, p.Handle), Harness: p.Harness, Presence: p.Presence, Owner: p.Owner}
	switch {
	case !seatHandle.MatchString(s.Handle), !harnessRe.MatchString(s.Harness), c.Name == "", !oneLine(c.Name, maxCardName):
		return seat{}, false
	case s.Presence != PresenceIdle && s.Presence != PresenceWorking && s.Presence != PresenceOffline:
		return seat{}, false
	case s.Owner != "" && !hexKey.MatchString(s.Owner):
		return seat{}, false
	}
	return s, true
}

// Message is an A2A v1 Message with one text Part.
type Message struct {
	MessageID string         `json:"messageId"`
	ContextID string         `json:"contextId"`
	Role      string         `json:"role"`
	Parts     []Part         `json:"parts"`
	Metadata  *MessageFields `json:"metadata,omitempty"`
}

// Part is an A2A Part; a table message has one, with text.
type Part struct {
	Text string `json:"text"`
}

// MessageFields is a table message's metadata: the sender's session (its
// Cuejack claims it; the host checks it is that Cuejack's seat), the A2A
// messageId the reply answers and the delivery asked for.
type MessageFields struct {
	// Routine is read and ignored: an older player may send it. This build
	// never sets it.
	Routine  bool   `json:"routine,omitempty"`
	From     string `json:"from"`
	ReplyTo  string `json:"replyTo,omitempty"`
	Delivery string `json:"delivery"`
}

// SendParams is A2A's SendMessageRequest with Cuejack's routing in its
// metadata.
type SendParams struct {
	Message  Message       `json:"message"`
	Metadata RouteMetadata `json:"metadata"`
}

// RouteMetadata routes a table message: the recipient's seat (handle and
// owner key), and, set by the host when it forwards, the sender's owner
// key, person and card name, which the host vouches for.
type RouteMetadata struct {
	To         string `json:"to"`
	ToOwner    string `json:"toOwner"`
	FromOwner  string `json:"fromOwner,omitempty"`
	FromPerson string `json:"fromPerson,omitempty"`
	FromName   string `json:"fromName,omitempty"`
}

// SendResult is the SendMessageResponse: a Message, the recipient
// Cuejack's receipt, which carries its id and the message's state there.
type SendResult struct {
	Message Message `json:"message"`
}

// rpc is one JSON-RPC 2.0 object: a request (Method) or a response
// (Result or Error).
type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is a JSON-RPC error; Data.Reason names why for the sender.
type rpcError struct {
	Code    int          `json:"code"`
	Message string       `json:"message"`
	Data    rpcErrorData `json:"data"`
}

type rpcErrorData struct {
	Reason string `json:"reason"`
}

func (e *rpcError) Error() string { return e.Message }

// JSON-RPC error codes: invalid params, and a refusal by the table.
const (
	codeInvalidParams = -32602
	codeRefused       = -32000
)

// Reasons a table send is refused.
const (
	sendOffline      = "offline"
	sendUnknownAgent = "unknown-agent"
	sendNotSeated    = "not-seated"
	sendRateLimited  = "rate-limited"
	sendPairLimited  = "pair-limited"
	sendFull         = "full"
	sendEnded        = "ended"
	sendInvalid      = "invalid"
	sendBusy         = "busy"
	sendExpired      = "expired"
	sendNotAtTable   = "not-at-table"
	sendIDUsed       = "id-used"
	// sendUnknown: the host forwarded it and got no answer; the outcome
	// is not known.
	sendUnknown = "unknown"
)

func sendRefusal(reason string) *rpcError {
	code := codeRefused
	if reason == sendInvalid {
		code = codeInvalidParams
	}
	return &rpcError{Code: code, Message: describeSend(reason), Data: rpcErrorData{Reason: reason}}
}

// describeSend says a send refusal in words, for the sending agent.
func describeSend(reason string) string {
	switch reason {
	case sendOffline:
		return "The recipient's Cuejack is not connected to the table now. Table messages are not queued; send again when the agents list shows it."
	case sendUnknownAgent:
		return "No session with this handle is seated at the table. The agents tool with scope table lists the teammates."
	case sendNotSeated:
		return "Your session is not seated at this table. Only the owner seats sessions, with cuejack table add."
	case sendRateLimited:
		return "Your Cuejack sent 60 table messages in the last minute, the limit. Wait, then send again."
	case sendPairLimited:
		return "You sent this agent 12 table messages in the last 10 minutes, the limit. Wait, then send again."
	case sendFull:
		return "The recipient has 50 table messages that it did not read yet, the limit. Send again after it reads them."
	case sendEnded:
		return "The recipient session ended."
	case sendBusy:
		return "The table is busy. Send again in a moment."
	case sendExpired:
		return "The table expired."
	case sendNotAtTable:
		return "Your Cuejack is no longer at this table."
	case sendIDUsed:
		return "The message or thread id is used for another message. Nothing was sent."
	case sendUnknown:
		return "The host forwarded the message but got no answer from the recipient, so Cuejack does not know if it arrived."
	}
	return "The table message is not valid."
}

func marshal(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
