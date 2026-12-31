package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// Notice kinds. Each notice reports one fact with a stable id; a repeated fact
// adds no notice.
const (
	NoticeResult      = "result"      // a report ended the task
	NoticeUpdate      = "update"      // a report arrived after a notice the originator already acknowledged, or for a task that had moved on
	NoticeIdle        = "idle"        // the turn ended without a report
	NoticeInterrupted = "interrupted" // the adapter stopped mid-turn with stop evidence and no report
	NoticeUncertain   = "uncertain"   // execution is uncertain; only the owner can resolve it
	NoticeResolved    = "resolved"    // the owner resolved uncertain work; the task waits for a message
	NoticeApproval    = "approval"    // an executor asks for permission (NoticeQuestion: questions.go)
	NoticeCanceled    = "canceled"    // a cancellation completed after the request returned
	NoticeDropped     = "dropped"     // a message the originator queued was not delivered: the task ended first
	// Peer message notices carry a message and no task.
	NoticeMessage       = "message"       // a message from another agent, to its recipient
	NoticeUndeliverable = "undeliverable" // a message the sender sent cannot be delivered: its recipient ended
	// NoticeState is a state change of a message from another machine, routed
	// to its link only.
	NoticeState = "state"
)

// How the message of a dropped or undeliverable notice ended, as far as this
// machine knows.
const (
	MessageNotDelivered    = "not-delivered"    // no agent got it
	MessageNotAcknowledged = "not-acknowledged" // no acknowledgement came: it may have been read
)

// MessageEnd is how the message that the notice reports ended, "" for a
// notice of another kind. Without the message its end is not known, so it
// may have been read.
func (n Notice) MessageEnd() string {
	switch {
	case n.Kind == NoticeDropped, n.Kind == NoticeUndeliverable && n.Message != nil && n.Message.State == MessageRefused:
		return MessageNotDelivered
	case n.Kind == NoticeUndeliverable:
		return MessageNotAcknowledged
	}
	return ""
}

// ErrRouteChanged rejects an acknowledgement that carries a notice routing
// version older than the task's: a claim moved the notice to another session.
var ErrRouteChanged = fmt.Errorf("notice routing changed: %w", ErrConflict)

// NoticeRef names a notice to acknowledge. A nonzero RouteVersion must equal
// the notice's routing version; zero acknowledges under the current routing.
type NoticeRef struct {
	ID           string
	RouteVersion int64
	// TurnID is the native turn that showed the notice, when the reader
	// knows it: a peer task's attempt is bound to it (peer.go).
	// TurnRunning is the reader's own evidence of that turn, when it has
	// some: false says the turn already ended; nil says nothing.
	TurnID      string
	TurnRunning *bool
}

// Refs names notices under their current routing.
func Refs(ids []string) []NoticeRef {
	out := make([]NoticeRef, len(ids))
	for i, id := range ids {
		out[i] = NoticeRef{ID: id}
	}
	return out
}

// carriesReport reads whether a notice carries its task's report
// (Notice.CarriesReport): a result or update of the attempt whose result
// is the report, read with the notice. Locally that is the current
// attempt of a Reported task (currentReport); for an imported notice, the
// attempt of its machine's report in the task snapshot.
const carriesReport = `(n.kind IN ('result','update') AND CASE WHEN t.id IS NOT NULL
  THEN t.state IN ('` + Completed + `','` + Failed + `') AND (COALESCE(n.attempt_id=t.current_attempt,0) OR (n.attempt_id IS NULL AND ` + hasPublishedReport + `))
  ELSE COALESCE(json_extract(rt.detail,'$.report.attemptId')=i.attempt_id,0) END)`

