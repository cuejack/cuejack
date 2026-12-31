// Package federation holds what two Cuejack machines share to link
// (federation.md): the invitation code, the wire types of the
// /v1/federation/ API, the carrier of the API over a relay channel and
// the calling machine's client. It knows no ledger: B's routes are in
// internal/local, its policy in internal/service and internal/task.
package federation

import (
	"bytes"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/wire"
)

// API is the wire version (wire.Version) as the header HeaderAPI carries it on
// every request and every answer. A machine refuses a request of another
// version before it reads it (426, reason ReasonVersion); a caller checks each
// answer's before it reads it.
var API = wire.Text

// ReasonVersion is the code of the refusal of a request of another
// wire version. A caller reads no authority from it: a written request
// answered in another version is an unknown outcome.
const ReasonVersion = "version"

// PathPrefix starts every federation route.
const PathPrefix = "/v1/federation/"

// The routes of this slice. SettlePath is followed by the request key
// and "/settle".
const (
	PairPath      = PathPrefix + "pair"
	PairBackPath  = PathPrefix + "pairback"
	HealthPath    = PathPrefix + "health"
	ProvidersPath = PathPrefix + "providers"
	DelegatePath  = PathPrefix + "delegate"
	TasksPath     = PathPrefix + "tasks"
	RequestsPath  = PathPrefix + "requests/"
	NoticesPath   = PathPrefix + "notices"
	AckPath       = PathPrefix + "notices/ack"
	ControlPath   = PathPrefix + "control"
	StatusPath    = PathPrefix + "status"
	AgentPath     = PathPrefix + "agent"
	SendPath      = PathPrefix + "send"
	OwnerPath     = PathPrefix + "owner"
	UsagePath     = PathPrefix + "usage"
	ReadingsPath  = PathPrefix + "readings"
	FilesHavePath = PathPrefix + "files/have"
	FilesPushPath = PathPrefix + "files/push"
	FilesPullPath = PathPrefix + "files/pull"
)

// ReasonFilesMissing is the stable reason of a refusal of a request that
// names a file the receiving machine does not hold: nothing of the
// request was written, so the sender sends its files and the request
// again. A pull of a file of no live use answers it too.
const ReasonFilesMissing = "files_missing"

// FileRef is a file a request carries: what its identity has, in order
// (name, sha256, size); never a path. The receiving machine sniffs the
// type from the bytes it holds.
type FileRef struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// NoticeFile is a file of the report a notice carries: its identity and
// type, or Ended, why the machine that has it no longer gives it.
type NoticeFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Media  string `json:"media"`
	Ended  string `json:"ended,omitempty"`
}

// FilesHave asks what the machine holds of files: at most 8, by sha256
// and size.
type FilesHave struct {
	Files []FileRef `json:"files"`
}

// FileHeld is how much of one file the machine holds: all of it, or the
// Offset bytes that arrived of it.
type FileHeld struct {
	SHA256   string `json:"sha256"`
	Offset   int64  `json:"offset"`
	Complete bool   `json:"complete"`
}

// FilesHeld is the answer to FilesHave, in its order.
type FilesHeld struct {
	Files []FileHeld `json:"files"`
}

// SettlePath is the settle route of a request key.
func SettlePath(key string) string { return RequestsPath + key + "/settle" }

// Request headers: the machine and runtime the caller expects to reach,
// the history epoch it expects for a change, and its own machine id.
// Answer headers: B's machine id, epoch and API version.
const (
	HeaderTargetMachine = "Cuejack-Target-Machine"
	HeaderTargetRuntime = "Cuejack-Target-Runtime"
	HeaderEpoch         = "Cuejack-Epoch"
	HeaderSourceMachine = "Cuejack-Source-Machine"
	HeaderMachine       = "Cuejack-Machine"
	HeaderAPI           = "Cuejack-Api"
)

