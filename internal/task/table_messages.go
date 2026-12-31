package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Bounds of seats and table messages.
const (
	// MaxTableSeats bounds the sessions one owner seats at one table.
	MaxTableSeats = 8
	// MaxTableQueued bounds a recipient's table messages that are not
	// acknowledged, apart from MaxQueued.
	MaxTableQueued = 50
)

var (
	// ErrNotSeated: the session is not seated at the table.
	ErrNotSeated = fmt.Errorf("the session is not seated at the table: %w", ErrDenied)
	// ErrTableQueueFull: the recipient has MaxTableQueued table messages
	// not acknowledged.
	ErrTableQueueFull = fmt.Errorf("the recipient's table queue is full: %w", ErrConflict)
)

// A Seat is one session this owner seats at a table.
type Seat struct {
	TableID  string
	Handle   string
	SeatedAt string
}

// liveTable reads a table, hosted or joined, in tx and refuses one whose
// stored end has passed at now.
func liveTable(ctx context.Context, q querier, id string, now time.Time) (Table, error) {
	t, err := scanTable(q.QueryRowContext(ctx, `SELECT `+readCol+` FROM tables WHERE id=?`, id))
	if err == nil && expired(t.ExpiresAt, now) {
		return Table{}, ErrTableExpired
	}
	return t, err
}

// SeatAgent seats a session of this owner at a table: an agent on the roster
// that takes peer messages (not an executor). A seat that exists is kept. At
// most MaxTableSeats per table (ErrTableFull).
func (s *Store) SeatAgent(ctx context.Context, tableID, handle string, clock Clock) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := liveTable(ctx, tx, tableID, clock()); err != nil {
			return err
		}
		a, err := agentByHandle(ctx, tx, handle)
		if err != nil {
			return err
		}
		if a.Kind == KindExecutor {
			return ErrNotTarget
		}
		var n int
		var present bool
		if err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(max(handle=?),0) FROM table_seats WHERE table_id=?`, handle, tableID).Scan(&n, &present); err != nil {
			return err
		}
		if present {
			return nil
		}
		if n >= MaxTableSeats {
			return ErrTableFull
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO table_seats(table_id,handle,seated_at) VALUES(?,?,?)`, tableID, handle, now())
		return err
	})
}

// UnseatAgent takes a session off a table; one not seated is ErrNotSeated.
func (s *Store) UnseatAgent(ctx context.Context, tableID, handle string) error {
	res, err := s.exec(ctx, `DELETE FROM table_seats WHERE table_id=? AND handle=?`, tableID, handle)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return cmpErr(err, ErrNotSeated)
	}
	return nil
}

// TableSeats lists the sessions this owner seats, at one table or (id "")
// at every table, in seat order.
func (s *Store) TableSeats(ctx context.Context, id string) ([]Seat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT table_id,handle,seated_at FROM table_seats WHERE ?='' OR table_id=? ORDER BY seated_at,handle`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Seat
	for rows.Next() {
		var st Seat
		if err := rows.Scan(&st.TableID, &st.Handle, &st.SeatedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func seated(ctx context.Context, q querier, tableID, handle string) error {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM table_seats WHERE table_id=? AND handle=?`, tableID, handle).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotSeated
	}
	return nil
}

// TableSend is a new table message from a session of this owner to a
// teammate, as planned before anything is sent (PlanTableSend).
type TableSend struct {
	// ID is the message id and the A2A messageId: a hash of the sender and its
	// key, so every try of one send carries the same id.
	ID     string
	Thread string
	// ReplyTo is the local id of the parent; WireReply its A2A id.
	ReplyTo, WireReply string
}

// TableCopy is the sender's copy of a table message (table_dir 'to').
type TableCopy struct {
	SendIn
	Table   string
	Party   TableParty
	Planned TableSend
	// Delivered: the recipient's Cuejack committed it; else its outcome is
	// not known and a retry sends it again.
	Delivered bool
}

// TableParty is the other side of a table message.
type TableParty struct {
	// Handle is the teammate's session, qualified as this Cuejack shows
	// it; Name its card name; Person its owner's name at the table.
	Handle, Name, Person string
}

// valid checks a party with the ledger's own bounds: the person is a
// display name (DisplayNameValid, 40 characters, not bytes) or unknown.
func (p TableParty) valid() bool {
	return short(p.Handle) && utf8.RuneCountInString(p.Name) <= 256 && (p.Person == "" || DisplayNameValid(p.Person))
}

// TableMessageID is the id of the table message the sender sends under key:
// the same on every try.
func TableMessageID(sender, key string) string {
	sum := sha256.Sum256([]byte("cuejack-table-message\x00" + sender + "\x00" + key))
	return "msg_" + hex.EncodeToString(sum[:16])
}

