package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The end of a swarm (swarm-end.md): the parent's state follows its
// members, the finalizer's report or the parent's cancel ends the swarm's
// work, and the parent's outcome commits only on every member's stop
// evidence. One path decides it: settleSwarms, before every commit, runs
// settleSwarm for each swarm whose rows the transaction wrote.

// swarmsTouched selects the parents whose context or members' contexts the
// transaction wrote: the wake triggers record each written row's context
// (also as a workspace key) in temp.wakes.
const swarmsTouched = `SELECT m.parent_task FROM temp.wakes w CROSS JOIN swarm_members m
  ON m.context_id=CASE WHEN substr(w.key,1,` + "10" + `)='` + workspaceKey + `' THEN substr(w.key,11) ELSE w.key END
UNION SELECT t.id FROM temp.wakes w CROSS JOIN contexts c ON c.id=w.key CROSS JOIN tasks t ON t.context_id=c.id
WHERE c.kind='` + ContextSwarm + `'`

// settleSwarms runs settleSwarm once for each swarm the transaction wrote.
// A step writes only its own swarm's rows, so one pass reaches the end.
func settleSwarms(ctx context.Context, tx *sql.Tx) error {
	var parents []string
	if err := each(tx.QueryContext(ctx, swarmsTouched))(func(id string) { parents = append(parents, id) }); err != nil {
		return err
	}
	for _, p := range parents {
		if err := settleSwarm(ctx, tx, p); err != nil {
			return err
		}
	}
	return nil
}

// liveMemberWork matches a parent ?1 that has member work not stopped: a
// member task that has not ended, or an attempt of one whose turn has no
// stop evidence yet (a reporter's turn runs until its end; an uncertain
// one waits for the owner), or a member session's running cycle.
const liveMemberWork = `EXISTS(SELECT 1 FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id
  WHERE m.parent_task=?1 AND t.state IN ('submitted','working','input-required'))
OR EXISTS(SELECT 1 FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id JOIN attempts a ON a.task_id=t.id
  WHERE m.parent_task=?1 AND a.phase IN ('pending','running','cancelling','draining','uncertain'))
OR EXISTS(SELECT 1 FROM swarm_members m JOIN sessions s ON s.context_id=m.context_id WHERE m.parent_task=?1 AND ` + memberCycle + `)`

// memberCycle is a member session s whose own background cycle runs: it
// holds the swarm's end and its workspace whatever its task's state, until
// the host confirms the cycle's end.
const memberCycle = `s.cycle_since IS NOT NULL`

