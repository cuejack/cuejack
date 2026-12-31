package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// ContextPeer is the kind of a context that assigns its tasks to a live
// peer session; the other kind, "executor" (the default),
// runs a Cuejack-hosted session.
const ContextPeer = "peer"

// Delivery states of a peer attempt. A peer is never sent an attempt twice
// on its own: unsent and refused may be sent, delivered never again, and an
// unknown one waits for the owner unless its original receipt shows.
const (
	PeerUnsent    = "unsent"    // not handed to a transport, or handed and not yet confirmed
	PeerRefused   = "refused"   // the harness said no before taking it: it may be sent again
	PeerDelivered = "delivered" // the receipt (ack, push receipt) is confirmed
	PeerUnknown   = "unknown"   // a send was made and its outcome is not known
)

// Notice kinds of peer tasks. Assigned and cancelling go to the peer (the
// assignee's originator), declined to the task's originator.
const (
	NoticeAssigned   = "assigned"
	NoticeCancelling = "cancelling"
	NoticeDeclined   = "declined"
)

// Cancel bases of a canceled peer task.
const (
	BasisConfirmed = "confirmed"
	BasisClosed    = "closed-without-stop-evidence"
)

// peerKinds are the notices a claim never moves: they go to the peer, not
// to the task's originator role.
const peerKinds = `('assigned','cancelling')`

// assignee checks that handle may take a task from delegator: a session or
// joined agent that has not ended and is not the delegator itself. It
// returns the assignee's originator, whose notice stream carries the task.
func assignee(ctx context.Context, tx *sql.Tx, handle, delegator string) (string, error) {
	var kind, state string
	var originator sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT kind,state,originator FROM agents WHERE handle=?`, handle).Scan(&kind, &state, &originator); err != nil {
		return "", notFound(err)
	}
	switch {
	case kind == KindExecutor || !originator.Valid:
		return "", ErrNotTarget
	case state != AgentActive:
		return "", ErrRecipientEnded
	case originator.String == delegator:
		return "", ErrSelf
	}
	return originator.String, nil
}

// peerContext opens a peer context for in.Assignee, or checks that a
// continued one (in.ContextID) is the originator's, open, and assigned to
// the same handle.
func peerContext(ctx context.Context, tx *sql.Tx, in Delegate) (Context, error) {
	if in.ContextID != "" {
		c, err := contextByID(ctx, tx, in.ContextID)
		switch {
		case err != nil:
			return c, err
		case c.Originator != in.Originator:
			return c, ErrNotFound
		case c.Kind != ContextPeer || c.Assignee != in.Assignee:
			return c, ErrInvalid
		case c.Closed:
			return c, ErrConflict
		}
		_, err = assignee(ctx, tx, c.Assignee, in.Originator)
		return c, err
	}
	if _, err := assignee(ctx, tx, in.Assignee, in.Originator); err != nil {
		return Context{}, err
	}
	id, err := identifier("ctx_")
	if err != nil {
		return Context{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO contexts(id,originator,profile,cwd,created_at,kind,assignee,remote_from,remote_from_name) VALUES(?,?,'','',?,'peer',?,?,?)`,
		id, in.Originator, now(), in.Assignee, nullable(in.From), nullable(in.FromName)); err != nil {
		return Context{}, err
	}
	return contextByID(ctx, tx, id)
}