// MaxBody bounds every request and answer body.
const MaxBody = 1 << 20

// Scopes are what a machine grant allows: delegation in Projects
// (canonical roots on B) and, with View, reading B's status.
type Scopes struct {
	Projects []string `json:"projects"`
	View     bool     `json:"view"`
}

// PairRequest is A's pairing call. MachineID is A's own; Fingerprint is
// the SPKI SHA-256 of the key A presents on the connection, which B
// requires to match it.
type PairRequest struct {
	Secret      string `json:"secret"`
	PairingID   string `json:"pairingId"`
	MachineID   string `json:"machineId"`
	Fingerprint string `json:"fingerprint"`
}

// PairAnswer is B's answer: the grant, B's machine id, history epoch and
// the scopes, or (with status 409) Reason alone: expired, revoked or
// conflict.
type PairAnswer struct {
	GrantID   string `json:"grantId,omitempty"`
	MachineID string `json:"machineId,omitempty"`
	Epoch     string `json:"epoch,omitempty"`
	Scopes    Scopes `json:"scopes"`
	Reason    string `json:"reason,omitempty"`
}

// PairBack is A's invitation to pair back: a code of A as machine invite makes
// one, bound on A to B's machine id. Its secret is the request key; the code is
// its content. B answers with a Receipt.
type PairBack struct {
	Code string `json:"code"`
}

// Health is B's authenticated identity read: the one route that gives its
// runtime id, which every other route requires. Restored is quarantine.
type Health struct {
	API       string `json:"api"`
	MachineID string `json:"machineId"`
	Epoch     string `json:"epoch"`
	RuntimeID string `json:"runtimeId"`
	Restored  bool   `json:"restored"`
	// OwnerRevision is B's owner document revision, outside quarantine.
	OwnerRevision int64 `json:"ownerRevision,omitempty"`
	// Routes is the direct addresses that B's running listener accepts:
	// wss://host[:port], at most MaxAddresses. Empty: the listener is off.
	Routes []string `json:"routes,omitempty"`
	// Hints is the IPs that each route's name resolves to on B: route URL to at
	// most MaxHints IP texts. A route without an entry has none.
	Hints map[string][]string `json:"hints,omitempty"`
}

// UsageShape is the token-only projection.
const UsageShape = 1

// UsagePriceShape adds exact reference amounts and per-machine price state.
const UsagePriceShape = 2

// MaxUsage bounds a usage answer, the whole document as it is sent.
const MaxUsage = 256 << 10

// UsageReasonShape and UsageReasonTooLarge are the stable reasons of a
// usage refusal; the caller reads only the reason.
const (
	UsageReasonShape    = "shape"
	UsageReasonTooLarge = "tooLarge"
	// UsageReasonZone: B cannot cut days in the zone asked.
	UsageReasonZone = "zone"
)

// ErrUsageTooLarge: a usage answer is over MaxUsage.
var ErrUsageTooLarge = errors.New("the usage answer is larger than 256 KiB")

// UsageQuery is A's usage request: the selection as A resolved it. Since
// and Until are RFC 3339 times ("" open), never a duration, so every
// machine of one read selects one range.
//
// Zone is the zone B cuts days in: an IANA name or an offset; "" asks for UTC
// days.
//
// Days asks for B's day series beside the groups of By; it needs Zone.
//
// Delegation asks for B's delegated work; it needs Days.
type UsageQuery struct {
	Prices     bool
	Since      string
	Until      string
	By         string
	Limit      int
	Zone       string
	Days       *UsageSpan
	Delegation bool
}

// UsageSpan is the range of a day series: RFC 3339 times, "" open.
type UsageSpan struct{ Since, Until string }

// Usage is B's answer to usage: Shape, and B's own usage answer for the
// selection (service.UsageAnswer as JSON) of this machine's ledger only.
type Usage struct {
	Shape  int             `json:"shape"`
	Answer json.RawMessage `json:"answer"`
}