// settleSwarm moves a parent that has not ended. While its swarm is open it
// follows the members (swarmState) and tells the finalizer of a member's
// failure or limit. Once the finalizer's task has ended or the parent has
// a cancel request, the swarm ends: every member task that has not ended
// gets a cancel request (its own fence), and on the stop evidence of every
// member the outcome commits: the finalizer's report, else canceled for a
// canceled parent, else failed with what is known.
func settleSwarm(ctx context.Context, tx *sql.Tx, parentID string) error {
	p, err := load(ctx, tx, parentID)
	if err != nil || Terminal(p.State) || p.Swarm == nil {
		return err
	}
	fin := finalizerOf(p.Swarm)
	if !p.CancelRequested && !Terminal(fin.State) {
		if err := tellFinalizer(ctx, tx, p, fin); err != nil {
			return err
		}
		return swarmState(ctx, tx, p)
	}
	why := "the swarm was canceled"
	if !p.CancelRequested {
		why = "the finalizer " + fin.Name + " ended the swarm"
	}
	var open []string
	if err := each(tx.QueryContext(ctx, `SELECT t.id FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id
WHERE m.parent_task=? AND t.state IN ('submitted','working','input-required') AND t.cancel_requested=0 ORDER BY t.sequence`, p.ID))(
		func(id string) { open = append(open, id) }); err != nil {
		return err
	}
	for _, id := range open {
		if _, err := cancelTask(ctx, tx, CancelRequest{Originator: p.ID, TaskID: id, Reason: why}); err != nil {
			return err
		}
	}
	// An ending swarm waits for no answer: its members' requests end with
	// their cancels.
	if p.State == InputRequired {
		if err := leaveStall(ctx, tx, p, ""); err != nil {
			return err
		}
		if err := setState(ctx, tx, p.ID, Working, ""); err != nil {
			return err
		}
	}
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT `+liveMemberWork, p.ID).Scan(&live); err != nil || live {
		return err
	}
	var attempt, outcome string
	err = tx.QueryRowContext(ctx, `SELECT r.attempt_id,r.outcome FROM tasks t JOIN results r ON `+currentReport+` WHERE t.id=?`, fin.TaskID).
		Scan(&attempt, &outcome)
	switch {
	case err == nil:
		return publishSwarm(ctx, tx, p.ID, fin.ContextID, attempt, outcome, "")
	case !errors.Is(err, sql.ErrNoRows):
		return err
	case p.CancelRequested:
		if err := finish(ctx, tx, p.ID, Canceled); err != nil {
			return err
		}
		return notifyCanceled(ctx, tx, p.ID, "")
	}
	// The members' states as they are now: the finalizer's ended.
	f, err := swarmOf(ctx, tx, p.ID)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf("The finalizer %s ended %s without a report. Members:", fin.Name, fin.State)
	for _, m := range f.Members {
		detail += " " + m.Name + " " + m.State + ","
	}
	return publishSwarm(ctx, tx, p.ID, fin.ContextID, "", "failed", clipText(strings.TrimSuffix(detail, ",")+".", 4096))
}

// finalizerOf is the finalizer on a roster.
func finalizerOf(f *SwarmFacts) Member {
	for _, m := range f.Members {
		if m.Finalizer {
			return m
		}
	}
	return Member{}
}

// swarmState sets an open parent's state from its members: working once a
// member's turn was created, input-required while a member's approval
// (else question) waits on the parent, and input-required with reason
// no-report while the swarm is stalled: no member work runs or waits to
// run (memberBusy) and the finalizer has not reported (its task has not
// ended: the swarm is open). Each entry into the stall tells the caller
// once, with an idle notice keyed by the parent's version read in this
// transaction: the version grows on every state change, so each entry has
// its own fact; leaving the stall supersedes it.
func swarmState(ctx context.Context, tx *sql.Tx, p Task) error {
	var started, approval, question, busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id
  JOIN attempts a ON a.task_id=mt.id WHERE m.parent_task=t.id),`+memberApprovalWaits+`,`+memberQuestionWaits+`,`+memberBusy+`
FROM tasks t WHERE t.id=?1`, p.ID).
		Scan(&started, &approval, &question, &busy); err != nil {
		return err
	}
	state, reason := p.State, p.Reason
	switch {
	case approval:
		state, reason = InputRequired, ReasonApproval
	case question:
		state, reason = InputRequired, ReasonQuestion
	case started && !busy:
		state, reason = InputRequired, ReasonNoReport
	case started:
		state, reason = Working, ""
	}
	if state == p.State && reason == p.Reason {
		return nil
	}
	if err := leaveStall(ctx, tx, p, reason); err != nil {
		return err
	}
	if err := setState(ctx, tx, p.ID, state, reason); err != nil || reason != ReasonNoReport {
		return err
	}
	fin := finalizerOf(p.Swarm)
	detail := "The finalizer " + fin.Name + " has not reported, and no member works. A message to this task goes to the finalizer."
	return notifyDetail(ctx, tx, p.ID, "", NoticeIdle, fmt.Sprintf("idle:%s:%d", p.ID, p.Version), detail)
}