// PlanTableSend checks a new table send at now, in one transaction, changing
// nothing. It names the thread (the parent's, else a new one) and the ids.
func (s *Store) PlanTableSend(ctx context.Context, tableID string, in SendIn, clock Clock) (TableSend, error) {
	if err := in.check(); err != nil {
		return TableSend{}, err
	}
	var out TableSend
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := liveTable(ctx, tx, tableID, clock()); err != nil {
			return err
		}
		if err := seated(ctx, tx, tableID, in.Sender); err != nil {
			return err
		}
		out.ID = TableMessageID(in.Sender, in.Key)
		if in.ReplyTo == "" {
			var err error
			out.Thread, err = identifier("thr_")
			return err
		}
		var dir, key string
		err := tx.QueryRowContext(ctx, `SELECT thread_id,table_dir,request_key FROM peer_messages WHERE id=?1 AND table_id=?2
AND (`+sameParticipantSQL("sender", "?3")+` OR `+sameParticipantSQL("recipient", "?3")+`)`,
			in.ReplyTo, tableID, in.Sender).Scan(&out.Thread, &dir, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknownReply
		} else if err != nil {
			return err
		}
		// A teammate knows its own message by the id it sent, and this
		// side's by the id this side sent.
		out.ReplyTo, out.WireReply = in.ReplyTo, in.ReplyTo
		if dir == RemoteFrom {
			out.WireReply = key
		}
		return nil
	})
	return out, err
}

// SaveTableCopy commits the sender's copy of a table message: queued
// before the A2A send (so a message the recipient commits always leaves
// the sender's retry record), delivered once the recipient's Cuejack
// answered. A copy that exists only moves from queued to delivered;
// created says whether this call made it.
func (s *Store) SaveTableCopy(ctx context.Context, c TableCopy) (_ PeerMessage, created bool, _ error) {
	if err := c.SendIn.check(); err != nil || !c.Party.valid() {
		return PeerMessage{}, false, ErrInvalid
	}
	var out PeerMessage
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		state := MessageQueued
		if c.Delivered {
			state = MessageDelivered
		}
		old, err := peerMessageWhere(ctx, tx, `m.id=?`, c.Planned.ID)
		if err == nil {
			if old.TableDir != RemoteTo || old.Table != c.Table {
				return ErrIDUsed
			}
			if c.Delivered {
				if _, err := tx.ExecContext(ctx, `UPDATE peer_messages SET state='delivered',updated_at=? WHERE id=? AND state='queued'`, now(), old.ID); err != nil {
					return err
				}
			}
			out, err = peerMessageWhere(ctx, tx, `m.id=?`, old.ID)
			return err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		at := now()
		hops, err := threadHop(ctx, tx, c.Planned.Thread, at)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,reply_to,body,delivery,mode,control,hop,state,created_at,updated_at,
table_id,table_dir,table_party,table_party_name,table_person) VALUES(?,?,?,?,?,?,?,?,?,'queue','',?,?,?,?,?,'to',?,?,?)`,
			c.Planned.ID, c.Key, c.Sender, c.To, c.Party.Handle, c.Planned.Thread, nullable(c.Planned.ReplyTo), c.Body, c.Delivery, hops, state, at, at,
			c.Table, c.Party.Handle, c.Party.Name, c.Party.Person); err != nil {
			return err
		}
		created = true
		out, err = peerMessageWhere(ctx, tx, `m.id=?`, c.Planned.ID)
		return err
	})
	return out, created, err
}

// DeleteTableCopy deletes a queued copy that its own send just made, when the
// teammate refused it: a refused send keeps nothing. Its hop is taken back,
// and a thread it alone held goes.
func (s *Store) DeleteTableCopy(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var thread string
		err := tx.QueryRowContext(ctx, `DELETE FROM peer_messages WHERE id=? AND table_dir='to' AND state='queued' RETURNING thread_id`, id).Scan(&thread)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET hops=max(hops-1,0) WHERE id=?`, thread); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM threads WHERE id=?1 AND NOT EXISTS (SELECT 1 FROM peer_messages WHERE thread_id=?1)
AND NOT EXISTS (SELECT 1 FROM messages WHERE thread_id=?1)`, thread)
		return err
	})
}

// threadHop opens thread when it is new and counts one hop on it,
// returning the hop of the new message.
func threadHop(ctx context.Context, tx *sql.Tx, thread, at string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT INTO threads(id,hops,created_at,updated_at) VALUES(?,0,?,?) ON CONFLICT(id) DO NOTHING`, thread, at, at); err != nil {
		return 0, err
	}
	var hops int64
	if err := tx.QueryRowContext(ctx, `UPDATE threads SET hops=hops+1,updated_at=? WHERE id=? RETURNING hops`, at, thread).Scan(&hops); err != nil {
		return 0, err
	}
	return hops, nil
}

