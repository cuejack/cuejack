package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Peer message limits.
const (
	// MaxMessageBody bounds a peer message body and a peer task's brief and
	// follow-up messages, in UTF-8 bytes: one notice always fits one
	// digest. A larger body is refused, never cut.
	MaxMessageBody = 16 << 10
	// MaxQueued bounds a recipient's messages that are not acknowledged.
	MaxQueued = 100
	// HopNote is the hop from which a delivered message tells both sides to
	// wrap up. A thread has no hop limit: long work can need many messages.
	HopNote = 10
)

// Delivery modes of a peer message, also the delivery in effect of a message
// to an executor's task (steer.go).
const (
	DeliveryQueue     = "queue"
	DeliverySteer     = "steer"
	DeliveryInterrupt = "interrupt"
)

// Peer message states.
const (
	MessageQueued        = "queued"        // persisted; the recipient has not read it
	MessageDelivered     = "delivered"     // a read or a push digest carried it; not acknowledged yet
	MessageAcked         = "acked"         // the recipient acknowledged its notice
	MessageUndeliverable = "undeliverable" // the recipient ended before it acknowledged it
)

var (
	// ErrRecipientEnded: the recipient's handle is gone or left.
	ErrRecipientEnded = fmt.Errorf("the recipient ended: %w", ErrConflict)
	// ErrNotTarget: the recipient is an executor, which takes no peer messages.
	ErrNotTarget = fmt.Errorf("the recipient takes no peer messages: %w", ErrDenied)
	// ErrQueueFull: the recipient has MaxQueued messages not acknowledged.
	ErrQueueFull = fmt.Errorf("the recipient's queue is full: %w", ErrConflict)
	// ErrUnknownReply: replyTo names no message the sender sent or received.
	ErrUnknownReply = fmt.Errorf("reply to an unknown message: %w", ErrNotFound)
	// ErrSelf: the sender and the recipient are the same participant.
	ErrSelf = fmt.Errorf("a message to oneself: %w", ErrInvalid)
)

// PeerMessage is a message from one agent to another, outside any task. Its
// thread is the A2A contextId of the conversation.
type PeerMessage struct {
	// AskTask is set on an executor's ask: the task it asked for.
	AskTask  string
	ID       string
	Key      string
	From     string       // the sender's handle
	FromName RecordedName // the sender's recorded name, if any; a schedule's own name
	// For an executor sender: its context, and the task that governs it
	// now (its newest task that has not ended; empty when none has).
	FromContext string
	FromTask    string
	// FromClosed and FromLast are, for an executor sender, whether its context
	// is closed and its newest task in any state, read with the message, so a
	// reply route needs no read of its own.
	FromClosed bool
	FromLast   string
	To         string // the recipient's handle
	ToName     RecordedName
	ToText     string // "to" as the sender wrote it: a handle or a name
	Thread     string
	ReplyTo    string
	Body       string
	Delivery   string // the mode the sender asked for
	// Mode is the mode used, decided when the send observed the recipient
	// (Delivery, or queue when it could not apply); TurnID is the turn a
	// steer or an interrupt is bound to, and Control an interrupt's state.
	Mode      string
	TurnID    string
	Control   string
	Hop       int64
	State     string
	CreatedAt string
	// DeliveryNote says why Mode differs from Delivery, as decided when the
	// recipient was observed.
	DeliveryNote string
	// Remote is RemoteTo for this machine's copy of a message to another
	// machine's session, RemoteFrom for a message from another machine's
	// session (its sender is a link), "" for a local one; Machine is that
	// machine's name here.
	Remote  string
	Machine string
	// Schedule, for a message a schedule sent: its id and name, who set it (a
	// handle or an originator, "" the owner) with that handle's name, and the
	// handle of its route's session that a reply goes to ("" when nothing
	// replies, as when that session is the recipient itself).
	Schedule, ScheduleName, SetBy, ReplyHandle string
	SetByName                                  *RecordedName // nil when SetBy is no roster agent
	// Table, for a table message: the table's id and name, TableDir RemoteTo
	// for the sender's copy and RemoteFrom for a message from a teammate, and
	// TablePerson the teammate's person (the teammate's session is From or To,
	// qualified, with its card name).
	Table, TableName, TableDir, TablePerson string
	// QueuedAt is when a held message from another machine was committed
	// there; "" for one not held.
	QueuedAt string
}