// newPeerAttempt makes the task's next attempt: one delivery of text (the
// brief, or the originator's message messageID) to the assignee, as an
// assigned notice on its stream. The attempt governs the task from now.
func newPeerAttempt(ctx context.Context, tx *sql.Tx, t Task, text, messageID string) (Attempt, error) {
	var handle string
	if err := tx.QueryRowContext(ctx, `SELECT assignee FROM contexts WHERE id=?`, t.ContextID).Scan(&handle); err != nil {
		return Attempt{}, err
	}
	to, err := assignee(ctx, tx, handle, "")
	if err != nil {
		return Attempt{}, err
	}
	a := Attempt{TaskID: t.ID, Generation: t.Generation, Text: text, Phase: PhasePending, Delivery: PeerUnsent, MessageID: messageID, CreatedAt: now()}
	if a.ID, err = identifier("att_"); err != nil {
		return a, err
	}
	if a.Nonce, err = identifier("n_"); err != nil {
		return a, err
	}
	var message any
	if messageID != "" {
		message = messageID
	}
	// The uses this delivery carries: its message's, else its brief's.
	kind, owner := OwnerBrief, t.ID
	if messageID != "" {
		kind, owner = OwnerMessage, messageID
	}
	uses, err := usesOf(ctx, tx, kind, owner)
	if err != nil {
		return a, err
	}
	carried := []string{}
	for _, u := range uses[owner] {
		carried = append(carried, u.ID)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO attempts(id,task_id,generation,nonce,text,message_id,phase,delivery,created_at,files)
VALUES(?,?,?,?,?,?,'pending','unsent',?,?)`, a.ID, a.TaskID, a.Generation, a.Nonce, a.Text, message, a.CreatedAt, jsonList(carried)); err != nil {
		return a, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET current_attempt=?,latest_plan=NULL,plan_revision=plan_revision+(latest_plan IS NOT NULL),updated_at=? WHERE id=?`, a.ID, now(), t.ID); err != nil {
		return a, err
	}
	if err := event(ctx, tx, t.ID, a.ID, "attempt.created", "to peer "+handle); err != nil {
		return a, err
	}
	id, err := identifier("ntc_")
	if err != nil {
		return a, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,kind,fact,task_id,attempt_id,created_at) VALUES(?,?,'assigned',?,?,?,?)`,
		id, to, "assigned:"+a.ID, t.ID, a.ID, now())
	return a, err
}

// handed records the first time each notice was handed to anyone: a read,
// a poll or a push digest. A peer task whose assigned notice was never
// handed over can be canceled at once.
func handed(ctx context.Context, tx *sql.Tx, notices []Notice) error {
	at := now()
	for _, n := range notices {
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET handed_at=? WHERE id=? AND handed_at IS NULL`, at, n.ID); err != nil {
			return err
		}
	}
	return nil
}

// peerAcked applies the receipt of an assigned notice (its ack, or a push
// receipt): the attempt is delivered, bound to turnID when the transport
// knows the native turn that carries it, and its task works on. A receipt
// that shows after an unknown outcome is that attempt's evidence, and lifts
// the owner-resolution wait it caused. Nothing is sent again either way.
func peerAcked(ctx context.Context, tx *sql.Tx, noticeID, turnID string, turnRunning *bool) error {
	var kind, attemptID, originator string
	if err := tx.QueryRowContext(ctx, `SELECT kind,COALESCE(attempt_id,''),originator FROM notices WHERE id=?`, noticeID).Scan(&kind, &attemptID, &originator); err != nil {
		return notFound(err)
	}
	if kind != NoticeAssigned || attemptID == "" {
		return nil
	}
	a, err := attemptByID(ctx, tx, attemptID)
	if err != nil {
		return err
	}
	var turn any
	if turnID != "" && len(turnID) <= 256 {
		turn = turnID
	}
	if a.Delivery == PeerDelivered {
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET turn_id=COALESCE(turn_id,?) WHERE id=?`, turn, a.ID); err != nil {
			return err
		}
		return endedEarlier(ctx, tx, originator, a.ID, turnID, turnRunning)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE attempts SET delivery='delivered',turn_id=COALESCE(turn_id,?),
phase=CASE phase WHEN 'pending' THEN 'running' ELSE phase END WHERE id=?`, turn, a.ID); err != nil {
		return err
	}
	if err := deliveryKnown(ctx, tx, a.ID); err != nil {
		return err
	}
	if err := event(ctx, tx, a.TaskID, a.ID, "attempt.delivered", turnID); err != nil {
		return err
	}
	t, err := current(ctx, tx, a)
	if err != nil || t == nil {
		return err
	}
	if t.State == Submitted || t.Reason == ReasonOwnerResolution {
		if t.Reason == ReasonOwnerResolution {
			if err := supersede(ctx, tx, t.ID, NoticeUncertain); err != nil {
				return err
			}
		}
		if err := setState(ctx, tx, t.ID, Working, ""); err != nil {
			return err
		}
	}
	return endedEarlier(ctx, tx, originator, a.ID, turnID, turnRunning)
}