// ReadingsShape is the one version of a readings answer.
const ReadingsShape = 2

// MaxReadings bounds a readings answer, the whole document as it is sent.
const MaxReadings = 64 << 10

// ErrReadingsTooLarge: a readings answer is over MaxReadings.
var ErrReadingsTooLarge = errors.New("the readings answer is larger than 64 KiB")

// Readings is B's answer to readings: Shape, and B's own provider
// readings and active usage limits (service.Readings as JSON), of this
// machine only.
type Readings struct {
	Shape  int             `json:"shape"`
	Answer json.RawMessage `json:"answer"`
}

// MaxOwner bounds an owner document answer; a larger one is not applied.
const MaxOwner = 256 << 10

// OwnerTooLarge is B's refusal of an owner document over MaxOwner, for
// people. OwnerReasonTooLarge is the stable reason that the refusal
// carries beside it; A reads only the reason.
const (
	OwnerTooLarge       = "The owner document is larger than 256 KiB, so it is not sent."
	OwnerReasonTooLarge = "tooLarge"
)

// ErrOwnerTooLarge: the owner document is over MaxOwner.
var ErrOwnerTooLarge = errors.New("the owner document is larger than 256 KiB")

// ErrOwnerInvalid: the owner answer is not one owner document: no
// positive revision, an Unchanged that does not answer the revision
// asked for, or not exactly one JSON value.
var ErrOwnerInvalid = errors.New("the owner answer is not a valid owner document")

// OwnerDocument is B's answer to owner: its owner document at Revision,
// or Unchanged alone when it is still at the revision asked for.
type OwnerDocument struct {
	Revision  int64        `json:"revision"`
	Unchanged bool         `json:"unchanged,omitempty"`
	Entries   []OwnerEntry `json:"entries,omitempty"`
}

// OwnerEntry is one key of an owner document with its version: Wall
// (Unix ms), then Count, then Machine order versions. No Value is a
// tombstone (unset).
type OwnerEntry struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value,omitempty"`
	Wall    int64           `json:"wall"`
	Count   int64           `json:"count"`
	Machine string          `json:"machine"`
}

// Providers is B's answer to providers: what its profiles and providers
// offer, as its own agents see them (service.ProviderList as JSON), and
// the project roots the grant may delegate in.
type Providers struct {
	List     json.RawMessage `json:"list"`
	Projects []string        `json:"projects"`
	// Origins says B keeps a delegate's Origin (service-grants.md): A
	// sends a limited request only to a machine that does.
	Origins bool `json:"origins,omitempty"`
}

// Origin is the scope a request's work stays under: the Risky steps level
// (ask, agents or never) and Use all my Macs of the connected agent whose
// chain sent it. B records it with the new context and enforces it there
// and in that context's chain. No Origin is the owner's own chain.
type Origin struct {
	Risky   string `json:"risky"`
	AllMacs bool   `json:"allMacs"`
	// Revision is the sending grant's scope revision: B keeps the newest
	// level it was sent, so an older request never restores an older one.
	Revision int64 `json:"revision,omitempty"`
}