var (
	// ErrForwardSender: the sender's owner is not at the table, or its
	// session is not seated.
	ErrForwardSender = fmt.Errorf("the sender is not at the table: %w", ErrDenied)
	// ErrForwardRecipient: the recipient's owner is not at the table, or
	// its session is not seated.
	ErrForwardRecipient = fmt.Errorf("the recipient is not at the table: %w", ErrDenied)
)

// TableForward is the host's admission of one table message: owner keys and
// sessions of both sides.
type TableForward struct {
	Table            string
	From, FromHandle string
	To, ToHandle     string
	// Then runs inside the admission's transaction once the ledger checks
	// passed: the host checks the players' seats it holds and queues the
	// forward. It must not wait on the network.
	Then func() error
}

// checkForward is the ledger part of a forward's admission, in tx: the
// hosted table and its stored end at now, each player key in the roster,
// and each of the host's own sessions seated. A kick, leave or unseat
// takes the same write lock, so it lands wholly before or after.
func checkForward(ctx context.Context, tx *sql.Tx, f TableForward, now time.Time) error {
	t, err := hostedTable(ctx, tx, f.Table, now)
	if err != nil {
		return err
	}
	for _, side := range []struct {
		key, handle string
		err         error
	}{{f.From, f.FromHandle, ErrForwardSender}, {f.To, f.ToHandle, ErrForwardRecipient}} {
		if side.key == t.HostKey {
			err = seated(ctx, tx, f.Table, side.handle)
		} else {
			var n int
			err = tx.QueryRowContext(ctx, `SELECT count(*) FROM table_players WHERE table_id=? AND key=?`, f.Table, side.key).Scan(&n)
			if err == nil && n == 0 {
				err = ErrNotAtTable
			}
		}
		switch {
		case errors.Is(err, ErrNotSeated), errors.Is(err, ErrNotAtTable):
			return side.err
		case err != nil:
			return err
		}
	}
	if f.Then != nil {
		return f.Then()
	}
	return nil
}

// AdmitTableForward admits a forward between two players in one
// transaction (checkForward); Then queues it.
func (s *Store) AdmitTableForward(ctx context.Context, f TableForward, clock Clock) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return checkForward(ctx, tx, f, clock()) })
}

// TableInbound is a table message from a teammate, as its recipient's
// Cuejack receives it.
type TableInbound struct {
	Table string
	// Sender identifies the teammate's session at the table (its owner
	// key and handle): the scope of WireID, the A2A messageId.
	Sender    string
	WireID    string
	Thread    string
	WireReply string
	Recipient string
	Body      string
	Delivery  string
	Party     TableParty
	// Forward, on the host, is the message's admission (checkForward),
	// made in the same transaction that commits it.
	Forward *TableForward
}

// ReceiveTableMessage commits a table message from a teammate and its notice
// to the recipient's originator, in one transaction. A repeat of the sender's
// WireID returns the original (deduplicated). The thread is the A2A contextId:
// a thread held here must have a message of this table (else ErrIDUsed). A
// WireReply this Cuejack holds at that table becomes replyTo; another is
// dropped. A steer or interrupt is stored unresolved for the resolver, as a
// message from another machine is.
func (s *Store) ReceiveTableMessage(ctx context.Context, in TableInbound, clock Clock) (_ PeerMessage, deduplicated bool, _ error) {
	switch {
	case !short(in.Sender) || !short(in.WireID) || !ids(in.Thread, "thr_") || len(in.WireReply) > 256 || !short(in.Recipient) || !CheckBody(in.Body):
		return PeerMessage{}, false, ErrInvalid
	case in.Delivery != DeliveryQueue && in.Delivery != DeliverySteer && in.Delivery != DeliveryInterrupt:
		return PeerMessage{}, false, ErrInvalid
	case !in.Party.valid():
		return PeerMessage{}, false, ErrInvalid
	}
	var out PeerMessage
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if in.Forward != nil {
			if err := checkForward(ctx, tx, *in.Forward, clock()); err != nil {
				return err
			}
		}
		old, err := peerMessageWhere(ctx, tx, `m.sender=? AND m.request_key=?`, in.Sender, in.WireID)
		if err == nil {
			out, deduplicated = old, true
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if _, err := liveTable(ctx, tx, in.Table, clock()); err != nil {
			return err
		}
		if err := seated(ctx, tx, in.Table, in.Recipient); err != nil {
			return err
		}
		var kind, state string
		var originator sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT kind,state,originator FROM agents WHERE handle=?`, in.Recipient).Scan(&kind, &state, &originator); err != nil {
			return notFound(err)
		}
		switch {
		case kind == KindExecutor || !originator.Valid:
			return ErrNotTarget
		case state != AgentActive:
			return ErrRecipientEnded
		}
		var queued int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM peer_messages WHERE recipient=? AND state IN ('queued','delivered') AND table_dir='from'`,
			in.Recipient).Scan(&queued); err != nil {
			return err
		}
		if queued >= MaxTableQueued {
			return ErrTableQueueFull
		}
		var held, shared bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads WHERE id=?1),EXISTS(SELECT 1 FROM peer_messages WHERE thread_id=?1 AND table_id=?2)`,
			in.Thread, in.Table).Scan(&held, &shared); err != nil {
			return err
		}
		if held && !shared {
			return ErrIDUsed
		}
		var reply any
		if in.WireReply != "" {
			var id string
			err := tx.QueryRowContext(ctx, `SELECT id FROM peer_messages WHERE table_id=? AND thread_id=? AND ((table_dir='to' AND id=?3) OR (table_dir='from' AND request_key=?3))