// reportParts reads what a result or update notice shows of its report's
// lists: the findings without evidence, cause and fix, and how many
// questions and checks not run the report has. An imported report may be
// partial.
const reportParts = `CASE WHEN n.kind IN ('result','update') THEN json_object(
  'findings',json((SELECT json_group_array(json_object('id',json_extract(f.value,'$.id'),'severity',json_extract(f.value,'$.severity'),
    'location',json_extract(f.value,'$.location'),'scenario',json_extract(f.value,'$.scenario'))) FROM json_each(COALESCE(r.outputs,rr.report,'{}'),'$.findings') f)),
  'questions',COALESCE(json_array_length(COALESCE(r.questions,json_extract(rr.report,'$.questions'))),0),
  'notRun',COALESCE(json_array_length(COALESCE(r.outputs,rr.report),'$.notRun'),0),
  'partial',json(CASE WHEN r.attempt_id IS NULL AND json_extract(rr.report,'$.partial') THEN 'true' ELSE 'false' END)) ELSE '{}' END`

// noticeSelect selects notices with their task, peer message or schedule,
// taking the routing version from version (the notice's, or the one a digest
// carried). A notice has one of them, so every task, message and schedule
// column is optional. tf is the current agent, in any state, of the
// originator of an assigned or cancelling notice's task.
func noticeSelect(version string) string {
	return `SELECT n.sequence,n.id,n.kind,COALESCE(n.task_id,i.task_id,''),COALESCE(t.context_id,i.context_id,''),COALESCE(n.attempt_id,i.attempt_id,''),
COALESCE(n.approval_id,i.approval_id,''),COALESCE(n.question_id,i.question_id,''),
COALESCE(t.state,json_extract(rt.detail,'$.state'),''),COALESCE(t.reason,json_extract(rt.detail,'$.reason'),''),COALESCE(r.outcome,json_extract(rr.report,'$.outcome'),CASE WHEN n.kind IN ('result','update') AND n.attempt_id IS NULL THEN (SELECT outcome FROM swarm_publications WHERE parent_task=n.task_id) END,''),
CASE WHEN n.kind='question' THEN COALESCE((SELECT COALESCE(NULLIF(summary,''),message) FROM questions WHERE id=n.question_id),'')
  WHEN n.kind='approval' THEN COALESCE(` + approvalSummary + `,n.detail)
  ELSE COALESCE(r.summary,json_extract(rr.report,'$.summary'),'') END,
CASE WHEN n.kind IN ('result','update') THEN COALESCE(json_extract(r.outputs,'$.verdict'),json_extract(rr.report,'$.verdict'),'') ELSE '' END,
CASE WHEN n.kind IN ('result','update') THEN COALESCE(json_extract(r.outputs,'$.head'),json_extract(rr.report,'$.head'),'') ELSE '' END,
CASE WHEN n.kind IN ('result','update') THEN COALESCE(json_extract(r.outputs,'$.headUnverified'),json_extract(rr.report,'$.headUnverified'),'') ELSE '' END,` + version + `,n.created_at,COALESCE(n.acked_at,''),
CASE WHEN n.kind='approval' THEN '' ELSE n.detail END,
COALESCE(CASE n.kind WHEN 'assigned' THEN (SELECT text FROM attempts WHERE id=n.attempt_id)
  WHEN 'dropped' THEN (SELECT text FROM messages WHERE id=substr(n.fact,length('dropped:')+1)) END,''),
CASE WHEN n.kind IN ('assigned','cancelling') THEN COALESCE(pc.remote_from,tf.handle,'') ELSE '' END,
CASE WHEN n.kind IN ('assigned','cancelling') AND pc.remote_from IS NOT NULL THEN COALESCE(pc.remote_from_name,'') ELSE COALESCE(` + agentNameSQL("tf") + `,'') END,
CASE WHEN pc.remote_from IS NULL THEN COALESCE(` + agentSourceSQL("tf") + `,'') ELSE '' END,
COALESCE((SELECT name FROM machines WHERE pairing_id=i.pairing_id),m.machine,
  CASE WHEN n.kind IN ('assigned','cancelling') THEN substr(pc.remote_from,instr(pc.remote_from,'@')+1) END,''),
COALESCE(n.schedule_id,''),COALESCE(ns.name,''),
COALESCE((SELECT handle FROM agents WHERE kind='executor' AND native_key=t.context_id),''),COALESCE(t.profile,''),COALESCE(fc.provider,pc.provider,json_extract(rt.detail,'$.provider'),''),
fm.context_id IS NOT NULL OR EXISTS(SELECT 1 FROM swarm_members WHERE context_id=t.context_id AND finalizer=1),COALESCE(n.task_id,''),
CASE WHEN n.kind='approval' THEN COALESCE((SELECT json_group_array(json_object('id',json_extract(o.value,'$.optionId'),'kind',json_extract(o.value,'$.kind')))
  FROM approvals ap,json_each(ap.options) o WHERE ap.id=n.approval_id AND json_extract(o.value,'$.kind') IN ('allow_once','reject_once')),'[]') ELSE '[]' END,
CASE WHEN n.kind='question' THEN COALESCE((SELECT json_extract(request,'$.requestedSchema') FROM questions WHERE id=n.question_id AND mode='form'),'') ELSE '' END,
` + reportParts + `,` + carriesReport + `,COALESCE(m.id,'')` + peerColumns + `
FROM notices n LEFT JOIN schedules ns ON ns.id=n.schedule_id LEFT JOIN tasks t ON t.id=n.task_id LEFT JOIN contexts pc ON pc.id=t.context_id
LEFT JOIN agents tf ON tf.handle=CASE WHEN n.kind IN ('assigned','cancelling') THEN (` + currentAgentSQL("ca.handle", "COALESCE(t.route,t.originator)", false) + `) END
LEFT JOIN swarm_members fm ON fm.parent_task=n.task_id AND fm.finalizer=1 AND n.kind IN ('result','update') LEFT JOIN contexts fc ON fc.id=fm.context_id LEFT JOIN results r ON r.attempt_id=COALESCE(n.attempt_id,(SELECT p.attempt_id FROM swarm_publications p WHERE p.parent_task=n.task_id))
  AND n.kind IN ('result','update')
LEFT JOIN imported_notices i ON n.machine_id IS NOT NULL AND i.local_notice_id=n.id
LEFT JOIN remote_tasks rt ON rt.machine_id=i.machine_id AND rt.task_id=i.task_id
LEFT JOIN remote_reports rr ON rr.machine_id=i.machine_id AND rr.attempt_id=i.attempt_id AND n.kind IN ('result','update')
LEFT JOIN peer_messages m ON m.id=n.message_id` + peerJoins
}

