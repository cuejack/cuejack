package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// NoticeSibling tells a task's originator that a message its executor sent
// with the bridge's send tool was not delivered, and why (Notice.Detail),
// when the executor itself cannot be told: its task ended or is being
// canceled, or it ended before the executor read the refusal.
const NoticeSibling = "sibling"

// MaxSiblings bounds the siblings an attempt's framing names; the framing
// counts the rest.
const MaxSiblings = 10

// Sibling is one sibling executor as an attempt's framing names it: its
// handle, the name a human gave it, the state and title of the task it governs
// (its newest task that has not ended), and where it works. It carries nothing
// taken from a brief: another task's instructions never enter a prompt.
type Sibling struct {
	Handle string
	Name   string // the owner's or the user's name, else ""
	State  string // the task's state, with its reason ("input-required/approval")
	Title  string // the task's title, else ""
	// SameWorkspace is set when the sibling works in the reader's
	// workspace, so their edits can meet.
	SameWorkspace bool
	// Workspace is the slug of the sibling's other workspace when that
	// workspace has a title (the slug then comes from a given name or
	// title, never from a brief), else "".
	Workspace string
	// Dir is that workspace's absolute directory, the prefix of every cwd
	// in it, when nothing in it comes from a brief (a directory workspace,
	// or a titled worktree), else "".
	Dir string
}

// RefusalTextStart bounds the start of a refused send's text that the
// refusal repeats to its sender.
const RefusalTextStart = 512

// SiblingWindow is the keyless window of executor sends: a send identical to
// one its executor made within it (same target and text) is a retry after a
// lost reply, and stores nothing new.
const SiblingWindow = 10 * time.Minute

// ObservedSend is a message an executor sent through its bridge, as its
// host journaled it under the turn that ran. Ask marks the bridge's ask
// tool: it goes to the originator, and To is empty.
type ObservedSend struct {
	Ask    bool
	SendID string
	To     string
	Text   string
	// Files are the send's files, in order, imported from the host's
	// spool; each target gets its own uses.
	Files []File
	// At is when the host journaled it (the record's time): the keyless
	// window compares send times, never import times.
	At string
}

// siblingsFrom finds, for a context, the executors of its originator's other
// open contexts that govern a task that has not ended (the newest such task),
// oldest context first. agents is NOT INDEXED: with agents_executor_native the
// planner walks every executor that ever ran through that index, in key order
// and so in random table order, and rejects the closed ones, inside
// NextAttempt's write transaction (3.5 times main's time with 50,000 closed
// executor contexts). Without it the plan is main's sequential scan of the
// roster. An index that serves this filter (a holder's open contexts) moved
// other plans, so the hint keeps the index footprint minimal.
const siblingsFrom = `FROM agents a NOT INDEXED JOIN contexts c ON a.kind='executor' AND c.id=a.native_key
JOIN tasks t ON t.id=(SELECT id FROM tasks WHERE context_id=c.id AND state IN ('submitted','working','input-required') ORDER BY sequence DESC LIMIT 1)
LEFT JOIN workspaces w ON w.id=c.workspace_id
WHERE c.closed=0 AND c.id<>? AND COALESCE(c.route,c.originator)=? AND a.state='active'`

// siblingsCount and siblingsList are the sibling count and list (?: the
// context, for the list also first the context, then the holder and the
// bound).
const (
	siblingsCount = `SELECT COUNT(*) ` + siblingsFrom
	// Only a name a human gave: a task name or an adapter title can
	// repeat a brief's text.
	siblingsList = `SELECT a.handle,COALESCE(NULLIF(a.owner_name,''),CASE WHEN a.name_source='user' THEN a.name END,''),
t.state,COALESCE(t.reason,''),t.title,COALESCE(c.workspace_id=(SELECT workspace_id FROM contexts WHERE id=?),0),
COALESCE(w.name,''),COALESCE(w.title,''),COALESCE(w.path,''),COALESCE(w.kind,'') ` + siblingsFrom + `
ORDER BY c.sequence LIMIT ?`
)