// Remote parties of a message across machines (federation-messages.md).
const (
	RemoteTo   = "to"
	RemoteFrom = "from"
)

// MessageRefused is the state of a copy to another machine that machine
// refused: nothing was delivered.
const MessageRefused = "refused"

// peerColumns follow m.id in every read of a message. A message from
// another machine (remote 'from') names its sender by the qualified
// handle, a copy to another machine (remote 'to') its recipient's name as
// that machine listed it.
var peerColumns = `,COALESCE(m.request_key,''),COALESCE(CASE WHEN m.remote='from' THEN m.remote_handle WHEN m.table_dir='from' THEN m.table_party ELSE m.sender END,''),
CASE WHEN m.remote='from' THEN COALESCE(m.remote_name,'') WHEN m.table_dir='from' THEN COALESCE(m.table_party_name,'') ELSE COALESCE(NULLIF(` + agentNameSQL("sa") + `,''),ms.name,'') END,
CASE WHEN m.remote='from' OR m.table_dir='from' THEN '' ELSE COALESCE(` + agentSourceSQL("sa") + `,'') END,COALESCE(m.recipient,''),
CASE WHEN m.remote='to' THEN COALESCE(m.remote_name,'') WHEN m.table_dir='to' THEN COALESCE(m.table_party_name,'') ELSE COALESCE(` + agentNameSQL("ra") + `,'') END,
CASE WHEN m.remote='to' OR m.table_dir='to' THEN '' ELSE COALESCE(` + agentSourceSQL("ra") + `,'') END,COALESCE(m.to_text,''),
COALESCE(m.thread_id,''),COALESCE(m.reply_to,''),COALESCE(m.body,''),COALESCE(m.delivery,''),COALESCE(m.mode,''),COALESCE(m.turn_id,''),
COALESCE(m.control,''),COALESCE(m.hop,0),COALESCE(m.state,''),COALESCE(m.created_at,''),COALESCE(m.delivery_note,''),
CASE WHEN sa.kind='executor' THEN ` + senderContext + ` ELSE '' END,
CASE WHEN sa.kind='executor' THEN COALESCE((SELECT t.id FROM tasks t WHERE t.context_id=` + senderContext + `
  AND t.state IN ('submitted','working','input-required') ORDER BY t.sequence DESC LIMIT 1),'') ELSE '' END,
CASE WHEN sa.kind='executor' THEN COALESCE((SELECT c.closed FROM contexts c WHERE c.id=` + senderContext + `),0) ELSE 0 END,
CASE WHEN sa.kind='executor' THEN COALESCE((SELECT t.id FROM tasks t WHERE t.context_id=` + senderContext + ` ORDER BY t.sequence DESC LIMIT 1),'') ELSE '' END,
COALESCE(m.remote,''),COALESCE(m.machine,''),COALESCE(ms.id,''),COALESCE(ms.name,''),COALESCE(ms.set_by,''),
` + agentRecordSQL("ms.set_by") + `,
CASE WHEN ra.originator=ms.route THEN '' ELSE COALESCE((` + currentAgentSQL("ca.handle", "ms.route", true) + `),'') END,
COALESCE(m.table_id,''),COALESCE(mt.name,''),COALESCE(m.table_dir,''),COALESCE(m.table_person,''),COALESCE(m.ask_task,''),COALESCE(m.queued_at,'')`

// senderContext is the context a sending executor's message names: a swarm
// member's parent context (its finalizer's ask shows on the parent), else
// its own.
const senderContext = `COALESCE((SELECT pt.context_id FROM swarm_members sm JOIN tasks pt ON pt.id=sm.parent_task WHERE sm.context_id=sa.native_key),sa.native_key)`

const peerJoins = ` LEFT JOIN agents sa ON sa.handle=m.sender LEFT JOIN agents ra ON ra.handle=m.recipient LEFT JOIN schedules ms ON ms.id=m.schedule_id
LEFT JOIN tables mt ON mt.id=m.table_id`