// endedEarlier applies end evidence that arrived before or with the
// receipt that bound the attempt to its turn: the reader's own word that
// the turn it names is not running (the ack is end evidence in itself), or
// a turn the session already reported as ended. A missing record is never
// read as ended; a later report of the turn's end, or of a newer turn,
// still ends it (observedTurns).
func endedEarlier(ctx context.Context, tx *sql.Tx, originator, attemptID, turnID string, turnRunning *bool) error {
	a, err := attemptByID(ctx, tx, attemptID)
	if err != nil || a.TurnID == "" || a.Phase != PhaseRunning {
		return err
	}
	if turnRunning != nil && !*turnRunning && a.TurnID == turnID {
		return peerTurnEnded(ctx, tx, a)
	}
	var ended bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_turns WHERE originator=? AND turn_id=? AND ended=1)`,
		originator, a.TurnID).Scan(&ended); err != nil || !ended {
		return err
	}
	return peerTurnEnded(ctx, tx, a)
}

// digestAttempts lists the peer attempts a digest's assigned notices carry.
func digestAttempts(ctx context.Context, tx *sql.Tx, digestID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT n.attempt_id FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id
WHERE dn.digest_id=? AND n.kind='assigned' AND n.attempt_id IS NOT NULL`, digestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// refused records that a push digest was not taken: the session proved it
// (a rejection), or the owner confirmed it never arrived (an owner release).
// Its unconfirmed peer attempts may be sent again; one whose unknown outcome
// held its task for the owner lets the task go on.
func refused(ctx context.Context, tx *sql.Tx, digestID string) error {
	ids, err := digestAttempts(ctx, tx, digestID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		a, err := attemptByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if a.Delivery != PeerUnsent && a.Delivery != PeerUnknown {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE attempts SET delivery=? WHERE id=?`, PeerRefused, a.ID); err != nil {
			return err
		}
		if err := deliveryKnown(ctx, tx, a.ID); err != nil {
			return err
		}
		t, err := current(ctx, tx, a)
		if err != nil {
			return err
		}
		if a.Delivery == PeerUnknown && t != nil && t.Reason == ReasonOwnerResolution {
			var worked bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM attempts WHERE task_id=? AND delivery='delivered')`, t.ID).Scan(&worked); err != nil {
				return err
			}
			state := Submitted
			if worked {
				state = Working
			}
			if err := supersede(ctx, tx, t.ID, NoticeUncertain); err != nil {
				return err
			}
			if err := setState(ctx, tx, t.ID, state, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

// DigestSent records that the transport answered a digest's send without an
// error: its receipt may still be on its way, so a reconcile that finds none
// yet holds nothing for the owner (DigestUnconfirmed). It marks only the
// incarnation sequence that the send was made for.
func (s *Store) DigestSent(ctx context.Context, digestID string, sequence int64) error {
	_, err := s.exec(ctx, `UPDATE digests SET sent=1 WHERE id=? AND sequence=? AND phase='sending'`, digestID, sequence)
	return err
}

// DigestUnconfirmed records that the receipt check of a digest whose send
// outcome is unknown (its transport never answered: an error, or a crash
// between the send intent and the answer) found no receipt: each of its
// unknown peer attempts puts its task in input-required(owner-resolution).
// It is never re-sent. A digest the transport answered waits for its
// receipt instead.
func (s *Store) DigestUnconfirmed(ctx context.Context, digestID string, sequence int64) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var sent bool
		if err := tx.QueryRowContext(ctx, `SELECT sent FROM digests WHERE id=? AND sequence=? AND phase='sending'`, digestID, sequence).Scan(&sent); err != nil || sent {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		ids, err := digestAttempts(ctx, tx, digestID)
		if err != nil {
			return err
		}
		for _, id := range ids {
			a, err := attemptByID(ctx, tx, id)
			if err != nil {
				return err
			}
			if a.Delivery == PeerUnknown {
				if err := peerUncertain(ctx, tx, a); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// PeerUnknown records a pull session's report that it may have shown an
// assigned notice (a submit claim) but cannot prove it (no marker in its
// transcript): the attempt is unknown and its task waits for the owner. It
// is never shown again on its own. Notices must be routed to originator.
func (s *Store) PeerUnknown(ctx context.Context, originator string, noticeIDs []string) error {
	if !short(originator) || len(noticeIDs) == 0 || len(noticeIDs) > 100 {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range noticeIDs {
			var owner, kind, attemptID string
			if err := tx.QueryRowContext(ctx, `SELECT originator,kind,COALESCE(attempt_id,'') FROM notices WHERE id=?`, id).
				Scan(&owner, &kind, &attemptID); err != nil {
				return notFound(err)
			}
			if owner != originator || kind != NoticeAssigned {
				return ErrNotFound
			}
			a, err := attemptByID(ctx, tx, attemptID)
			if err != nil {
				return err
			}
			if a.Delivery == PeerDelivered {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE attempts SET delivery='unknown' WHERE id=?`, a.ID); err != nil {
				return err
			}
			if err := deliveryUnknown(ctx, tx, a.ID); err != nil {
				return err
			}
			a.Delivery = PeerUnknown
			if err := peerUncertain(ctx, tx, a); err != nil {
				return err
			}
			// Withdrawn from the stream: only the owner decides now.
			if _, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE id=? AND acked_at IS NULL`, now(), id); err != nil {
				return err
			}
		}
		return nil
	})
}

// peerUncertain puts the task an unknown attempt governs in
// input-required(owner-resolution) and tells its originator.
func peerUncertain(ctx context.Context, tx *sql.Tx, a Attempt) error {
	t, err := current(ctx, tx, a)
	if err != nil || t == nil || t.Reason == ReasonOwnerResolution {
		return err
	}
	if err := setState(ctx, tx, t.ID, InputRequired, ReasonOwnerResolution); err != nil {
		return err
	}
	if err := event(ctx, tx, t.ID, a.ID, "attempt.delivery.unknown", "the delivery cannot be confirmed; it is never sent again"); err != nil {
		return err
	}
	return notify(ctx, tx, t.ID, a.ID, "", NoticeUncertain, "uncertain:"+a.ID)
}

// PeerTurn is a delivered peer attempt bound to a native turn that has not
// ended.
type PeerTurn struct {
	AttemptID string
	TurnID    string
}

// PeerTurns lists the running peer attempts of originator's sessions that
// are bound to a turn: the turns whose end Cuejack watches.
func (s *Store) PeerTurns(ctx context.Context, originator string) ([]PeerTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.turn_id FROM attempts a JOIN tasks t ON t.id=a.task_id JOIN contexts c ON c.id=t.context_id
JOIN agents g ON g.handle=c.assignee WHERE g.originator=? AND a.phase='running' AND a.turn_id IS NOT NULL ORDER BY a.sequence`, originator)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PeerTurn
	for rows.Next() {
		var p PeerTurn
		if err := rows.Scan(&p.AttemptID, &p.TurnID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PeerTurnOriginators lists the originators whose prefix is one of
// prefixes and that have a watched peer turn (PeerTurns).
func (s *Store) PeerTurnOriginators(ctx context.Context, prefixes []string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT g.originator FROM attempts a JOIN tasks t ON t.id=a.task_id JOIN contexts c ON c.id=t.context_id
JOIN agents g ON g.handle=c.assignee WHERE a.phase='running' AND a.turn_id IS NOT NULL
AND EXISTS (SELECT 1 FROM json_each(?) p WHERE substr(g.originator,1,length(p.value))=p.value) ORDER BY g.originator`, jsonList(prefixes))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// PeerTurnEnded records that the native turn bound to a peer attempt ended
// (trusted evidence from the peer's harness). The attempt ends; if it still
// governs a working task, the task waits as input-required(no-report),
// also under a cancel request: only a decline or a close cancels a peer
// task. A later report for the attempt still completes it.
func (s *Store) PeerTurnEnded(ctx context.Context, attemptID, turnID string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		a, err := attemptByID(ctx, tx, attemptID)
		if err != nil {
			return err
		}
		if a.TurnID != turnID {
			return ErrConflict
		}
		return peerTurnEnded(ctx, tx, a)
	})
}

func peerTurnEnded(ctx context.Context, tx *sql.Tx, a Attempt) error {
	if err := setPhase(ctx, tx, a, PhaseEnded, PhaseRunning); err != nil {
		return err
	}
	t, err := current(ctx, tx, a)
	if err != nil || t == nil || t.State != Working {
		return err
	}
	if err := setState(ctx, tx, t.ID, InputRequired, ReasonNoReport); err != nil {
		return err
	}
	return notify(ctx, tx, t.ID, a.ID, "", NoticeIdle, "idle:"+a.ID)
}

// observedTurns records what a pull session reported of its turns and
// applies it: a reported turn that is not running has ended, and a running
// one means every other turn of the session has ended (main-loop turns are
// serial). A peer attempt bound to an ended turn ends (peerTurnEnded). The
// record is kept (session_turns, the last 100 per session), so a receipt
// that binds a turn after its end was reported still applies it
// (peerAcked); an ack for an older turn carries the Mod's own word instead
// (turnRunning). A report without a turn id (a ring rebuilt after a
// reload) proves nothing.
func observedTurns(ctx context.Context, tx *sql.Tx, originator string, observation json.RawMessage) error {
	var o struct {
		TurnID  string `json:"turnId"`
		Running bool   `json:"running"`
	}
	if json.Unmarshal(observation, &o) != nil || o.TurnID == "" || len(o.TurnID) > 256 {
		return nil
	}
	at := now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_turns(originator,turn_id,ended,seen_at) VALUES(?,?,?,?)
ON CONFLICT(originator,turn_id) DO UPDATE SET ended=MAX(ended,excluded.ended),seen_at=excluded.seen_at`, originator, o.TurnID, !o.Running, at); err != nil {
		return err
	}
	if o.Running {
		// Only rows not yet ended change: at most the turn that ran before.
		if _, err := tx.ExecContext(ctx, `UPDATE session_turns SET ended=1 WHERE originator=? AND turn_id<>? AND ended=0`, originator, o.TurnID); err != nil {
			return err
		}
	}
	// Keep the newest 100, and the turns of the newest 100 bound attempts
	// that are still running: at most 200 rows per session.
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_turns WHERE originator=?1 AND turn_id NOT IN
(SELECT turn_id FROM session_turns WHERE originator=?1 ORDER BY seen_at DESC LIMIT 100)
AND turn_id NOT IN (SELECT a.turn_id FROM attempts a JOIN tasks t ON t.id=a.task_id JOIN contexts c ON c.id=t.context_id
  JOIN agents g ON g.handle=c.assignee WHERE g.originator=?1 AND a.turn_id IS NOT NULL AND a.phase='running'
  ORDER BY a.sequence DESC LIMIT 100)`, originator); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id FROM attempts a JOIN tasks t ON t.id=a.task_id JOIN contexts c ON c.id=t.context_id
JOIN agents g ON g.handle=c.assignee WHERE g.originator=?1 AND a.phase='running' AND a.turn_id IS NOT NULL
AND ((?3 AND a.turn_id<>?2) OR EXISTS(SELECT 1 FROM session_turns st WHERE st.originator=?1 AND st.turn_id=a.turn_id AND st.ended=1))`,
		originator, o.TurnID, o.Running)
	if err != nil {
		return err
	}
	var ended []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ended = append(ended, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ended {
		a, err := attemptByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := peerTurnEnded(ctx, tx, a); err != nil {
			return err
		}
	}
	return nil
}

// peerCall loads a peer task and one of its attempts for a call by its
// assignee, one of handles; anyone else gets ErrNotFound.
func peerCall(ctx context.Context, tx *sql.Tx, handles []string, taskID, attemptID string) (Task, Attempt, error) {
	t, err := load(ctx, tx, taskID)
	if err != nil {
		return t, Attempt{}, err
	}
	mine := false
	for _, h := range handles {
		mine = mine || (h != "" && h == t.Assignee)
	}
	if !mine {
		return t, Attempt{}, ErrNotFound
	}
	a, err := attemptByID(ctx, tx, attemptID)
	if err == nil && a.TaskID != t.ID {
		err = ErrNotFound
	}
	return t, a, err
}

// PeerReport records the assignee's report for one attempt of its task. A
// repeat returns the task with duplicate set; applied reports that the report
// ended the task.
func (s *Store) PeerReport(ctx context.Context, handles []string, taskID, attemptID string, r ObservedReport) (_ Task, duplicate, applied bool, _ error) {
	var out Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, a, err := peerCall(ctx, tx, handles, taskID, attemptID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM results WHERE attempt_id=?`, a.ID).Scan(&n); err != nil {
			return err
		}
		if duplicate = n > 0; !duplicate {
			governs, err := current(ctx, tx, a)
			if err != nil {
				return err
			}
			if err := report(ctx, tx, a, r, "peer"); err != nil {
				return err
			}
			if err := setPhase(ctx, tx, a, PhaseEnded, PhasePending, PhaseRunning); err != nil {
				return err
			}
			if governs != nil {
				// The task ended: what its peer has not read of it goes away.
				applied = true
				if err := retirePeerNotices(ctx, tx, taskID); err != nil {
					return err
				}
			}
		}
		out, err = load(ctx, tx, taskID)
		return err
	})
	return out, duplicate, applied, err
}

