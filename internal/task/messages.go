package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Why a message is refused as a conflict; each wraps ErrConflict.
var (
	// ErrKeyReused: the key names another message (task, text or whenBusy).
	ErrKeyReused = fmt.Errorf("the key was used for a different message: %w", ErrConflict)
	// ErrTaskEnded: the task is terminal; follow-up work is a new task.
	ErrTaskEnded = fmt.Errorf("the task ended: %w", ErrConflict)
	// ErrAwaitsOwner: the task waits for owner resolution.
	ErrAwaitsOwner = fmt.Errorf("the task waits for owner resolution: %w", ErrConflict)
	// ErrCancelRequested: the task has a cancel request.
	ErrCancelRequested = fmt.Errorf("the task has a cancel request: %w", ErrConflict)
	// ErrPeerNotWaiting: a peer task takes a message only while working or
	// waiting for a report.
	ErrPeerNotWaiting = fmt.Errorf("the peer task takes no message now: %w", ErrConflict)
)

// Message gives input to a non-terminal task. whenBusy decides how:
// steer (the default) goes into the task's own running turn when its
// executor's adapter supports steering (the driver relays it; Controls),
// else it waits for the task's next turn; followUp waits; reject is refused
// while the session is busy; interrupt also asks the host to end the task's
// own running turn (relayed as a cancel of that attempt), else it waits.
// The message records the delivery in effect and why. The originator's
// request key makes a repeat return the original message; with in.Recent
// set, so does the same text and whenBusy to the same task within that
// window (an omitted whenBusy is steer), and deduplicated reports it.
func (s *Store) Message(ctx context.Context, in MessageIn) (_ Message, deduplicated bool, _ error) {
	if in.WhenBusy == "" {
		in.WhenBusy = Steer
	}
	if err := in.check(); err != nil {
		return Message{}, false, err
	}
	var out Message
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, found, err := linked(ctx, tx, in.Receipt, ReceiptMessage, func() (string, error) {
			var err error
			out, deduplicated, err = message(ctx, tx, in)
			return in.TaskID, err
		})
		if found {
			// The original, which its receipt names by the key.
			out, deduplicated, err = messageBefore(ctx, tx, in)
		}
		return err
	})
	return out, deduplicated, err
}