func (m *PeerMessage) fields() []any {
	return []any{&m.Key, &m.From, &m.FromName.Name, &m.FromName.Source, &m.To, &m.ToName.Name, &m.ToName.Source, &m.ToText, &m.Thread, &m.ReplyTo, &m.Body, &m.Delivery, &m.Mode, &m.TurnID, &m.Control, &m.Hop, &m.State, &m.CreatedAt, &m.DeliveryNote, &m.FromContext, &m.FromTask, &m.FromClosed, &m.FromLast, &m.Remote, &m.Machine,
		&m.Schedule, &m.ScheduleName, &m.SetBy, agentRecord{&m.SetByName}, &m.ReplyHandle, &m.Table, &m.TableName, &m.TableDir, &m.TablePerson, &m.AskTask, &m.QueuedAt}
}

func peerMessageWhere(ctx context.Context, q querier, where string, args ...any) (PeerMessage, error) {
	var m PeerMessage
	err := q.QueryRowContext(ctx, `SELECT m.id`+peerColumns+` FROM peer_messages m`+peerJoins+` WHERE `+where, args...).
		Scan(append([]any{&m.ID}, m.fields()...)...)
	return m, notFound(err)
}

// PeerMessageByID reads one peer message.
func (s *Store) PeerMessageByID(ctx context.Context, id string) (PeerMessage, error) {
	return peerMessageWhere(ctx, s.db, `m.id=?`, id)
}

// SendIn is one send from a roster handle to another. To is the request's
// "to" as written; Recipient is the handle it resolved to, needed only for a
// new message.
type SendIn struct {
	// Files are the message's files, in order: part of its identity. Each
	// gets a use of the message, ending 7 days after this Mac stored it.
	Files     []File
	Sender    string
	To        string
	Recipient string
	Key       string
	// Recent, as in Delegate: an identical keyless send of the sender (to as
	// written, body, replyTo and delivery) within the window returns the
	// original.
	Recent   time.Duration
	Body     string
	ReplyTo  string
	Delivery string // "" is queue
	// Mode and TurnID are the mode the send decided to use and, for steer
	// and interrupt, the turn it is bound to ("" mode is queue).
	Mode   string
	TurnID string
	// Thread, without ReplyTo, is the existing thread a new message joins
	// (an executor's pair thread); "" opens a new one.
	Thread string
	// Note is why Mode differs from Delivery.
	Note string
	// Unresolved stores a steer or interrupt whose recipient nobody
	// observed yet (an executor's send, bound at import; a message from
	// another machine): queue with control resolving, held from queue
	// digests until ResolveSend decides its mode.
	Unresolved bool
	// Remote, for a message across machines: this machine's copy of a
	// message to another machine's session, or a message from one.
	Remote *RemoteParty
	// Receipt, for a message from another machine, is its request's receipt:
	// the one receipt gate judges it first.
	Receipt *ReceiptIn
	// ScheduleID, for a schedule's message, is the schedule; its sender is
	// SchedulePrefix and the id.
	ScheduleID string
	// AskTask, for an executor's ask, is the task it asked for.
	AskTask string
	// TaskMessage, for a steer to a peer task, is the task message it
	// carries: its files are that message's uses.
	TaskMessage string
}

// RemoteParty is the other machine's side of a message across machines.
// For a copy to another machine (Dir RemoteTo) Handle is the recipient's
// qualified handle; for a message from one (RemoteFrom) it is the
// sender's, and ID and Thread are the ids the sender minted.
type RemoteParty struct {
	Dir     string
	Machine string
	Handle  string
	Name    string
	ID      string
	Thread  string
	// QueuedAt is when a held message from another machine was committed
	// there; "" for one not held.
	QueuedAt string
}

func (r *RemoteParty) valid() bool {
	switch {
	case r == nil:
		return true
	case !MachineName.MatchString(r.Machine) || !short(r.Handle) || len(r.Name) > 512:
		return false
	case r.Dir == RemoteTo:
		return r.ID == "" && r.Thread == "" && r.QueuedAt == ""
	case r.Dir == RemoteFrom:
		return ids(r.ID, "msg_") && ids(r.Thread, "thr_") && len(r.QueuedAt) <= 64
	}
	return false
}

