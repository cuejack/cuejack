package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Steer states of a message bound to a running turn. SteerPending waits for
// its host's answer; the others are what the host journaled.
const (
	SteerPending = "pending"
	SteerSteered = "steered"
	// SteerNewTurn: the turn ended before the steer landed and the adapter
	// started a new turn with it that no prompt owns.
	SteerNewTurn = "new_turn"
	// SteerQueued: not delivered; the message waits for the next turn.
	SteerQueued = "queued"
	// SteerUnknown: the adapter may have taken it; it is never sent again.
	SteerUnknown = "unknown"
)

// Delivery notes, in the receipt and on the message.
const (
	// A queued message starts the task's next attempt, goes with the brief of
	// a task that has not started, or starts the turn after one of the task
	// that waits to start.
	noTurnNote      = "No turn of this task runs now, so the message starts the task's next turn."
	firstTurnNote   = "The task has not started, so the message goes with its brief in its first turn."
	waitingTurnNote = "A turn of this task waits to start, so the message starts the turn after it."
	// A steer while that turn waits is steered into it once it runs.
	waitingSteerNote = "A turn of this task waits to start. The message is steered into that turn when it runs; " +
		"if that turn ends first, the next turn takes it, or it is dropped with a notice if the task ended."
	unsupportedNote = "The executor's adapter does not support steering, so the message is queued: the task's next turn takes it."
	unknownCapsNote = "The capabilities of the executor's adapter are not known yet, so the message is queued: the task's next turn takes it."
)

// delivery is how a new message goes: its mode, the attempt a steer or
// interrupt is bound to, and why. A steer to a peer task (peer) has no
// executor steer state: its peer message carries it.
type delivery struct {
	mode, attempt, note string
	peer                bool
	// waits: a steer queued for the pending attempt (attempt) that binds to it
	// when the host acknowledges its prompt.
	waits bool
}