// siblings names, for a context's next attempt, the agents its executor may
// usefully send to: the executors of the open contexts its originator holds
// now (after any claim) that have a task that has not ended, at most
// MaxSiblings with how many more there are, and that originator's roster
// handle.
func siblings(ctx context.Context, tx *sql.Tx, contextID string) ([]Sibling, int, string, error) {
	var holder string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(route,originator) FROM contexts WHERE id=?`, contextID).Scan(&holder); err != nil {
		return nil, 0, "", notFound(err)
	}
	var total int
	if err := tx.QueryRowContext(ctx, siblingsCount, contextID, holder).Scan(&total); err != nil {
		return nil, 0, "", err
	}
	rows, err := tx.QueryContext(ctx, siblingsList, contextID, contextID, holder, MaxSiblings)
	if err != nil {
		return nil, 0, "", err
	}
	var out []Sibling
	for rows.Next() {
		var s Sibling
		var reason, wsName, wsTitle, wsPath, wsKind string
		if err := rows.Scan(&s.Handle, &s.Name, &s.State, &reason, &s.Title, &s.SameWorkspace, &wsName, &wsTitle, &wsPath, &wsKind); err != nil {
			rows.Close()
			return nil, 0, "", err
		}
		if !s.SameWorkspace && wsPath != "" {
			if wsTitle != "" {
				s.Workspace = wsName
			}
			if wsTitle != "" || wsKind == DirectoryKind {
				s.Dir = wsPath
			}
		}
		if reason != "" {
			s.State += "/" + reason
		}
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, "", err
	}
	originator, err := activeHandle(ctx, tx, holder)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, "", err
	}
	return out, total - len(out), originator, nil
}

// sendingContextSelect is the sending session's context, its holder and
// its executor's handle.
const sendingContextSelect = `SELECT c.id,COALESCE(c.route,c.originator),COALESCE(g.handle,'') FROM sessions s JOIN contexts c ON c.id=s.context_id
LEFT JOIN agents g ON g.kind='executor' AND g.native_key=c.id WHERE s.id=?`

// siblingSend binds, at import, a message an executor sent: the import is
// its linearization point, and the sender is the session and attempt the
// journal names. To a sibling executor (an open context its originator
// holds now) it becomes a followUp to the task that sibling governs (its
// newest task that has not ended); to that originator's roster handle it is
// a peer message. Anything else is refused: a message from Cuejack to the
// sending task says why, or a sibling notice to its originator when the
// sending attempt may not send. A refusal is data, never an import error, so
// the page still applies once.
func siblingSend(ctx context.Context, tx *sql.Tx, a Attempt, s ObservedSend) error {
	var contextID, holder, sender string
	if err := tx.QueryRowContext(ctx, sendingContextSelect, a.SessionID).Scan(&contextID, &holder, &sender); err != nil {
		return err
	}
	// A send the ledger already bound or refused adds nothing again.
	key := "sibling:" + s.SendID
	var seen bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sibling_sends WHERE send_id=?)`, s.SendID).Scan(&seen); err != nil || seen {
		return err
	}
	// The bridge mints a send id per tool call, so a model's retry after a
	// lost reply has a new one: the whole request (the sending session, the
	// target, the text) within the window finds the original instead.
	// A record without a valid journal time takes no part in the window, in
	// either direction: no time is made up for it, so it never merges with
	// another send. It is a new message, and an event shows the gap.
	sent, timed := sentAt(s)
	repeat := false
	var err error
	if timed {
		if repeat, err = sentRecently(ctx, tx, a.SessionID, s.To, s.Text, filesSig(s.Files), sent, s.Ask); err != nil {
			return err
		}
	}
	var at any
	if timed {
		at = sent
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sibling_sends(send_id,session_id,target,body,sent_at,created_at,ask,files) VALUES(?,?,?,?,?,?,?,?)`,
		s.SendID, a.SessionID, s.To, s.Text, at, now(), s.Ask, filesSig(s.Files)); err != nil {
		return err
	}
	if !timed {
		if err := event(ctx, tx, a.TaskID, a.ID, "sibling.untimed", s.SendID+" to "+s.To+" has no journal time; it is not compared with other sends"); err != nil {
			return err
		}
	}
	if repeat {
		return event(ctx, tx, a.TaskID, a.ID, "sibling.repeat", s.SendID+" repeats an identical send to "+s.To+"; nothing new is stored")
	}
	// A refusal reaches the executor that sent: a message from Cuejack to
	// its task, steered or queued and held before its report like a
	// sibling's message.
	var refuseTo func(target, key, why string) error
	refuse := func(why string) error { return refuseTo(s.To, key, why) }
	refuseTo = func(target, key, why string) error {
		to := target
		if s.Ask {
			to = "your originator (an ask)"
		}
		text := fmt.Sprintf("Cuejack did not deliver your message to %s: %s. Its text begins: %s", to, why, clipText(s.Text, RefusalTextStart))
		own, err := load(ctx, tx, a.TaskID)
		if err != nil {
			return err
		}
		d, err := steerTarget(ctx, tx, own)
		if err != nil {
			return err
		}
		id, err := identifier("msg_")
		if err != nil {
			return err
		}
		if err := insertMessage(ctx, tx, id, a.TaskID, holder, key, text, Steer, "", "", 0, true, d); err != nil {
			return err
		}
		return event(ctx, tx, a.TaskID, a.ID, "sibling.refused", s.SendID+" to "+target+": "+why+" (told in "+id+", "+d.mode+")")
	}
	// The import is the linearization point: only an attempt that still
	// governs a task that has not ended sends. The host lets an idle
	// attempt send, but a cancel of an idle task reaches the ledger only.
	var ownState, ownCurrent string
	var ownCancel bool
	if err := tx.QueryRowContext(ctx, `SELECT state,COALESCE(current_attempt,''),cancel_requested FROM tasks WHERE id=?`, a.TaskID).
		Scan(&ownState, &ownCurrent, &ownCancel); err != nil {
		return notFound(err)
	}
	if why := senderIneligible(ownState, ownCurrent, ownCancel, a.ID); why != "" {
		if err := event(ctx, tx, a.TaskID, a.ID, "sibling.refused", s.SendID+" to "+s.To+": "+why); err != nil {
			return err
		}
		to := s.To
		if s.Ask {
			to = "you (an ask)"
		}
		detail := fmt.Sprintf("Executor %s sent a message to %s. Cuejack did not deliver it: %s. Its text: %s", label(sender, a.TaskID), to, why, clipText(s.Text, 2048))
		return notifyDetail(ctx, tx, a.TaskID, a.ID, NoticeSibling, key, detail)
	}
	if sender == "" {
		return refuse("the sending executor is not on the agent roster")
	}
	if !CheckBody(s.Text) {
		return refuse("the text is not a valid message")
	}
	// Inside a swarm, to is a member's name or handle, or all; the
	// finalizer is the swarm's one way to the caller (swarm.md).
	parent, err := memberParent(ctx, tx, contextID)
	if err != nil {
		return err
	}
	// The originator a send reaches (askHolder) and the task an ask shows
	// on: the finalizer's ask goes to the caller, the parent's holder, and
	// shows on the parent; a member sends only to members.
	askHolder, askTask := holder, a.TaskID
	if parent != "" && s.Ask {
		fin, err := swarmFrame(ctx, tx, parent, contextID)
		if err != nil {
			return err
		}
		if fin.Name != fin.Finalizer {
			return refuse("a swarm member does not ask the caller; send it to the finalizer, " + fin.Finalizer + ", by name")
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(route,originator) FROM tasks WHERE id=?`, parent).Scan(&askHolder); err != nil {
			return err
		}
		askTask = parent
	}
	if parent != "" && !s.Ask {
		targets, err := swarmTargets(ctx, tx, parent, contextID, s.To)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			return refuse("no member of your swarm has this name or handle; send to a member's name or handle, or all")
		}
		all := strings.EqualFold(s.To, MemberAll)
		if !all && len(targets) > 1 {
			// A roster from before handles kept apart from member names.
			return refuse("the name or handle names more than one member of your swarm")
		}
		for _, t := range targets {
			k := key
			if all {
				k = key + ":" + t.Handle
			}
			if err := toSibling(ctx, tx, a, s, sender, holder, contextID, t.ContextID, t.Handle, k, parent, refuseTo); err != nil {
				return err
			}
		}
		return nil
	}
	if s.Ask {
		// An ask goes to the originator's roster handle as the framing
		// names it (siblings).
		to, err := activeHandle(ctx, tx, askHolder)
		if errors.Is(err, sql.ErrNoRows) {
			return refuse("your originator is not on the agent roster")
		} else if err != nil {
			return err
		}
		s.To = to
	}
	var kind, targetKey string
	var targetOriginator sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT kind,native_key,originator FROM agents WHERE handle=?`, s.To).Scan(&kind, &targetKey, &targetOriginator)
	if errors.Is(err, sql.ErrNoRows) {
		return refuse("no agent has this handle; an executor sends only to the handles in its prompt (the siblings list and the line \"Your originator\")")
	} else if err != nil {
		return err
	}
	// One thread per pair of handles counts the pair's hops, so
	// from HopNote both sides of a loop read the wrap-up note. It has no
	// limit (long work can need many messages) and opens only for a send
	// that may go.
	if kind != KindExecutor {
		var thread string
		if !targetOriginator.Valid || targetOriginator.String != askHolder {
			return refuse("the agent is neither a sibling executor nor the originator")
		}
		if thread, _, err = pairThread(ctx, tx, sender, s.To); err != nil {
			return err
		}
		// A send is queued, whatever the task's state (senderIneligible has
		// refused one from an ended task); an ask steers by default: the
		// service observes the originator's turn and decides, once
		// (ResolveSend); no plugin is asked inside this transaction.
		mode, unresolved := DeliveryQueue, false
		if s.Ask {
			mode, unresolved = DeliverySteer, true
		}
		in := SendIn{Sender: sender, To: s.To, Recipient: s.To, Key: key, Body: s.Text, Delivery: mode,
			Thread: thread, Unresolved: unresolved, Files: s.Files}
		if s.Ask {
			in.AskTask = askTask
		}
		m, dup, err := sendLocked(ctx, tx, in)
		switch {
		case err == nil && dup:
			return nil
		case err == nil:
			// The task and attempt it bound to, kept with the task: the peer
			// message names only the sender.
			return event(ctx, tx, a.TaskID, a.ID, EventOriginatorSent, m.ID+" to "+s.To)
		case errors.Is(err, ErrRecipientEnded):
			return refuse("the originator's session ended")
		case errors.Is(err, ErrQueueFull):
			return refuse(fmt.Sprintf("the originator has %d messages it did not read yet", MaxQueued))
		case errors.Is(err, ErrConflict), errors.Is(err, ErrInvalid), errors.Is(err, ErrDenied), errors.Is(err, ErrNotFound):
			return refuse("the message was refused")
		}
		return err
	}
	return toSibling(ctx, tx, a, s, sender, holder, contextID, targetKey, s.To, key, "", refuseTo)
}

// toSibling delivers a send to the sibling executor of context targetKey
// (handle to): a followUp to the task it governs, its newest task that has
// not ended. In a swarm (parent set), a send to a member whose task ended
// is refused. key is the message's request key; refuseTo tells the sender
// why not.
func toSibling(ctx context.Context, tx *sql.Tx, a Attempt, s ObservedSend, sender, holder, contextID, targetKey, to, key, parent string,
	refuseTo func(target, key, why string) error) error {
	refuse := func(why string) error { return refuseTo(to, key, why) }
	var thread string
	var hops int64
	var err error
	var targetHolder string
	var closed bool
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(route,originator),closed FROM contexts WHERE id=?`, targetKey).Scan(&targetHolder, &closed); err != nil {
		return notFound(err)
	}
	switch {
	case targetKey == contextID:
		return refuse("an executor does not send to itself")
	case targetHolder != holder || closed:
		return refuse("the agent is not a sibling executor of the same originator")
	}
	var taskID, state, reason string
	var cancel bool
	err = tx.QueryRowContext(ctx, `SELECT id,state,COALESCE(reason,''),cancel_requested FROM tasks WHERE context_id=?
AND state IN ('submitted','working','input-required') ORDER BY sequence DESC LIMIT 1`, targetKey).Scan(&taskID, &state, &reason, &cancel)
	if errors.Is(err, sql.ErrNoRows) && parent != "" {
		// No message starts member work.
		open, oerr := swarmOpen(ctx, tx, parent)
		switch {
		case oerr != nil:
			return oerr
		case !open:
			return refuse("the swarm has ended")
		}
		return refuse("the member's task has ended")
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refuse("the sibling has no task that has not ended")
	case err != nil:
		return err
	case cancel:
		return refuse("the sibling's task " + taskID + " has a cancel request")
	case reason == ReasonOwnerResolution:
		return refuse("the sibling's task " + taskID + " waits for owner resolution")
	}
	if thread, hops, err = pairThread(ctx, tx, sender, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET hops=hops+1,updated_at=? WHERE id=?`, now(), thread); err != nil {
		return err
	}
	id, err := identifier("msg_")
	if err != nil {
		return err
	}
	// Like the originator's message, it steers into the sibling's running
	// turn where its adapter can, else waits for its next turn.
	target, err := load(ctx, tx, taskID)
	if err != nil {
		return err
	}
	d, err := steerTarget(ctx, tx, target)
	if err != nil {
		return err
	}
	if err := insertMessage(ctx, tx, id, taskID, holder, key, s.Text, Steer, sender, thread, hops+1, false, d); err != nil {
		return err
	}
	if _, err := insertUses(ctx, tx, OwnerMessage, id, target.ContextID, s.Files, nil); err != nil {
		return err
	}
	if err := event(ctx, tx, taskID, "", "message.queued", id+" ("+d.mode+") from sibling "+sender+" (task "+a.TaskID+")"); err != nil {
		return err
	}
	return event(ctx, tx, a.TaskID, a.ID, EventSiblingSent, id+" to "+to+" (task "+taskID+", "+d.mode+")")
}

// senderIneligible says why a send's attempt may not send now, or "".
func senderIneligible(state, current string, cancel bool, attemptID string) string {
	switch {
	case Terminal(state):
		return "the sending task is " + state
	case cancel:
		return "the sending task has a cancel request"
	case current != attemptID:
		return "the sending attempt " + attemptID + " no longer governs its task"
	}
	return ""
}

// sentRecently reports whether the executor of session sent the same text
// to the same agent within SiblingWindow of sent, by the times their host
// journaled them, whatever became of it. A daemon that was down imports
// them late, and recovery imports a backlog at once; neither changes when
// they were sent. A send without a time never matches.
func sentRecently(ctx context.Context, tx *sql.Tx, sessionID, target, body, files, sent string, ask bool) (bool, error) {
	var seen bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sibling_sends WHERE session_id=? AND target=? AND body=? AND files=? AND ask=? AND sent_at IS NOT NULL
AND abs(julianday(sent_at)-julianday(?))*86400<=?)`, sessionID, target, body, files, ask, sent, SiblingWindow.Seconds()).Scan(&seen)
	return seen, err
}