// ids reports whether id has the form identifier gives with prefix.
func ids(id, prefix string) bool {
	rest, ok := strings.CutPrefix(id, prefix)
	if !ok || len(rest) != 32 {
		return false
	}
	for _, c := range rest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// check names each field the agent gave that breaks a rule (Invalid); a
// field only the service or another machine sets is plain ErrInvalid.
func (in *SendIn) check() error {
	if in.Delivery == "" {
		in.Delivery = DeliveryQueue
	}
	var c causes
	c.short("to", in.To)
	c.short("key", in.Key)
	switch {
	case len(in.Body) > MaxMessageBody:
		c.add(Cause{Field: "text", Rule: RuleTooLong, Size: len(in.Body), Limit: MaxMessageBody})
	case strings.TrimSpace(in.Body) == "":
		c.add(Cause{Field: "text", Rule: RuleMissing})
	case !CheckBody(in.Body):
		c.add(Cause{Field: "text", Rule: RuleBadValue})
	}
	if len(in.ReplyTo) > 256 {
		c.add(Cause{Field: "replyTo", Rule: RuleTooLong, Size: len(in.ReplyTo), Limit: 256})
	}
	if in.Delivery != DeliveryQueue && in.Delivery != DeliverySteer && in.Delivery != DeliveryInterrupt {
		c.add(Cause{Field: "delivery", Rule: RuleBadValue, Given: in.Delivery})
	}
	if err := c.err(); err != nil {
		return err
	}
	if !short(in.Sender) || in.Recent < 0 {
		return ErrInvalid
	}
	if in.Mode == "" {
		in.Mode = DeliveryQueue
	}
	if len(in.Note) > 1024 {
		return ErrInvalid
	}
	if !in.Remote.valid() || (in.Receipt != nil && (in.Remote == nil || in.Remote.Dir != RemoteFrom || !in.Receipt.valid())) {
		return ErrInvalid
	}
	if (in.ScheduleID != "") != strings.HasPrefix(in.Sender, SchedulePrefix) || (in.ScheduleID != "" && in.Sender != SchedulePrefix+in.ScheduleID) {
		return ErrInvalid
	}
	switch {
	case in.Unresolved:
		if (in.Delivery == DeliverySteer || in.Delivery == DeliveryInterrupt) && in.Mode == DeliveryQueue && in.TurnID == "" {
			return nil
		}
		return ErrInvalid
	case in.Mode == DeliveryQueue && in.TurnID == "":
		return nil
	case (in.Mode == DeliverySteer || in.Mode == DeliveryInterrupt) && in.Mode == in.Delivery && short(in.TurnID):
		return nil
	}
	return ErrInvalid
}

// sentBefore finds the message an earlier try of this request made, by the
// request as sent, never by the handle its "to" resolves to now: by the
// sender's key (other content under it is ErrConflict), or without one, an
// identical request within in.Recent. It is ErrNotFound for a new request.
func sentBefore(ctx context.Context, q querier, in SendIn) (PeerMessage, error) {
	old, err := peerMessageWhere(ctx, q, `m.sender=? AND m.request_key=?`, in.Sender, in.Key)
	if err == nil {
		if old.ToText != in.To || old.Body != in.Body || old.ReplyTo != in.ReplyTo || old.Delivery != in.Delivery {
			return PeerMessage{}, ErrConflict
		}
		if same, err := sameFiles(ctx, q, OwnerPeer, old.ID, in.Files); err != nil || !same {
			return PeerMessage{}, errors.Join(err, ErrConflict)
		}
		return old, nil
	}
	if !errors.Is(err, ErrNotFound) || in.Recent == 0 {
		return PeerMessage{}, err
	}
	// A copy to another machine that waits or whose outcome is not known yet:
	// its drain sends or settles it, and it is never sent again.
	var open string
	err = q.QueryRowContext(ctx, `SELECT m.id FROM peer_messages m JOIN forwards f ON f.message_id=m.id
WHERE m.sender=? AND f.state IN ('queued','sending','unknown') AND m.to_text=? AND m.body=? AND COALESCE(m.reply_to,'')=? AND m.delivery=?
AND `+filesSigPeerM+`=? ORDER BY m.sequence DESC LIMIT 1`, in.Sender, in.To, in.Body, in.ReplyTo, in.Delivery, filesSig(in.Files)).Scan(&open)
	if err == nil {
		return peerMessageWhere(ctx, q, `m.id=?`, open)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return PeerMessage{}, err
	}
	// A copy the other machine refused is no earlier try: the repeat is new.
	id, err := recent(ctx, q, recentSend, in.Sender, recentSince(in.Recent), in.To, in.Body, in.ReplyTo, in.Delivery, filesSig(in.Files))
	switch {
	case err != nil:
		return PeerMessage{}, err
	case id == "":
		return PeerMessage{}, ErrNotFound
	}
	return peerMessageWhere(ctx, q, `m.id=?`, id)
}

// FindSent returns the message an earlier try of this request made
// (sentBefore), so a retry is answered before its "to" is resolved again.
// It is ErrNotFound for a new request.
func (s *Store) FindSent(ctx context.Context, in SendIn) (PeerMessage, error) {
	if err := in.check(); err != nil {
		return PeerMessage{}, err
	}
	return sentBefore(ctx, s.db, in)
}

// CheckBody reports whether body can be sent: not blank, at most
// MaxMessageBody bytes of UTF-8, and no control characters except tab,
// newline and carriage return.
func CheckBody(body string) bool {
	if strings.TrimSpace(body) == "" || len(body) > MaxMessageBody || !utf8.ValidString(body) {
		return false
	}
	for _, r := range body {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			return false
		}
	}
	return true
}