// message admits a message in tx (Message).
func message(ctx context.Context, tx *sql.Tx, in MessageIn) (out Message, deduplicated bool, _ error) {
	// A message to a swarm's parent goes to its finalizer (swarm-end.md).
	public := in.TaskID
	inbox, err := swarmInbox(ctx, tx, in.TaskID)
	if err != nil {
		return Message{}, false, err
	}
	err = func() error {
		var err error
		out, deduplicated, err = messageBefore(ctx, tx, in)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		t, err := owned(ctx, tx, in.Originator, in.TaskID)
		if err != nil {
			return err
		}
		if err := fenced(t, in.AttemptID, in.Generation); err != nil {
			return err
		}
		if inbox != "" {
			// The parent's own state first; then the finalizer's task
			// takes the message as its own originator's.
			switch {
			case Terminal(t.State):
				return ErrTaskEnded
			case t.CancelRequested:
				return ErrCancelRequested
			}
			if t, err = load(ctx, tx, inbox); err != nil {
				return err
			}
			in.TaskID = inbox
		}
		if t.Assignee != "" && (in.WhenBusy == Reject || in.WhenBusy == Interrupt) {
			return ErrPeerMode
		}
		// A terminal task accepts nothing (A2A); follow-up work is a new task.
		// Owner resolution cannot be bypassed by a message.
		switch {
		case Terminal(t.State):
			return ErrTaskEnded
		case t.Reason == ReasonOwnerResolution:
			return ErrAwaitsOwner
		case t.CancelRequested:
			return ErrCancelRequested
		}
		busy, err := sessionBusy(ctx, tx, t)
		if err != nil {
			return err
		}
		if busy && in.WhenBusy == Reject {
			return ErrBusy
		}
		d := delivery{mode: DeliveryQueue}
		switch {
		case t.Assignee != "":
			if in.WhenBusy == Steer {
				if d, err = peerSteerTarget(ctx, tx, t, in.Peer); err != nil {
					return err
				}
			}
		case in.WhenBusy == Steer:
			if d, err = steerTarget(ctx, tx, t); err != nil {
				return err
			}
		case in.WhenBusy == Interrupt, in.WhenBusy == FollowUp:
			// An interrupt acts only on the task's own running turn; a turn
			// that is not running yet, or another task's, leaves it a followUp.
			// Either says where it goes when no turn of the task runs.
			if busy && t.AttemptID != "" {
				if err := tx.QueryRowContext(ctx, `SELECT id FROM attempts WHERE id=? AND phase='running'`, t.AttemptID).Scan(&d.attempt); err != nil &&
					!errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			switch {
			case d.attempt == "":
				if d.note, err = idleNote(ctx, tx, t); err != nil {
					return err
				}
			case in.WhenBusy == Interrupt:
				d.mode = DeliveryInterrupt
			default:
				d.attempt = "" // a followUp waits for the running turn to end
			}
		}
		id, err := identifier("msg_")
		if err != nil {
			return err
		}
		if err := insertMessage(ctx, tx, id, t.ID, in.Originator, in.Key, in.Text, in.WhenBusy, "", "", 0, false, d); err != nil {
			return err
		}
		if _, err := insertUses(ctx, tx, OwnerMessage, id, t.ContextID, in.Files, nil); err != nil {
			return err
		}
		if err := event(ctx, tx, t.ID, "", "message.queued", id+" ("+d.mode+")"); err != nil {
			return err
		}
		if t.Assignee != "" {
			if d.mode == DeliverySteer {
				why, err := steerPeer(ctx, tx, t, in.Originator, id, in.Text, in.Peer.TurnID)
				if err != nil {
					return err
				}
				if why == "" {
					out, err = messageByKey(ctx, tx, in.Originator, in.Key)
					return err
				}
				// Not steered after all: a new attempt carries it.
				if _, err := tx.ExecContext(ctx, `UPDATE messages SET delivery=?,delivery_note=? WHERE id=?`, DeliveryQueue, why, id); err != nil {
					return err
				}
			}
			if err := peerMessage(ctx, tx, t, id); err != nil {
				return err
			}
			out, err = messageByKey(ctx, tx, in.Originator, in.Key)
			return err
		}
		if d.mode == DeliveryInterrupt {
			if _, err := tx.ExecContext(ctx, `UPDATE attempts SET interrupt_requested=1 WHERE id=?`, d.attempt); err != nil {
				return err
			}
			if err := event(ctx, tx, t.ID, d.attempt, "attempt.interrupt.requested", "message "+id); err != nil {
				return err
			}
		}
		out, err = messageByKey(ctx, tx, in.Originator, in.Key)
		return err
	}()
	if inbox != "" && out.TaskID == inbox {
		out.TaskID, out.ToParent = public, true
	}
	return out, deduplicated, err
}

// check names each field the agent gave that breaks a rule (Invalid); a
// field only the service sets is plain ErrInvalid.
func (in MessageIn) check() error {
	if in.Recent < 0 ||
		(in.Receipt != nil && (!in.Receipt.valid() || in.Receipt.Key != in.Key || in.Recent != 0 || in.Generation == nil)) {
		return ErrInvalid
	}
	var c causes
	c.short("originator", in.Originator)
	c.short("key", in.Key)
	switch {
	case len(in.Text) > 256<<10:
		c.add(Cause{Field: "text", Rule: RuleTooLong, Size: len(in.Text), Limit: 256 << 10})
	case strings.TrimSpace(in.Text) == "":
		c.add(Cause{Field: "text", Rule: RuleMissing})
	}
	switch in.WhenBusy {
	case FollowUp, Steer, Reject, Interrupt:
	default:
		c.add(Cause{Field: "delivery", Rule: RuleBadValue, Given: in.WhenBusy})
	}
	return c.err()
}

// FindMessage returns an earlier matching message before live delivery is
// observed. A different request under the key is ErrKeyReused; no match is
// ErrNotFound. The bool marks a match within Recent. Message repeats this
// lookup in its transaction.
func (s *Store) FindMessage(ctx context.Context, in MessageIn) (Message, bool, error) {
	if in.WhenBusy == "" {
		in.WhenBusy = Steer
	}
	if err := in.check(); err != nil {
		return Message{}, false, err
	}
	return messageBefore(ctx, s.db, in)
}

func messageBefore(ctx context.Context, q querier, in MessageIn) (Message, bool, error) {
	// A swarm parent's messages are its finalizer's (message): a repeat
	// finds the original there, named by the parent.
	inbox, err := swarmInbox(ctx, q, in.TaskID)
	if err != nil {
		return Message{}, false, err
	}
	if inbox == "" {
		// A swarm member's task is its parent's only: a caller's request
		// names the parent, never the member (no replay finds it).
		var other bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks t JOIN swarm_members m ON m.context_id=t.context_id
WHERE t.id=? AND COALESCE(t.route,t.originator)<>?)`, in.TaskID, in.Originator).Scan(&other); err != nil {
			return Message{}, false, err
		}
		if other {
			return Message{}, false, ErrNotFound
		}
		return messageFound(ctx, q, in)
	}
	public := in.TaskID
	in.TaskID = inbox
	out, dedup, err := messageFound(ctx, q, in)
	if out.TaskID == inbox {
		out.TaskID, out.ToParent = public, true
	}
	return out, dedup, err
}

// messageFound is messageBefore for the task that takes the message.
func messageFound(ctx context.Context, q querier, in MessageIn) (Message, bool, error) {
	old, err := messageByKey(ctx, q, in.Originator, in.Key)
	if err == nil {
		if old.TaskID != in.TaskID || old.Text != in.Text || old.WhenBusy != in.WhenBusy {
			return Message{}, false, ErrKeyReused
		}
		if same, err := sameFiles(ctx, q, OwnerMessage, old.ID, in.Files); err != nil || !same {
			return Message{}, false, errors.Join(err, ErrKeyReused)
		}
		return old, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Message{}, false, err
	}
	if in.Recent == 0 {
		return Message{}, false, ErrNotFound
	}
	id, err := recent(ctx, q, recentMessage, in.Originator, in.TaskID, recentSince(in.Recent), in.Text, in.WhenBusy, filesSig(in.Files))
	switch {
	case err != nil:
		return Message{}, false, err
	case id == "":
		return Message{}, false, ErrNotFound
	}
	out, err := messageWhere(ctx, q, `id=?`, id)
	return out, true, err
}

// sessionBusy reports whether the task cannot take a turn now: it has not
// started yet, or its session has a turn in progress or blocked.
func sessionBusy(ctx context.Context, tx *sql.Tx, t Task) (bool, error) {
	if t.State == Submitted {
		return true, nil
	}
	var unsettled int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM attempts a JOIN sessions s ON s.id=a.session_id
WHERE s.context_id=? AND `+unsettledSQL, t.ContextID).Scan(&unsettled)
	if err != nil || unsettled > 0 {
		return unsettled > 0, err
	}
	// A task its session's own work holds keeps the session: for others, and
	// for itself while that work runs.
	held, err := holderIn(ctx, tx, t.ContextID)
	return held.taskID != "" && (held.live || held.taskID != t.ID), err
}