// PeerDecline records the assignee's decline of one attempt. For the
// governing attempt of a task that has not ended it ends the task:
// rejected, or canceled (basis confirmed) when a cancel was requested,
// which the decline confirms. A decline of another attempt, a repeat, or
// one after the task ended is recorded as an event and changes nothing;
// applied reports which.
func (s *Store) PeerDecline(ctx context.Context, handles []string, taskID, attemptID, reason string) (_ Task, applied bool, _ error) {
	if !validReason(reason) {
		return Task{}, false, ErrInvalid
	}
	var out Task
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, a, err := peerCall(ctx, tx, handles, taskID, attemptID)
		if err != nil {
			return err
		}
		t, err := current(ctx, tx, a)
		if err != nil {
			return err
		}
		if t == nil {
			if err := event(ctx, tx, taskID, a.ID, "task.decline.ignored", reason); err != nil {
				return err
			}
		} else {
			applied = true
			if err := setPhase(ctx, tx, a, PhaseEnded, PhasePending, PhaseRunning); err != nil {
				return err
			}
			if err := event(ctx, tx, t.ID, a.ID, "task.declined", reason); err != nil {
				return err
			}
			if t.CancelRequested {
				if err := finishCanceled(ctx, tx, t.ID, BasisConfirmed); err != nil {
					return err
				}
				if err := notifyCanceled(ctx, tx, t.ID, a.ID); err != nil {
					return err
				}
			} else {
				if err := finish(ctx, tx, t.ID, Rejected); err != nil {
					return err
				}
				if err := notifyDetail(ctx, tx, t.ID, a.ID, NoticeDeclined, "declined:"+a.ID, clipText(reason, 4000)); err != nil {
					return err
				}
			}
			if err := retirePeerNotices(ctx, tx, t.ID); err != nil {
				return err
			}
		}
		out, err = load(ctx, tx, taskID)
		return err
	})
	return out, applied, err
}