// Send persists a peer message and its notice to the recipient in one
// transaction, before anything returns. A repeat of the request as sent
// (sentBefore: by key, or keyless within in.Recent) returns the original
// with deduplicated set, whatever its "to" resolves to now. A repeat never counts a hop. A new message is refused when
// the recipient is an executor (ErrNotTarget), gone or left
// (ErrRecipientEnded), the sender itself (ErrSelf), or holds MaxQueued
// messages it has not acknowledged (ErrQueueFull). Without replyTo it opens a new thread;
// with it, it joins the thread of that message, which the sender must have
// sent or received (else ErrUnknownReply).
func (s *Store) Send(ctx context.Context, in SendIn) (_ PeerMessage, deduplicated bool, _ error) {
	var out PeerMessage
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if in.Receipt == nil {
			var err error
			out, deduplicated, err = sendLocked(ctx, tx, in)
			return err
		}
		// A message from another machine passes the one receipt gate
		// first: a committed receipt of the same request answers it.
		r, found, err := linked(ctx, tx, in.Receipt, ReceiptSend, func() (string, error) {
			m, _, err := sendLocked(ctx, tx, in)
			out = m
			return m.ID, err
		})
		if err != nil || !found {
			return err
		}
		deduplicated = true
		out, err = peerMessageWhere(ctx, tx, `m.id=?`, r.MessageID)
		return err
	})
	return out, deduplicated, err
}

var (
	// ErrIDUsed: a message from another machine names a message or thread
	// id this machine holds for another sender.
	ErrIDUsed = fmt.Errorf("the message or thread id is used for another message: %w", ErrConflict)
)