// Delegate is A's delegate request: a new context on B. Key is A's
// forward id, B's request key. The epoch goes in its header.
//
// With To it is a peer task: To is the session's handle on B, From and FromName
// name A's delegating session, and only Brief and Title go with them.
type Delegate struct {
	Key      string `json:"key"`
	To       string `json:"to,omitempty"`
	From     string `json:"from,omitempty"`
	FromName string `json:"fromName,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	Mode     string `json:"mode,omitempty"`
	Speed    string `json:"speed,omitempty"`
	Cwd      string `json:"cwd"`
	Brief    string `json:"brief"`
	Title    string `json:"title,omitempty"`
	Name     string `json:"name,omitempty"`
	Worktree *bool  `json:"worktree,omitempty"`
	Base     string `json:"base,omitempty"`
	// Origin is the scope of the chain that sent it; nil for none.
	Origin *Origin `json:"origin,omitempty"`
	// Files are the brief's files, which the machine must hold first.
	Files []FileRef `json:"files,omitempty"`
}

// Receipt outcomes.
const (
	Committed = "committed"
	Refused   = "refused"
)

// Receipt is B's answer to delegate and settle: the outcome of the
// request key under B's epoch. A committed receipt carries the task, and
// Note names an effect not done yet or not done (the worktree); a refused
// one carries Reason.
//
// A control's receipt also carries, for a message, the message as B
// reads it now (the service's Message as JSON), and for a cancel or an
// accept whether the task's context is closed now.
type Receipt struct {
	Key     string          `json:"key"`
	Epoch   string          `json:"epoch"`
	Outcome string          `json:"outcome"`
	Reason  string          `json:"reason,omitempty"`
	Task    *Task           `json:"task,omitempty"`
	Note    string          `json:"note,omitempty"`
	Message json.RawMessage `json:"message,omitempty"`
	Closed  bool            `json:"closed,omitempty"`
	// Sent is a send's receipt: the message as B committed it, without
	// its text.
	Sent *Sent `json:"sent,omitempty"`
}

// Send is A's peer message to one of B's sessions: Key is A's forward id, B's
// request key; MessageID and Thread are the ids A minted, which B keeps; To is
// the session's handle on B; From and FromName name A's sender, which B
// qualifies with its name for A. The epoch goes in its header.
type Send struct {
	Key       string `json:"key"`
	MessageID string `json:"messageId"`
	Thread    string `json:"thread"`
	To        string `json:"to"`
	ReplyTo   string `json:"replyTo,omitempty"`
	Text      string `json:"text"`
	Delivery  string `json:"delivery"`
	From      string `json:"from"`
	FromName  string `json:"fromName,omitempty"`
	// QueuedAt is when A committed a message it held more than a minute
	// while B was away, RFC 3339; "" for one not held.
	QueuedAt string `json:"queuedAt,omitempty"`
	// Files are the message's files, which B must hold first.
	Files []FileRef `json:"files,omitempty"`
}

// Sent is a message as B's receipt carries it: no text, every field at
// most MaxSentField bytes.
type Sent struct {
	MessageID string `json:"messageId"`
	Thread    string `json:"thread"`
	To        string `json:"to"`
	ToName    string `json:"toName,omitempty"`
	Hop       int64  `json:"hop"`
	State     string `json:"state"`
	Delivery  string `json:"delivery"`
	Mode      string `json:"mode"`
}

// MaxSentField bounds each text field of a Sent.
const MaxSentField = 256

// Control kinds.
const (
	ControlMessage = "message"
	ControlCancel  = "cancel"
	ControlAccept  = "accept"
)

// Control is A's control of one of the link's tasks: a message, a cancel or an accept, and with Close for the last
// two, the close of the task's context. Key is A's forward id, B's
// request key. AttemptID ("" before the first attempt) and Generation
// fence it: B applies it only while the task is at both. The epoch goes
// in its header.
type Control struct {
	Key        string `json:"key"`
	Kind       string `json:"kind"`
	TaskID     string `json:"taskId"`
	AttemptID  string `json:"attemptId"`
	Generation int64  `json:"generation"`
	Close      bool   `json:"close,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Text       string `json:"text,omitempty"`
	WhenBusy   string `json:"whenBusy,omitempty"`
	// Origin is the sending chain's scope now (as Delegate's); B applies
	// it to the request and records it on the chain's root context.
	Origin *Origin `json:"origin,omitempty"`
	// Files are a message's files, which B must hold first.
	Files []FileRef `json:"files,omitempty"`
}