func finishCanceled(ctx context.Context, tx *sql.Tx, taskID, basis string) error {
	if err := finish(ctx, tx, taskID, Canceled); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE tasks SET cancel_basis=? WHERE id=?`, basis, taskID)
	return err
}

// retirePeerNotices withdraws a task's assigned and cancelling notices that
// its peer has not acknowledged: the task is over.
func retirePeerNotices(ctx context.Context, tx *sql.Tx, taskID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE notices SET superseded_at=? WHERE task_id=? AND kind IN `+peerKinds+`
AND acked_at IS NULL AND superseded_at IS NULL`, now(), taskID)
	return err
}

// peerCancel is Cancel for a peer task. An attempt whose assigned notice
// was never handed to anyone is withdrawn, and the task is canceled at
// once. Otherwise the peer may be working on it: the cancel is a request
// (cancelRequested), the peer is told with a cancelling notice, and the
// task is canceled when the peer confirms (decline) or the task is closed.
func peerCancel(ctx context.Context, tx *sql.Tx, t Task, reason, originator string, closeReason any, deviceID string) error {
	var unhanded bool
	if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM notices WHERE task_id=? AND kind='assigned' AND handed_at IS NOT NULL)`,
		t.ID).Scan(&unhanded); err != nil {
		return err
	}
	if unhanded {
		if err := retirePeerNotices(ctx, tx, t.ID); err != nil {
			return err
		}
		if err := eventBy(ctx, tx, t.ID, t.AttemptID, "task.canceled", strings.TrimSuffix("before the peer was handed the task: "+reason, ": "), deviceID); err != nil {
			return err
		}
		return finishCanceled(ctx, tx, t.ID, BasisConfirmed)
	}
	if t.CancelRequested {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tasks SET cancel_requested=1,cancel_by=?,cancel_close=?,updated_at=? WHERE id=?`,
		nullable(originator), closeReason, now(), t.ID); err != nil {
		return err
	}
	if err := eventBy(ctx, tx, t.ID, t.AttemptID, "task.cancel.requested", reason, deviceID); err != nil {
		return err
	}
	why := ""
	if reason != "" {
		why = " (reason: " + clipText(reason, 2000) + ")"
	}
	return tellPeer(ctx, tx, t, "cancelling:"+t.ID, "The agent that gave you the task asks you to stop it"+why+
		". Stop work on it, then call report with this taskId and attemptId and outcome declined to confirm. If you already finished, report the result instead.")
}