// ownQueueRoom is the one admission check of a recipient's own queue:
// ErrQueueFull when it holds MaxQueued messages not acknowledged. Table
// messages never count here.
func ownQueueRoom(ctx context.Context, q querier, recipient string) error {
	var queued int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM peer_messages WHERE recipient=? AND state IN ('queued','delivered') AND table_id IS NULL`,
		recipient).Scan(&queued); err != nil {
		return err
	}
	if queued >= MaxQueued {
		return ErrQueueFull
	}
	return nil
}

// sendLocked is Send inside a transaction (also an executor's message to
// its originator, bound at import, and a copy to another machine). A
// copy to another machine (in.Remote RemoteTo) checks what the sender
// can, and goes to no notice stream here; a message from one
// (RemoteFrom) is refused as a local send to its recipient is, and keeps
// the ids its sender minted: a message id this machine holds is
// ErrIDUsed, and so is a thread that is not the replyTo's (or, without
// replyTo, any thread this machine holds).
func sendLocked(ctx context.Context, tx *sql.Tx, in SendIn) (out PeerMessage, deduplicated bool, _ error) {
	if err := in.check(); err != nil {
		return PeerMessage{}, false, err
	}
	if !short(in.Recipient) {
		return PeerMessage{}, false, ErrInvalid
	}
	remote := in.Remote
	if remote == nil || remote.Dir == RemoteTo {
		// A message from another machine is judged by its receipt alone.
		old, err := sentBefore(ctx, tx, in)
		if err == nil {
			return old, true, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return PeerMessage{}, false, err
		}
	}
	var self bool
	if err := tx.QueryRowContext(ctx, `SELECT `+sameParticipantSQL("?1", "?2"), in.Sender, in.Recipient).Scan(&self); err != nil {
		return PeerMessage{}, false, err
	}
	if self {
		return PeerMessage{}, false, ErrSelf
	}
	var recipientOriginator sql.NullString
	if remote == nil || remote.Dir == RemoteFrom {
		var kind, state string
		if err := tx.QueryRowContext(ctx, `SELECT kind,state,originator FROM agents WHERE handle=?`, in.Recipient).
			Scan(&kind, &state, &recipientOriginator); err != nil {
			return PeerMessage{}, false, notFound(err)
		}
		switch {
		case kind == KindExecutor || !recipientOriginator.Valid:
			return PeerMessage{}, false, ErrNotTarget
		case state != AgentActive:
			return PeerMessage{}, false, ErrRecipientEnded
		}
		if err := ownQueueRoom(ctx, tx, in.Recipient); err != nil {
			return PeerMessage{}, false, err
		}
	}
	id, err := identifier("msg_")
	if err != nil {
		return PeerMessage{}, false, err
	}
	if remote != nil && remote.Dir == RemoteFrom {
		id = remote.ID
		var held int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM peer_messages WHERE id=?`, id).Scan(&held); err != nil {
			return PeerMessage{}, false, err
		}
		if held > 0 {
			return PeerMessage{}, false, ErrIDUsed
		}
	}
	at := now()
	var thread string
	var reply any
	switch {
	case in.ReplyTo != "" && remote != nil && remote.Dir == RemoteFrom:
		if err := externalReply(ctx, tx, in, at); err != nil {
			return PeerMessage{}, false, err
		}
		thread, reply = remote.Thread, in.ReplyTo
	case in.ReplyTo != "":
		// The sender sent or received replyTo. The other machine of a copy
		// knows a participant by its handle alone (externalReply), so there
		// another handle of the session would be refused after the send.
		took := sameParticipantSQL("m.sender", "?2") + ` OR ` + sameParticipantSQL("m.recipient", "?2")
		if remote != nil {
			took = `m.sender=?2 OR m.recipient=?2`
		}
		r, err := peerMessageWhere(ctx, tx, `m.id=?1 AND (`+took+`)`, in.ReplyTo, in.Sender)
		if errors.Is(err, ErrNotFound) {
			return PeerMessage{}, false, ErrUnknownReply
		} else if err != nil {
			return PeerMessage{}, false, err
		}
		thread, reply = r.Thread, r.ID
	case in.Thread != "":
		thread = in.Thread
	default:
		if thread, err = identifier("thr_"); err != nil {
			return PeerMessage{}, false, err
		}
		if remote != nil && remote.Dir == RemoteFrom {
			thread = remote.Thread
			var held int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM threads WHERE id=?`, thread).Scan(&held); err != nil {
				return PeerMessage{}, false, err
			}
			if held > 0 {
				return PeerMessage{}, false, ErrIDUsed
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO threads(id,hops,created_at,updated_at) VALUES(?,0,?,?)`, thread, at, at); err != nil {
			return PeerMessage{}, false, err
		}
	}
	var hops int64
	if err := tx.QueryRowContext(ctx, `SELECT hops FROM threads WHERE id=?`, thread).Scan(&hops); err != nil {
		return PeerMessage{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET hops=hops+1,updated_at=? WHERE id=?`, at, thread); err != nil {
		return PeerMessage{}, false, err
	}
	var turn any
	control := ""
	if in.TurnID != "" {
		turn = in.TurnID
	}
	switch {
	case in.Unresolved:
		control = ControlResolving
	case in.Mode == DeliveryInterrupt:
		control = ControlPending
	}
	var note any
	if in.Note != "" {
		note = in.Note
	}
	var dir, machine, handle, name, queuedAt any
	if remote != nil {
		dir, machine, handle, name, queuedAt = remote.Dir, remote.Machine, remote.Handle, remote.Name, nullable(remote.QueuedAt)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,reply_to,body,delivery,mode,turn_id,control,hop,state,created_at,updated_at,delivery_note,
remote,machine,remote_handle,remote_name,schedule_id,ask_task,queued_at,task_message)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,'queued',?,?,?,?,?,?,?,?,?,?,?)`, id, in.Key, in.Sender, in.To, in.Recipient, thread, reply, in.Body, in.Delivery, in.Mode, turn, control, hops+1, at, at, note,
		dir, machine, handle, name, nullable(in.ScheduleID), nullable(in.AskTask), queuedAt, nullable(in.TaskMessage)); err != nil {
		return PeerMessage{}, false, err
	}
	if _, err := insertUses(ctx, tx, OwnerPeer, id, "", in.Files, nil); err != nil {
		return PeerMessage{}, false, err
	}
	if recipientOriginator.Valid {
		if err := notifyMessage(ctx, tx, recipientOriginator.String, NoticeMessage, id); err != nil {
			return PeerMessage{}, false, err
		}
	}
	out, err = peerMessageWhere(ctx, tx, `m.id=?`, id)
	return out, false, err
}