// View is B's status as its owner reads it (the service's Status as
// JSON), for a grant with the view scope: Revision names its content, and
// RuntimeID the daemon run that built it.
type View struct {
	RuntimeID string          `json:"runtimeId"`
	Revision  string          `json:"revision"`
	Status    json.RawMessage `json:"status"`
}

// Bounds of B's answer to agent (one session read live): at most
// MaxAgentLines activity lines and open tasks with ids, each line at most
// MaxAgentLine bytes, the answer at most MaxAgentAnswer bytes. B checks
// them before it answers and A again when it reads.
const (
	MaxAgentLines  = 20
	MaxAgentLine   = 256
	MaxAgentAnswer = 64 << 10
)

// Task is one of the link's tasks on B: its ids, version and detail (the
// service's task detail as JSON).
type Task struct {
	TaskID    string          `json:"taskId"`
	ContextID string          `json:"contextId"`
	Version   int64           `json:"version"`
	Detail    json.RawMessage `json:"detail"`
}

// Tasks is B's answer to tasks?ids=: the link's tasks among the ids;
// Missing are the ids that are none of them, Later the ids this answer
// had no room for (read them again).
type Tasks struct {
	Epoch   string   `json:"epoch"`
	Tasks   []Task   `json:"tasks"`
	Missing []string `json:"missing"`
	Later   []string `json:"later,omitempty"`
}

// MaxTaskIDs bounds the ids of one tasks read.
const MaxTaskIDs = 100

// Pull is A's read of its link's notice stream on B: the notices after
// sequence After under the epoch in its header, waiting up to
// WaitSeconds (at most MaxPullWait) for the first.
type Pull struct {
	After       int64 `json:"after"`
	WaitSeconds int   `json:"waitSeconds"`
}

// MaxPullWait bounds one pull's wait, in seconds.
const MaxPullWait = 30

// NoticePage is B's answer to a pull: a bounded page of the stream in
// order, the tasks it names as B reads them now, the prefix A
// acknowledged and the stream's last sequence, under Epoch.
type NoticePage struct {
	Epoch   string   `json:"epoch"`
	Notices []Notice `json:"notices"`
	Tasks   []Task   `json:"tasks"`
	Acked   int64    `json:"acked"`
	Last    int64    `json:"last"`
}