// peerSteerTarget decides a steer to a peer task from what the service
// observed of the peer's session: steer under the task's current attempt
// only when that is the attempt the service observed, it was delivered,
// and it is bound to the turn the peer runs now; else queue (a new attempt
// after it, so its own input comes first), with why. An attempt not yet
// delivered, or delivered in another turn, never gets a steer framed with
// its id.
func peerSteerTarget(ctx context.Context, tx *sql.Tx, t Task, p *PeerDelivery) (delivery, error) {
	if t.State == Working && p != nil && p.Mode == DeliverySteer && p.TurnID != "" {
		var state, turn string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(delivery,''),COALESCE(turn_id,'') FROM attempts WHERE id=?`, t.AttemptID).Scan(&state, &turn)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return delivery{}, err
		}
		switch {
		case p.AttemptID != t.AttemptID:
			return delivery{mode: DeliveryQueue, note: "The task's current attempt changed since Cuejack observed the peer, " +
				"so the message goes as a new attempt of the task after it."}, nil
		case state != PeerDelivered || turn != p.TurnID:
			return delivery{mode: DeliveryQueue, note: "The peer has not received attempt " + t.AttemptID + " in the turn it runs now, " +
				"so the message goes as a new attempt of the task after it."}, nil
		}
	}
	return peerSteerTargetOf(t, p), nil
}

func peerSteerTargetOf(t Task, p *PeerDelivery) delivery {
	switch {
	case t.State != Working:
		return delivery{mode: DeliveryQueue, note: "The peer's task is not working, so the message goes as a new attempt of the task."}
	case p == nil:
		return delivery{mode: DeliveryQueue, note: "Cuejack did not observe the peer's session, so the message goes as a new attempt of the task."}
	case p.Mode != DeliverySteer || p.TurnID == "":
		return delivery{mode: DeliveryQueue, note: clipText(cmpNote(p.Note, "No turn of the peer runs now")+
			" The message goes as a new attempt of the task.", 1024)}
	}
	return delivery{mode: DeliverySteer, attempt: t.AttemptID, peer: true,
		note: "Bound to the turn the peer runs now, under attempt " + t.AttemptID + " of the task. If that turn ends first, the peer gets it when it is idle."}
}

func cmpNote(note, fallback string) string {
	if note == "" {
		return fallback + "."
	}
	return note
}

// steerPeer sends a steer to a working peer task as a peer message from
// the originator's roster handle to the assignee, bound to the turn the
// service observed, framed with the task and its current attempt, and
// marks the task message sent with that attempt. It returns why it could
// not (no roster handle, too long, the peer's queue is full), sending
// nothing then.
func steerPeer(ctx context.Context, tx *sql.Tx, t Task, originator, id, text, turn string) (string, error) {
	var remote *RemoteParty
	sender, err := activeHandle(ctx, tx, originator)
	if errors.Is(err, sql.ErrNoRows) && strings.HasPrefix(originator, linkPrefix) {
		// Another machine's peer task: the steer comes from the link, as the
		// delegating session there.
		sender, remote, err = originator, &RemoteParty{Dir: RemoteFrom}, nil
		if err = tx.QueryRowContext(ctx, `SELECT COALESCE(remote_from,''),COALESCE(remote_from_name,'') FROM contexts WHERE id=?`, t.ContextID).
			Scan(&remote.Handle, &remote.Name); err == nil && remote.Handle == "" {
			err = sql.ErrNoRows
		}
		if err == nil {
			remote.Machine = remote.Handle[strings.IndexByte(remote.Handle, '@')+1:]
			if remote.ID, err = identifier("msg_"); err == nil {
				remote.Thread, err = identifier("thr_")
			}
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "Your session has no agent handle to steer from, so the message goes as a new attempt of the task.", nil
	} else if err != nil {
		return "", err
	}
	body := "Message for task " + t.ID + " (attempt " + t.AttemptID + ") that you work on. When it is done, report the task with these ids.\n" + text
	if !CheckBody(body) {
		return "The message is too long to steer, so it goes as a new attempt of the task.", nil
	}
	pm, _, err := sendLocked(ctx, tx, SendIn{Sender: sender, To: t.Assignee, Recipient: t.Assignee, Key: "task:" + id, Body: body,
		Delivery: DeliverySteer, Mode: DeliverySteer, TurnID: turn, Remote: remote, TaskMessage: id})
	switch {
	case errors.Is(err, ErrQueueFull), errors.Is(err, ErrSelf):
		return "The peer cannot take another message now, so the message goes as a new attempt of the task.", nil
	case err != nil:
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='sent',attempt_id=? WHERE id=?`, t.AttemptID, id); err != nil {
		return "", err
	}
	return "", event(ctx, tx, t.ID, t.AttemptID, "message.steer.peer", id+" as peer message "+pm.ID)
}

// steerTarget decides a steer to t: bound to the task's own running turn when
// its session's adapter advertises steering, else queue with the reason. An
// attempt runs only from its imported intent, which follows its adapter's
// initialize answer in the journal; only a ledger from before that rule can
// show a running attempt with unknown capabilities until its next import, and
// a message then queues saying so.
func steerTarget(ctx context.Context, tx *sql.Tx, t Task) (delivery, error) {
	note, err := idleNote(ctx, tx, t)
	if err != nil {
		return delivery{}, err
	}
	queue := delivery{mode: DeliveryQueue, note: note}
	if t.AttemptID == "" || t.CancelRequested {
		return queue, nil
	}
	var phase string
	var known, supported bool
	err = tx.QueryRowContext(ctx, `SELECT a.phase,s.capabilities IS NOT NULL,COALESCE(json_extract(s.capabilities,'$._meta.steering.supported'),0)
FROM attempts a JOIN sessions s ON s.id=a.session_id
WHERE a.id=? AND a.phase IN ('pending','running') AND a.interrupt_requested=0`, t.AttemptID).Scan(&phase, &known, &supported)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return queue, nil
	case err != nil:
		return delivery{}, err
	case phase == PhasePending && (supported || !known):
		// The turn that waits to start takes the steer once it runs
		// (bindWaitingSteers); its capabilities may not be known yet.
		return delivery{mode: DeliveryQueue, attempt: t.AttemptID, waits: true, note: waitingSteerNote}, nil
	case phase == PhasePending:
		return queue, nil
	case !known:
		return delivery{mode: DeliveryQueue, note: unknownCapsNote}, nil
	case !supported:
		return delivery{mode: DeliveryQueue, note: unsupportedNote}, nil
	}
	return delivery{mode: DeliverySteer, attempt: t.AttemptID,
		note: "Bound to the running turn of attempt " + t.AttemptID + ": the executor gets the message in that turn. If the turn ends first, its next turn takes it."}, nil
}