// sameParticipantSQL says whether two handles (SQL expressions) are one
// participant of a message: the same handle, or two entries of one local
// session (one originator, an entry per surface). A joined handle, an
// executor, a link and another machine's or a teammate's handle is only
// itself.
func sameParticipantSQL(a, b string) string {
	return `(` + a + `=` + b + ` OR EXISTS(SELECT 1 FROM agents pa JOIN agents pb ON pb.originator=pa.originator AND pb.kind='session'
WHERE pa.handle=` + a + ` AND pa.kind='session' AND pb.handle=` + b + `))`
}

// externalReply admits the replyTo of a message from another machine, whose
// machine checked that its sender sent or received it: it continues the
// sender's thread there, which this machine may not hold. That machine is its
// immutable machine id, never a grant or a name. A copy to that machine id
// that was not refused is that machine's: a sending or unknown one was sent
// there, and its ids are random, so a reply naming it is no forgery.
func externalReply(ctx context.Context, tx *sql.Tx, in SendIn, at string) error {
	remote := in.Remote
	if !ids(in.ReplyTo, "msg_") {
		return ErrInvalid
	}
	var machineID string
	if err := tx.QueryRowContext(ctx, `SELECT machine_id FROM grants WHERE id=? AND kind='machine' AND machine_id<>''`, strings.TrimPrefix(in.Sender, linkPrefix)).
		Scan(&machineID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		return err
	}
	// That machine's messages here.
	const theirs = `((m.remote='from' AND substr(m.sender,6) IN (SELECT id FROM grants WHERE kind='machine' AND machine_id=?2))
OR (m.remote='to' AND EXISTS(SELECT 1 FROM forwards f WHERE f.message_id=m.id AND f.state<>'refused' AND f.machine_id=?2)))`
	var thread, party string
	var owned bool
	err := tx.QueryRowContext(ctx, `SELECT m.thread_id,`+theirs+`,COALESCE(m.remote_handle,'') FROM peer_messages m WHERE m.id=?1`,
		in.ReplyTo, machineID).Scan(&thread, &owned, &party)
	switch {
	case err == nil && thread != remote.Thread:
		return ErrIDUsed
	case err == nil && (!owned || bareHandle(party) != bareHandle(remote.Handle)):
		return ErrUnknownReply
	case err == nil:
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	var held, shared bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads WHERE id=?1),
EXISTS(SELECT 1 FROM peer_messages m WHERE m.thread_id=?1 AND `+theirs+`)`, remote.Thread, machineID).Scan(&held, &shared); err != nil {
		return err
	}
	switch {
	case held && !shared:
		return ErrIDUsed
	case held:
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO threads(id,hops,created_at,updated_at) VALUES(?,0,?,?)`, remote.Thread, at, at)
	return err
}