// scanNotices reads notices, then their files (noticeFiles) with q.
func scanNotices(ctx context.Context, q querier, rows *sql.Rows) ([]Notice, error) {
	out, err := scanNoticeRows(rows)
	if err != nil {
		return nil, err
	}
	return out, noticeFiles(ctx, q, out)
}

func scanNoticeRows(rows *sql.Rows) ([]Notice, error) {
	defer rows.Close()
	out := []Notice{}
	for rows.Next() {
		var n Notice
		var m PeerMessage
		var options, form, parts string
		dest := append([]any{&n.Sequence, &n.ID, &n.Kind, &n.TaskID, &n.ContextID, &n.AttemptID, &n.ApprovalID, &n.QuestionID,
			&n.State, &n.Reason, &n.Outcome, &n.Summary, &n.Verdict, &n.Head, &n.HeadUnverified, &n.RouteVersion, &n.CreatedAt, &n.AckedAt, &n.Detail,
			&n.Text, &n.From, &n.FromName.Name, &n.FromName.Source, &n.Machine, &n.ScheduleID, &n.ScheduleName, &n.Executor, &n.Profile, &n.Provider, &n.Finalizer, &n.LocalTaskID, &options, &form, &parts, &n.CarriesReport, &m.ID}, m.fields()...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(options), &n.Options); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(parts), &n.ReportParts); err != nil {
			return nil, err
		}
		if form != "" {
			n.Form = json.RawMessage(form)
		}
		if m.ID != "" {
			n.Message = &m
			n.ContextID = m.Thread
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// Notices acknowledges the given notices, which must be routed to the
// originator, then returns the originator's pending notices in order, at most
// 100. A batch is never acknowledged by the read that returns it; a result
// the originator already accepted is acknowledged, not returned
// (settleAccepted).
func (s *Store) Notices(ctx context.Context, originator string, ack []NoticeRef) ([]Notice, error) {
	return s.ReadNotices(ctx, originator, ack, ReadOptions{})
}

// ReadOptions shape one notice read. Fit, when set, returns how many of the
// leading notices one read returns (at least one). Delivered marks the notices
// it returns delivered to the session: set it for a read whose caller is the
// agent itself (notices), not for a transport that may still hold them (a pull
// waiter's poll, which acknowledges after it shows them).
type ReadOptions struct {
	Fit       func([]Notice) int
	Delivered bool
	// QueueOnly leaves out steer and interrupt messages, which a pull
	// waiter's poll hands over alone (NextControl).
	QueueOnly bool
	// Automatic is a read of an automatic route (a pull waiter's poll): it
	// leaves out the notices the session's own read already returned.
	Automatic bool
	// Waiter, for a pull waiter's poll, fences the hand: the read's
	// transaction hands nothing unless that waiter still serves the
	// originator, unreleased (ErrSuperseded, ErrNotFound, as TouchWaiter).
	// A poll checks its waiter first, but a handoff or a newer load can
	// replace it before the hand; the notices then stay pending for the
	// waiter that serves now.
	Waiter string
	// hand records the digest of the notices the read returns as handed to a
	// pull read, in its transaction (HandNotices); a Delivered read records it
	// too.
	hand bool
}

// HandNotices is ReadNotices for a pull read that hands the notices over as
// one digest: it records that digest as handed in the read's transaction and
// returns it, nil when nothing is pending.
func (s *Store) HandNotices(ctx context.Context, originator string, opt ReadOptions) (*Digest, error) {
	opt.hand = true
	_, d, err := s.readNotices(ctx, originator, nil, opt)
	return d, err
}

// ReadNotices is Notices shaped by opt.
func (s *Store) ReadNotices(ctx context.Context, originator string, ack []NoticeRef, opt ReadOptions) ([]Notice, error) {
	list, _, err := s.readNotices(ctx, originator, ack, opt)
	return list, err
}

func (s *Store) readNotices(ctx context.Context, originator string, ack []NoticeRef, opt ReadOptions) ([]Notice, *Digest, error) {
	if !short(originator) || len(ack) > 1000 {
		return nil, nil, ErrInvalid
	}
	filter := ""
	if opt.QueueOnly {
		filter = queueOnly
	}
	if opt.Automatic {
		filter += notPulled
	}
	// A read that acknowledges nothing and finds nothing pending opens no
	// write transaction: a pull waiter's poll reads this on every wake. It
	// checks a joined handle's fence as inTx does.
	if len(ack) == 0 {
		if pending, err := s.anyPending(ctx, originator, filter); err != nil || !pending {
			return []Notice{}, nil, err
		}
	}
	var out []Notice
	var given *Digest
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if opt.Waiter != "" {
			if err := waiterServes(ctx, tx, originator, opt.Waiter); err != nil {
				return err
			}
		}
		if err := ackLocked(ctx, tx, originator, ack); err != nil {
			return err
		}
		if err := settleAccepted(ctx, tx, originator); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, noticeSelect(`n.route_version`)+`
WHERE n.originator=? AND n.acked_at IS NULL AND n.superseded_at IS NULL`+filter+` ORDER BY n.sequence LIMIT ?`, originator, pageSize)
		if err != nil {
			return err
		}
		if out, err = scanNotices(ctx, tx, rows); err != nil {
			return err
		}
		if opt.Fit != nil && len(out) > 0 {
			out = out[:max(1, min(len(out), opt.Fit(out)))]
		}
		if err := handed(ctx, tx, out); err != nil {
			return err
		}
		if (opt.hand || opt.Delivered) && len(out) > 0 {
			if given, err = recordHanded(ctx, tx, originator, out); err != nil {
				return err
			}
		}
		if !opt.Delivered {
			return nil
		}
		if err := pulled(ctx, tx, out); err != nil {
			return err
		}
		return messagesDelivered(ctx, tx, out)
	})
	if err == nil && (opt.hand || opt.Delivered) {
		s.handOverNotices(ctx, out)
		if given != nil {
			given.Notices = out
		}
	}
	return out, given, err
}