// idleNote says where a queued message to t goes when no turn of t runs.
func idleNote(ctx context.Context, tx *sql.Tx, t Task) (string, error) {
	if t.State == Submitted {
		return firstTurnNote, nil
	}
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts WHERE task_id=? AND phase='pending')`, t.ID).Scan(&pending)
	if err != nil {
		return "", err
	}
	if pending {
		return waitingTurnNote, nil
	}
	return noTurnNote, nil
}

// insertMessage stores a new queued message to a task with its delivery
// (fromCuejack: Cuejack wrote it, with no sender); a
// steer starts pending, bound to its attempt.
func insertMessage(ctx context.Context, tx *sql.Tx, id, taskID, originator, key, text, whenBusy, sender, thread string, hop int64, fromCuejack bool, d delivery) error {
	var steerAttempt, steer, senderV, threadV, note any
	switch {
	case d.mode == DeliverySteer && !d.peer:
		steerAttempt, steer = d.attempt, SteerPending
	case d.waits:
		steerAttempt = d.attempt // no steer state until its turn runs
	}
	if sender != "" {
		senderV, threadV = sender, thread
	}
	if d.note != "" {
		note = d.note
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO messages(id,task_id,originator,request_key,text,when_busy,state,sender,thread_id,hop,created_at,
delivery,delivery_note,steer_attempt,steer,from_cuejack) VALUES(?,?,?,?,?,?,'queued',?,?,?,?,?,?,?,?,?)`,
		id, taskID, originator, key, text, whenBusy, senderV, threadV, hop, now(), d.mode, note, steerAttempt, steer, fromCuejack)
	return err
}

// bindWaitingSteers binds the steers queued while attempt a waited to start to
// its turn, which now runs. They were never in a's prompt, so nothing is sent
// twice.
func bindWaitingSteers(ctx context.Context, tx *sql.Tx, a Attempt) error {
	var supported, stopping bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(s.capabilities,'$._meta.steering.supported'),0),