// bareHandle is a qualified handle's session handle on its machine: the
// part before the last @ (a machine's name may change, its handle not).
func bareHandle(qualified string) string {
	if i := strings.LastIndexByte(qualified, '@'); i >= 0 {
		return qualified[:i]
	}
	return qualified
}

// notifyMessage adds a notice about a peer message for an originator, once
// per fact (the kind and the message).
func notifyMessage(ctx context.Context, tx *sql.Tx, originator, kind, messageID string) error {
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,kind,fact,message_id,created_at) VALUES(?,?,?,?,?,?)
ON CONFLICT(fact) DO NOTHING`, id, originator, kind, kind+":"+messageID, messageID, now())
	return err
}

// messagesDelivered marks the queued messages of the given notices
// delivered: a read returned them or a push digest carries them. Only the
// recipient's notice (kind message) moves its message.
func messagesDelivered(ctx context.Context, tx *sql.Tx, notices []Notice) error {
	at := now()
	for _, n := range notices {
		if n.Message == nil || n.Kind != NoticeMessage {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='delivered',updated_at=? WHERE id=? AND state='queued'`, at, n.Message.ID); err != nil {
			return err
		}
	}
	return nil
}

// messageAcked marks the message of an acknowledged recipient notice
// acknowledged.
func messageAcked(ctx context.Context, tx *sql.Tx, noticeID, at string) error {
	_, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='acked',updated_at=? WHERE state IN ('queued','delivered')
AND id=(SELECT message_id FROM notices WHERE id=? AND kind='message')`, at, noticeID)
	return err
}

// undeliverable settles the messages to the handles of originator that ended
// (gone or left) before any read of theirs returned them (queued). Nothing is
// rerouted.
func undeliverable(ctx context.Context, tx *sql.Tx, originator string) error {
	// The owner's inputs not given yet are refused too.
	if err := endInputs(ctx, tx, originator); err != nil {
		return err
	}
	if err := endStops(ctx, tx, originator); err != nil {
		return err
	}
	// An ended handle's channel subscription ends with it, and the
	// subscriber is told (terminateSubscriptions).
	if err := terminateSubscriptions(ctx, tx, originator); err != nil {
		return err
	}
	// An executor sender has no notice stream: its context's originator is told.
	at := now()
	if _, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE kind='message' AND acked_at IS NULL AND superseded_at IS NULL
AND message_id IN (SELECT m.id FROM peer_messages m JOIN agents r ON r.handle=m.recipient
WHERE r.originator=? AND r.state IN ('gone','left') AND m.state='delivered')`, at, originator); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.id,COALESCE(s.originator,c.route,c.originator,'') FROM peer_messages m JOIN agents r ON r.handle=m.recipient
LEFT JOIN agents s ON s.handle=m.sender LEFT JOIN contexts c ON s.kind='executor' AND c.id=s.native_key
WHERE r.originator=? AND r.state IN ('gone','left') AND m.state='queued' ORDER BY m.sequence`, originator)
	if err != nil {
		return err
	}
	type ended struct{ id, sender string }
	var list []ended
	for rows.Next() {
		var e ended
		if err := rows.Scan(&e.id, &e.sender); err != nil {
			rows.Close()
			return err
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, e := range list {
		if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='undeliverable',updated_at=? WHERE id=?`, at, e.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE message_id=? AND kind='message' AND acked_at IS NULL AND superseded_at IS NULL`,
			at, e.id); err != nil {
			return err
		}
		if e.sender == "" {
			continue
		}
		if err := notifyMessage(ctx, tx, e.sender, NoticeUndeliverable, e.id); err != nil {
			return err
		}
	}
	return nil
}