// MessageOf returns the originator's message with the request key;
// ErrNotFound for none.
func (s *Store) MessageOf(ctx context.Context, originator, key string) (Message, error) {
	return messageByKey(ctx, s.db, originator, key)
}

func messageByKey(ctx context.Context, q querier, originator, key string) (Message, error) {
	return messageWhere(ctx, q, `originator=? AND request_key=?`, originator, key)
}

const messageColumns = `id,task_id,request_key,text,when_busy,state,COALESCE(attempt_id,''),COALESCE(sender,''),COALESCE(thread_id,''),hop,created_at,
COALESCE(delivery,''),COALESCE(delivery_note,''),COALESCE(steer_attempt,''),COALESCE(steer,''),from_cuejack,
` + senderMember

// senderMember is the member name of a message's sender when the sender
// and the message's task are members of one swarm, else empty.
const senderMember = `COALESCE((SELECT s.name FROM agents a JOIN swarm_members s ON s.context_id=a.native_key
JOIN swarm_members r ON r.parent_task=s.parent_task JOIN tasks rt ON rt.context_id=r.context_id
WHERE a.kind='executor' AND a.handle=messages.sender AND rt.id=messages.task_id),'')`

func scanMessage(row scanner) (Message, error) {
	var m Message
	err := row.Scan(&m.ID, &m.TaskID, &m.Key, &m.Text, &m.WhenBusy, &m.State, &m.AttemptID, &m.Sender, &m.Thread, &m.Hop, &m.CreatedAt,
		&m.Delivery, &m.DeliveryNote, &m.SteerAttempt, &m.Steer, &m.FromCuejack, &m.SenderMember)
	return m, notFound(err)
}

func messageWhere(ctx context.Context, q querier, where string, args ...any) (Message, error) {
	return scanMessage(q.QueryRowContext(ctx, `SELECT `+messageColumns+` FROM messages WHERE `+where, args...))
}

// MessageByID reads one message.
func (s *Store) MessageByID(ctx context.Context, id string) (Message, error) {
	return messageWhere(ctx, s.db, `id=?`, id)
}

// Messages lists a task's messages in order.
func (s *Store) Messages(ctx context.Context, taskID string) ([]Message, error) {
	return readMessages(ctx, s.db, taskID)
}

func readMessages(ctx context.Context, q querier, taskID string) ([]Message, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+messageColumns+` FROM messages WHERE task_id=? ORDER BY sequence`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