// leaveStall supersedes the stall's idle notice of a parent that leaves
// reason no-report for reason.
func leaveStall(ctx context.Context, tx *sql.Tx, p Task, reason string) error {
	if p.Reason != ReasonNoReport || reason == ReasonNoReport {
		return nil
	}
	return supersede(ctx, tx, p.ID, NoticeIdle)
}

// memberBusy matches a parent t whose members have work that runs or waits
// to run: a member task submitted or working, a member attempt whose turn
// has not settled (an uncertain one waits for the owner), a member
// session's own cycle, a queued message to a member task, or a member
// approval or question not answered yet, escalated to the owner or not
// (a form can outlive its turn; the caller's filters leave escalations
// out, this does not).
const memberBusy = `(EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id
  WHERE m.parent_task=t.id AND mt.state IN ('submitted','working'))
OR EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN attempts a ON a.task_id=mt.id
  WHERE m.parent_task=t.id AND a.phase IN ('pending','running','cancelling','draining','uncertain'))
OR EXISTS(SELECT 1 FROM swarm_members m JOIN sessions s ON s.context_id=m.context_id WHERE m.parent_task=t.id AND ` + memberCycle + `)
OR EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN messages g ON g.task_id=mt.id
  WHERE m.parent_task=t.id AND g.state='queued')
OR EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN approvals a ON a.task_id=mt.id
  WHERE m.parent_task=t.id AND a.state='pending' AND a.decision IS NULL)
OR EXISTS(SELECT 1 FROM swarm_members m JOIN tasks mt ON mt.context_id=m.context_id JOIN questions q ON q.task_id=mt.id
  WHERE m.parent_task=t.id AND q.state='pending' AND q.action IS NULL))`