a.interrupt_requested=1 OR t.cancel_requested=1
FROM attempts a JOIN sessions s ON s.id=a.session_id JOIN tasks t ON t.id=a.task_id WHERE a.id=?`, a.ID).Scan(&supported, &stopping)
	if err != nil {
		return err
	}
	where := `WHERE steer_attempt=? AND steer IS NULL AND state='queued'`
	if !supported || stopping {
		note := unsupportedNote
		if stopping {
			note = noTurnNote
		}
		_, err := tx.ExecContext(ctx, `UPDATE messages SET steer_attempt=NULL,delivery_note=? `+where, note, a.ID)
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM messages `+where+` ORDER BY sequence`, a.ID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	note := "Bound to the running turn of attempt " + a.ID + ": the executor gets the message in that turn. If the turn ends first, its next turn takes it."
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET delivery=?,steer=?,delivery_note=? WHERE id=?`, DeliverySteer, SteerPending, note, id); err != nil {
			return err
		}
		if err := event(ctx, tx, a.TaskID, a.ID, "message.steer.bound", id); err != nil {
			return err
		}
	}
	return nil
}

// ObservedSteer is the host's answer to a steer: its outcome and why.
type ObservedSteer struct {
	MessageID string
	Outcome   string
	Reason    string
}

// steered applies the host's answer to a pending steer bound to a. Steered, a
// new turn or an unknown outcome: the message is sent with a, once (it may
// have reached the executor, so it is never sent again).
func steered(ctx context.Context, tx *sql.Tx, a Attempt, o ObservedSteer) error {
	m, err := messageWhere(ctx, tx, `id=?`, o.MessageID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.SteerAttempt != a.ID || m.Steer != SteerPending || m.State != "queued" {
		return nil // a repeat, or not a steer of this attempt
	}
	note := ""
	switch o.Outcome {
	case SteerSteered:
		note = "Steered into the running turn of attempt " + a.ID + "."
	case SteerNewTurn:
		note = "The turn of attempt " + a.ID + " ended before the steer landed. The executor got the message in a new turn that no prompt owns; " +
			"its activity shows after that attempt's idle end."
	case SteerUnknown:
		note = "Cuejack does not know whether the executor got the message in the turn of attempt " + a.ID + " (" + o.Reason + "). It is not sent again."
	default:
		why := o.Reason
		if why == "" {
			why = "the steer was not delivered"
		}
		note = clipText("Not steered: "+why+". The message is queued: the task's next turn takes it.", 1024)
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET steer=?,delivery=?,delivery_note=? WHERE id=?`, SteerQueued, DeliveryQueue, note, m.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, m.TaskID, a.ID, "message.steer.queued", m.ID+": "+why); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM tasks WHERE id=?`, m.TaskID).Scan(&state); err != nil {
			return err
		}
		if !Terminal(state) {
			return nil
		}
		// The task ended while the steer was in flight: drop it now.
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='dropped' WHERE id=?`, m.ID); err != nil {
			return err
		}
		if err := event(ctx, tx, m.TaskID, "", "message.dropped", m.ID); err != nil {
			return err
		}
		return tellDropped(ctx, tx, state, m)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='sent',attempt_id=?,steer=?,delivery_note=? WHERE id=?`,
		a.ID, o.Outcome, clipText(note, 1024), m.ID); err != nil {
		return err
	}
	detail := m.ID
	if o.Reason != "" {
		detail += ": " + o.Reason
	}
	if err := event(ctx, tx, m.TaskID, a.ID, "message.steer."+o.Outcome, detail); err != nil {
		return err
	}
	if o.Outcome == SteerUnknown {
		if err := steerUnknown(ctx, tx, m.ID); err != nil {
			return err
		}
	}
	if o.Outcome == SteerUnknown && m.FromCuejack {
		// Never sent again (an unknown steer), so the executor may not know of
		// the refusal: its originator is told, once, whatever the task's
		// state.
		why := o.Reason
		if why == "" {
			why = "no answer from the adapter"
		}
		return notifyDetail(ctx, tx, m.TaskID, a.ID, NoticeSibling, "unconfirmed:"+m.ID,
			fmt.Sprintf("Cuejack does not know whether the executor of task %s got a refusal (%s); delivery is unconfirmed and it is not sent again: %s",
				m.TaskID, why, m.Text))
	}
	return nil
}

// SteerControl is a pending steer to relay: the message and the attempt
// whose turn it goes into.
type SteerControl struct {
	Message Message
	TaskID  string
	Attempt string
	// Files are the message's file uses, loaded with it.
	Files []FileUse
}

// steers lists the session's pending steers, oldest first.
func (s *Store) steers(ctx context.Context, sessionID string) ([]SteerControl, error) {
	rows, err := s.query(ctx, `SELECT `+messageColumns+` FROM messages WHERE steer='pending' AND state='queued'
AND steer_attempt IN (SELECT id FROM attempts WHERE session_id=?) ORDER BY sequence`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SteerControl
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, SteerControl{Message: m, TaskID: m.TaskID, Attempt: m.SteerAttempt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ids := make([]string, len(out))
	for i, st := range out {
		ids[i] = st.Message.ID
	}
	uses, err := usesOf(ctx, s.db, OwnerMessage, ids...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Files = uses[out[i].Message.ID]
	}
	return out, nil
}