// Notice is one notice of a link's stream: its sequence, its id and what
// it is about, and Key, the request key (A's forward id) that created its
// task.
type Notice struct {
	Sequence int64  `json:"sequence"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	TaskID   string `json:"taskId"`
	// MessageID, for a state change of a message (kind state), names the
	// message instead of a task; Detail carries its state.
	MessageID  string `json:"messageId,omitempty"`
	Key        string `json:"key"`
	AttemptID  string `json:"attemptId,omitempty"`
	ApprovalID string `json:"approvalId,omitempty"`
	QuestionID string `json:"questionId,omitempty"`
	Detail     string `json:"detail,omitempty"`
	CreatedAt  string `json:"createdAt"`
	// Report is, for a result or update, the report of the attempt it
	// names, bounded (service's Report as JSON).
	Report json.RawMessage `json:"report,omitempty"`
	// Files are that report's files, in order: A pulls the bytes it
	// lacks before it imports the notice.
	Files []NoticeFile `json:"files,omitempty"`
}

// Ack acknowledges that A committed the stream through Through, under
// the epoch in its header. Acked is B's answer: the prefix acknowledged.
type Ack struct {
	Through int64 `json:"through"`
}

// Acked is B's answer to an ack.
type Acked struct {
	Acked int64 `json:"acked"`
}

// Refusal is the body of every refused request: a stable code (the
// service's codes, plus "unauthenticated") and a message.
type Refusal struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// Decode reads one whole JSON document of at most MaxBody bytes: unknown
// fields and anything after the value but space are errors.
func Decode(r io.Reader, v any) error {
	dec := json.NewDecoder(io.LimitReader(r, MaxBody+1))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

// CodePrefix starts every invitation code. Codes of the TLS transport
// (oldCodePrefix) are refused.
const CodePrefix = "cjm2."

const oldCodePrefix = "cjm1."

// ErrOldCode: a code of the TLS transport, which no machine serves now.
var ErrOldCode = errors.New("this is a code of the earlier transport (cjm1.). Pair again: the other machine's owner runs cuejack machine invite, with this version on both machines")

// MaxRelayURL bounds a code's relay URL, so that the room's URL fits a
// pairing's address (300 bytes).
const MaxRelayURL = 200

// A Code is an invitation: what A needs to reach B and prove the owner's
// approval. It is a password until it expires. Name is B's suggested name on A;
// Relay, Room and Key are B's federation room and B's Mac key (hex), which A
// pins; Projects and View are the scopes B grants, shown before pairing (B's
// answer is what counts). A pairback's code may grant no project.
type Code struct {
	MachineID string   `json:"m"`
	Name      string   `json:"n"`
	Relay     string   `json:"u"`
	Room      string   `json:"o"`
	Key       string   `json:"k"`
	Secret    string   `json:"s"`
	Projects  []string `json:"r"`
	View      bool     `json:"v"`
}

// RoomURL is the URL A dials to reach B's room.
func (c Code) RoomURL() string { return connector.RoomURL(c.Relay, c.Room) }

var (
	machineID = regexp.MustCompile(`^mch_[0-9a-f]{32}$`)
	hex64     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	secret    = regexp.MustCompile(`^cjs_[A-Za-z0-9_-]{43}$`)
	name      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// MaxCode bounds a code's encoded body, in bytes: every producer checks
// it (Fits) and ParseCode refuses a longer one.
const MaxCode = 4096

// Fits reports whether the code's encoded body is within MaxCode.
func (c Code) Fits() bool { return len(c.String())-len(CodePrefix) <= MaxCode }

// SecretPrefix starts every invitation secret.
const SecretPrefix = "cjs_"

// MachineID reports whether id has the form of a machine id.
func MachineID(id string) bool { return machineID.MatchString(id) }

func (c Code) String() string {
	b, _ := json.Marshal(c)
	return CodePrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseCode reads an invitation code and checks the form of every field.
func ParseCode(text string) (Code, error) {
	bad := func(why string) (Code, error) { return Code{}, fmt.Errorf("not a Cuejack machine code: %s", why) }
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, oldCodePrefix) {
		return Code{}, ErrOldCode
	}
	body, ok := strings.CutPrefix(text, CodePrefix)
	if !ok || len(body) > MaxCode {
		return bad("it must start with " + CodePrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return bad("its body is not base64url")
	}
	var c Code
	if err := Decode(bytes.NewReader(raw), &c); err != nil {
		return bad(err.Error())
	}
	switch {
	case !machineID.MatchString(c.MachineID):
		return bad("machine id")
	case !name.MatchString(c.Name):
		return bad("name")
	case !hex64.MatchString(c.Key):
		return bad("key")
	case !hex64.MatchString(c.Room):
		return bad("room")
	case !secret.MatchString(c.Secret):
		return bad("secret")
	case len(c.Projects) > 16:
		return bad("projects")
	}
	if u, err := url.Parse(c.Relay); err != nil || (u.Scheme != "wss" && u.Scheme != "ws") || u.Host == "" || len(c.Relay) > MaxRelayURL {
		return bad("relay")
	}
	return c, nil
}

// Fingerprint is a static X25519 public key as grants and pairings
// record it: the hex SHA-256 of its 32 bytes.
func Fingerprint(key *ecdh.PublicKey) string {
	sum := sha256.Sum256(key.Bytes())
	return hex.EncodeToString(sum[:])
}

// ParseKey reads a static X25519 public key in hex, as a code gives it.
func ParseKey(text string) (*ecdh.PublicKey, error) {
	raw, err := hex.DecodeString(text)
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPublicKey(raw)
}