// tellFinalizer tells the finalizer, once per task, of each other member
// whose task ended failed or canceled while the swarm is open: a message
// from Cuejack to the finalizer's task. A member's limit is told at its
// import (memberLimit). The finalizer decides what the swarm does.
func tellFinalizer(ctx context.Context, tx *sql.Tx, p Task, fin Member) error {
	type fact struct{ name, id, state string }
	var facts []fact
	rows, err := tx.QueryContext(ctx, `SELECT m.name,t.id,t.state FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id
WHERE m.parent_task=? AND m.finalizer=0 AND t.state IN ('`+Failed+`','`+Canceled+`')`, p.ID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var f fact
		if err := rows.Scan(&f.name, &f.id, &f.state); err != nil {
			rows.Close()
			return err
		}
		facts = append(facts, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range facts {
		text := fmt.Sprintf("The member %s did not finish: its task %s ended %s. You decide what the swarm does next.", f.name, f.id, f.state)
		if err := toFinalizer(ctx, tx, p.ID, fin.TaskID, "swarm:ended:"+f.id, text); err != nil {
			return err
		}
	}
	return nil
}

// memberLimit tells the finalizer, at the import of attempt a's turn end
// with limit l, that a member other than the finalizer hit it while the
// swarm is open: one fact per attempt, whatever the provider's limit row
// (which keeps the newest attempt's) says later.
func memberLimit(ctx context.Context, tx *sql.Tx, a Attempt, l ObservedLimit) error {
	if l.Provider == "" || l.Kind == "" {
		return nil
	}
	var parent, name string
	var finalizer bool
	err := tx.QueryRowContext(ctx, `SELECT m.parent_task,m.name,m.finalizer FROM sessions s JOIN swarm_members m ON m.context_id=s.context_id
WHERE s.id=?`, a.SessionID).Scan(&parent, &name, &finalizer)
	if errors.Is(err, sql.ErrNoRows) || finalizer {
		return nil
	}
	if err != nil {
		return err
	}
	open, err := swarmOpen(ctx, tx, parent)
	if err != nil || !open {
		return err
	}
	fin, err := swarmInbox(ctx, tx, parent)
	if err != nil {
		return err
	}
	what := strings.Join(strings.Fields(clipText(l.Kind+" "+l.Scope+" "+l.Name, 200)), " ")
	text := fmt.Sprintf("The member %s hit a provider limit (%s) in attempt %s. You decide what the swarm does next.", name, what, a.ID)
	return toFinalizer(ctx, tx, parent, fin, "swarm:limit:"+a.ID, text)
}

// toFinalizer queues a message from Cuejack to the finalizer's task under
// key in the parent's namespace, once.
func toFinalizer(ctx context.Context, tx *sql.Tx, parentID, finTask, key, text string) error {
	var told bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE originator=? AND request_key=?)`, parentID, key).Scan(&told); err != nil || told {
		return err
	}
	to, err := load(ctx, tx, finTask)
	if err != nil {
		return err
	}
	d, err := steerTarget(ctx, tx, to)
	if err != nil {
		return err
	}
	id, err := identifier("msg_")
	if err != nil {
		return err
	}
	if err := insertMessage(ctx, tx, id, to.ID, parentID, key, text, Steer, "", "", 0, true, d); err != nil {
		return err
	}
	return event(ctx, tx, to.ID, "", "message.queued", id+" ("+d.mode+") from Cuejack: "+key)
}

// swarmInbox is the task a message to swarm parent taskID goes to: the
// finalizer's newest task; "" when taskID is no swarm's parent.
func swarmInbox(ctx context.Context, q querier, taskID string) (string, error) {
	var inbox string
	err := q.QueryRowContext(ctx, `SELECT t.id FROM swarm_members m JOIN tasks t ON t.context_id=m.context_id
WHERE m.parent_task=? AND m.finalizer=1 ORDER BY t.sequence DESC LIMIT 1`, taskID).Scan(&inbox)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return inbox, err
}

// acceptPublication records the parent's own acceptance of its published
// report once, with its event, and closes its members' contexts: nothing
// in them is consumed later. The caller checked that the report exists.
func acceptPublication(ctx context.Context, tx *sql.Tx, parentID, detail string) error {
	res, err := tx.ExecContext(ctx, `UPDATE swarm_publications SET accepted_at=? WHERE parent_task=? AND accepted_at IS NULL`, now(), parentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	if err := event(ctx, tx, parentID, "", "result.accepted", detail); err != nil {
		return err
	}
	return closeMembers(ctx, tx, parentID)
}

// closeMembers closes the contexts of a parent's members, whose work has
// stopped (the parent has ended).
func closeMembers(ctx context.Context, tx *sql.Tx, parentID string) error {
	var ids []string
	if err := each(tx.QueryContext(ctx, `SELECT context_id FROM swarm_members WHERE parent_task=? ORDER BY position`, parentID))(
		func(id string) { ids = append(ids, id) }); err != nil {
		return err
	}
	for _, id := range ids {
		c, err := contextByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := closeContext(ctx, tx, c, false); err != nil {
			return err
		}
	}
	return nil
}

// swarmReferences are the swarm's references for a member's brief turn:
// the parent's, checked against the parent's holder (references).
func swarmReferences(ctx context.Context, tx *sql.Tx, parent string) ([]Reference, error) {
	p, err := load(ctx, tx, parent)
	if err != nil {
		return nil, err
	}
	return references(ctx, tx, p)
}

// publicReportOn joins a task t to its public report r: a swarm parent's
// published result, else its current attempt's (currentReport).
const publicReportOn = `r.attempt_id=COALESCE((SELECT p.attempt_id FROM swarm_publications p WHERE p.parent_task=t.id),t.current_attempt)
  AND t.state IN ('` + Completed + `','` + Failed + `')`

// publicReport is the report of task id in state at attempt for a
// reader: a swarm parent's published report, else its current attempt's.
func publicReport(ctx context.Context, q querier, id, state, attempt string) (*Result, error) {
	parent, err := isSwarmParent(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if parent {
		return publishedReport(ctx, q, id)
	}
	return reportOf(ctx, q, state, attempt)
}