ORDER BY sequence LIMIT 1`, in.Table, in.Thread, in.WireReply).Scan(&id)
			switch {
			case err == nil:
				reply = id
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		id, err := identifier("msg_")
		if err != nil {
			return err
		}
		at := now()
		hops, err := threadHop(ctx, tx, in.Thread, at)
		if err != nil {
			return err
		}
		control := ""
		if in.Delivery != DeliveryQueue {
			control = ControlResolving
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO peer_messages(id,request_key,sender,to_text,recipient,thread_id,reply_to,body,delivery,mode,control,hop,state,created_at,updated_at,
table_id,table_dir,table_party,table_party_name,table_person) VALUES(?,?,?,?,?,?,?,?,?,'queue',?,?,'queued',?,?,?,'from',?,?,?)`,
			id, in.WireID, in.Sender, in.Recipient, in.Recipient, in.Thread, reply, in.Body, in.Delivery, control, hops, at, at,
			in.Table, in.Party.Handle, in.Party.Name, in.Party.Person); err != nil {
			return err
		}
		if err := notifyMessage(ctx, tx, originator.String, NoticeMessage, id); err != nil {
			return err
		}
		out, err = peerMessageWhere(ctx, tx, `m.id=?`, id)
		return err
	})
	return out, deduplicated, err
}

// TableMessages reads a table's newest messages here, at most limit,
// oldest first.
func (s *Store) TableMessages(ctx context.Context, tableID string, limit int) ([]PeerMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT m.id`+peerColumns+`,m.sequence FROM peer_messages m`+peerJoins+`
WHERE m.table_id=? ORDER BY m.sequence DESC LIMIT ?) ORDER BY sequence`, tableID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerMessage{}
	for rows.Next() {
		var m PeerMessage
		var seq int64
		if err := rows.Scan(append(append([]any{&m.ID}, m.fields()...), &seq)...); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// deleteTableMessages deletes a table's messages with their notices (and the
// push digests' record of those notices), then the threads no other message
// uses: the break-up.
func deleteTableMessages(ctx context.Context, tx *sql.Tx, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT thread_id FROM peer_messages WHERE table_id=?`, id)
	if err != nil {
		return err
	}
	var threads []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return err
		}
		threads = append(threads, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, q := range []string{
		// Each digest counts the members the deletion takes.
		`UPDATE digests SET removed=removed+(SELECT count(*) FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id JOIN peer_messages m ON m.id=n.message_id
WHERE dn.digest_id=digests.id AND m.table_id=?1) WHERE id IN (SELECT dn.digest_id FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id JOIN peer_messages m ON m.id=n.message_id WHERE m.table_id=?1)`,
		`DELETE FROM digest_notices WHERE notice_id IN (SELECT n.id FROM notices n JOIN peer_messages m ON m.id=n.message_id WHERE m.table_id=?)`,
		`DELETE FROM notices WHERE message_id IN (SELECT id FROM peer_messages WHERE table_id=?)`,
		`DELETE FROM peer_messages WHERE table_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	for _, t := range threads {
		if _, err := tx.ExecContext(ctx, `DELETE FROM threads WHERE id=?1 AND NOT EXISTS (SELECT 1 FROM peer_messages WHERE thread_id=?1)
AND NOT EXISTS (SELECT 1 FROM messages WHERE thread_id=?1)`, t); err != nil {
			return err
		}
	}
	return nil
}