// tellPeer adds a cancelling notice for the task's peer, once per fact.
func tellPeer(ctx context.Context, tx *sql.Tx, t Task, fact, detail string) error {
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,kind,fact,task_id,attempt_id,detail,created_at)
SELECT ?,g.originator,'cancelling',?,?,NULLIF(?,''),?,? FROM contexts c JOIN agents g ON g.handle=c.assignee
WHERE c.id=? AND g.originator IS NOT NULL ON CONFLICT(fact) DO NOTHING`, id, fact, t.ID, t.AttemptID, detail, now(), t.ContextID)
	return err
}

// closePeer closes a peer context administratively: every task in it that
// has not ended is canceled with basis closed-without-stop-evidence (the
// task is closed; this does not say that the work stopped), its unread
// assigned notices are withdrawn, and a peer that was handed one is told.
func closePeer(ctx context.Context, tx *sql.Tx, c Context, byOwner bool) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM tasks WHERE context_id=? AND state IN ('submitted','working','input-required') ORDER BY sequence`, c.ID)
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
	for _, id := range ids {
		t, err := load(ctx, tx, id)
		if err != nil {
			return err
		}
		var told bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notices WHERE task_id=? AND kind='assigned' AND handed_at IS NOT NULL)`,
			id).Scan(&told); err != nil {
			return err
		}
		if err := retirePeerNotices(ctx, tx, id); err != nil {
			return err
		}
		if told {
			if err := tellPeer(ctx, tx, t, "closed:"+id, "The task is closed. Stop work on it; it needs no report."); err != nil {
				return err
			}
		}
		if err := finishCanceled(ctx, tx, id, BasisClosed); err != nil {
			return err
		}
		if err := event(ctx, tx, id, t.AttemptID, "task.closed", BasisClosed+": the task is closed; this does not say that the work stopped"); err != nil {
			return err
		}
		if byOwner {
			if err := notify(ctx, tx, id, t.AttemptID, "", NoticeCanceled, "canceled:"+id); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE contexts SET closed=1,closed_at=? WHERE id=?`, now(), c.ID)
	return err
}