// sentAt is the send's journal time, and false when the record has no
// valid one.
func sentAt(s ObservedSend) (string, bool) {
	at, err := time.Parse(time.RFC3339Nano, s.At)
	if err != nil {
		return "", false
	}
	return Stamp(at), true
}

// pairThread returns the thread of two handles, in either order, with its
// hop count, opening it at the first send between them.
func pairThread(ctx context.Context, tx *sql.Tx, a, b string) (string, int64, error) {
	if b < a {
		a, b = b, a
	}
	pair := a + " " + b
	var id string
	var hops int64
	err := tx.QueryRowContext(ctx, `SELECT id,hops FROM threads WHERE pair=?`, pair).Scan(&id, &hops)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, hops, err
	}
	if id, err = identifier("thr_"); err != nil {
		return "", 0, err
	}
	at := now()
	_, err = tx.ExecContext(ctx, `INSERT INTO threads(id,hops,pair,created_at,updated_at) VALUES(?,0,?,?,?)`, id, pair, at, at)
	return id, 0, err
}

func label(handle, taskID string) string { return handle + " (task " + taskID + ")" }

// clipText keeps at most n bytes of s, cut at a rune boundary.
func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return strings.TrimSpace(s[:n]) + " …"
}

// notifyDetail adds a task notice with a detail, once per fact, for the
// task's notice route.
func notifyDetail(ctx context.Context, tx *sql.Tx, taskID, attemptID, kind, fact, detail string) error {
	id, err := identifier("ntc_")
	if err != nil {
		return err
	}
	var attempt any
	if attemptID != "" {
		attempt = attemptID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO notices(id,originator,route_version,kind,fact,task_id,attempt_id,detail,created_at)
SELECT ?,COALESCE(route,originator),route_version,?,?,id,?,?,? FROM tasks WHERE id=? AND `+notMember+` ON CONFLICT(fact) DO NOTHING`,
		id, kind, fact, attempt, detail, now(), taskID)
	return err
}