// pulled records that the session's own read returned each notice at its
// routing version.
func pulled(ctx context.Context, tx *sql.Tx, notices []Notice) error {
	for _, n := range notices {
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET read_route=? WHERE id=? AND route_version=? AND read_route IS NOT ?`,
			n.RouteVersion, n.ID, n.RouteVersion, n.RouteVersion); err != nil {
			return err
		}
	}
	return nil
}

// ReportRead records that the originator's own session read the report of an
// attempt: the notice that tells the same report counts as read by that
// session, as one its notices read returned, so no automatic route starts a
// turn for it. It stays listed until its ack or the accept.
func (s *Store) ReportRead(ctx context.Context, originator, taskID, attemptID string) error {
	if !short(originator) || !short(taskID) || !short(attemptID) {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, noticeSelect(`n.route_version`)+`
WHERE n.originator=? AND n.acked_at IS NULL AND n.kind IN ('result','update')
AND COALESCE(n.task_id,i.task_id)=? AND COALESCE(r.attempt_id,i.attempt_id)=?`, originator, taskID, attemptID)
		if err != nil {
			return err
		}
		list, err := scanNoticeRows(rows)
		if err != nil {
			return err
		}
		return pulled(ctx, tx, list)
	})
}

// anyPending reports, in one read transaction, whether the originator
// has a pending notice that filter keeps, after the fence of ctx.
func (s *Store) anyPending(ctx context.Context, originator, filter string) (bool, error) {
	var pending bool
	err := s.readPending(ctx, "EXISTS(SELECT 1", originator, filter, &pending)
	return pending, err
}

// PendingNotices counts what HandNotices would hand to a pull session, and hands nothing.
func (s *Store) PendingNotices(ctx context.Context, originator string) (int, error) {
	n := 0
	err := s.readPending(ctx, "(SELECT COUNT(*)", originator, queueOnly+notPulled+notAccepted, &n)
	return n, err
}

// readPending reads one value of the originator's pending notices; what opens its subquery.
func (s *Store) readPending(ctx context.Context, what, originator, filter string, out any) error {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if f, ok := FenceFrom(ctx); ok {
		if err := checkFence(ctx, tx, f); err != nil {
			return err
		}
	}
	err = tx.QueryRowContext(ctx, `SELECT `+what+` FROM notices n LEFT JOIN peer_messages m ON m.id=n.message_id
WHERE n.originator=? AND n.acked_at IS NULL AND n.superseded_at IS NULL`+filter+`)`, originator).Scan(out)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Ack acknowledges receipt of the originator's notices. Acknowledging one
// again is a no-op; an unknown id or one routed to another originator fails
// the whole call, as does a stale routing version (ErrRouteChanged).
func (s *Store) Ack(ctx context.Context, originator string, refs []NoticeRef) error {
	if !short(originator) || len(refs) == 0 || len(refs) > 1000 {
		return ErrInvalid
	}
	return s.inTx(ctx, func(tx *sql.Tx) error { return ackLocked(ctx, tx, originator, refs) })
}

func ackLocked(ctx context.Context, tx *sql.Tx, originator string, refs []NoticeRef) error {
	at := now()
	for _, ref := range refs {
		var owner string
		var version int64
		if err := tx.QueryRowContext(ctx, `SELECT originator,route_version FROM notices WHERE id=?`, ref.ID).Scan(&owner, &version); err != nil {
			return notFound(err)
		}
		if owner != originator {
			return ErrNotFound
		}
		if ref.RouteVersion < 0 || (ref.RouteVersion != 0 && ref.RouteVersion != version) {
			return ErrRouteChanged
		}
		if _, err := tx.ExecContext(ctx, `UPDATE notices SET acked_at=? WHERE id=? AND acked_at IS NULL`, at, ref.ID); err != nil {
			return err
		}
		if err := messageAcked(ctx, tx, ref.ID, at); err != nil {
			return err
		}
		if err := peerAcked(ctx, tx, ref.ID, ref.TurnID, ref.TurnRunning); err != nil {
			return err
		}
	}
	return nil
}