// peerMessage gives a peer task the originator's follow-up as a new
// attempt at once (a peer has no session queue): only from working or
// input-required(no-report), and while its peer has not ended.
func peerMessage(ctx context.Context, tx *sql.Tx, t Task, id string) error {
	if t.State != Working && !(t.State == InputRequired && t.Reason == ReasonNoReport) {
		return ErrPeerNotWaiting
	}
	var text string
	if err := tx.QueryRowContext(ctx, `SELECT text FROM messages WHERE id=?`, id).Scan(&text); err != nil {
		return err
	}
	if !CheckBody(text) {
		// The size and the bound, never the text.
		if len(text) > MaxMessageBody {
			return &Invalid{Causes: []Cause{{Field: "text", Rule: RuleTooLong, Size: len(text), Limit: MaxMessageBody, With: "a peer task"}}}
		}
		return &Invalid{Causes: []Cause{{Field: "text", Rule: RuleBadValue, With: "a peer task"}}}
	}
	a, err := newPeerAttempt(ctx, tx, t, text, id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET state='sent',attempt_id=? WHERE id=?`, a.ID, id); err != nil {
		return err
	}
	if err := supersede(ctx, tx, t.ID, NoticeIdle, NoticeInterrupted, NoticeResolved); err != nil {
		return err
	}
	return setState(ctx, tx, t.ID, Working, "")
}

// ErrPeerMode: a peer task takes followUp messages only.
var ErrPeerMode = errors.New("a peer task takes followUp messages only")
