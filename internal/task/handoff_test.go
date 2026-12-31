package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"testing"
)

// handoffFixture: claude:a has a task and runs (its waiter wa is live);
// claude:b is a new session registered as its own role with waiter wb.
func handoffFixture(t *testing.T) (*fixture, Task, Agent) {
	t.Helper()
	f, tk, entry := linkFixture(t)
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:b", "wb", claudeAgent("b", "/work")); err != nil {
		t.Fatal(err)
	}
	return f, tk, entry
}

func (f *fixture) handoff(from, to, key string) (HandoffResult, error) {
	return f.s.Handoff(f.ctx, from, to, key, from+">"+to)
}

func refusal(t *testing.T, err error, reason, other string) {
	t.Helper()
	var r *HandoffRefused
	if !errors.As(err, &r) || r.Reason != reason || r.Other != other || !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want refusal %s naming %q", err, reason, other)
	}
}

// A handoff takes the new session's own entry away: an undo of a hide of it
// and another session still shows the other, and a hide of it is refused.
func TestUndoOfAHideSkipsAHandedOffEntry(t *testing.T) {
	t.Parallel()
	f, _, _ := handoffFixture(t)
	own, err := f.s.AgentsOf(f.ctx, "claude:b")
	if err != nil || len(own) != 1 {
		t.Fatal(own, err)
	}
	both := []string{own[0].Handle, f.peer("c")}
	must(t, f.s.HideSessions(f.ctx, both, "Hidden.", false), nil)
	if _, err := f.handoff("claude:a", "claude:b", "k1"); err != nil {
		t.Fatal(err)
	}
	must(t, f.s.HideSessions(f.ctx, both, "Hidden.", true), nil)
	if a, err := f.s.AgentByHandle(f.ctx, both[1]); err != nil || a.Forgotten {
		t.Fatal(a, err)
	}
	must(t, f.s.HideSessions(f.ctx, both, "Hidden.", false), ErrNotFound)
	if a, err := f.s.AgentByHandle(f.ctx, both[1]); err != nil || a.Forgotten {
		t.Fatal(a, err)
	}
}

// The old session still runs: the handoff moves the role's waiter, the old
// waiter is superseded, and its later release releases nothing.
func TestHandoffBindsTheRole(t *testing.T) {
	t.Parallel()
	f, tk, before := handoffFixture(t)
	c := f.peer("c")
	m, _ := f.send(SendIn{Sender: c, Recipient: before.Handle, Key: "m1", Body: "for the old session"})
	got, err := f.handoff("claude:a", "claude:b", "k1")
	if err != nil || got != (HandoffResult{From: "claude:a", To: "claude:b", Role: "claude:a"}) {
		t.Fatal(got, err)
	}
	if b, _ := f.s.SessionRole(f.ctx, "claude:b"); b.State != SessionBound || b.Role != "claude:a" {
		t.Fatal(b)
	}
	if a, _ := f.s.SessionRole(f.ctx, "claude:a"); a.State != SessionRetired || a.Successor != "claude:b" {
		t.Fatal(a)
	}
	// B's own registration is gone: a bound session has none.
	if _, err := f.s.OriginatorByID(f.ctx, "claude:b"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if own, err := f.s.AgentsOf(f.ctx, "claude:b"); err != nil || len(own) != 0 {
		t.Fatal(own, err)
	}
	// A's running waiter is superseded at once; its exit releases nothing.
	must(t, f.s.TouchWaiter(f.ctx, "claude:a", "wa"), ErrSuperseded)
	if released, err := f.s.ReleaseWaiter(f.ctx, "claude:a", "wa"); err != nil || released {
		t.Fatal(released, err)
	}
	must(t, f.s.CheckWaiter(f.ctx, "claude:a", "wb"), nil)
	if cur, err := f.s.PeerMessageByID(f.ctx, m.ID); err != nil || cur.State != MessageQueued {
		t.Fatalf("the message for the role is %q, %v", cur.State, err)
	}
	// B's waiter under its own key is not found and registers again.
	must(t, f.s.TouchWaiter(f.ctx, "claude:b", "wb"), ErrNotFound)
	o, role, err := f.s.RegisterSessionWaiter(f.ctx, "claude:b", "wb", claudeAgent("b", "/work"))
	if err != nil || role != "claude:a" || o.ID != "claude:a" {
		t.Fatal(o, role, err)
	}
	after, err := f.s.AgentsOf(f.ctx, "claude:a")
	if err != nil || len(after) != 1 || after[0].Handle != before.Handle || after[0].State != AgentActive {
		t.Fatal(after, err)
	}
	if got := f.get(tk.ID); got.Originator != "claude:a" {
		t.Fatal(got.Originator)
	}
	if native, err := f.s.NativeOf(f.ctx, "claude:a"); err != nil || native != "b" {
		t.Fatal(native, err)
	}
	if _, _, err := f.s.RegisterSessionWaiter(f.ctx, "claude:a", "wa2", claudeAgent("a", "/work")); !errors.Is(err, ErrRetired) {
		t.Fatal(err)
	}
	// An exact repeat returns the recorded result; the key with another
	// request is refused.
	if again, found, err := f.s.HandoffByKey(f.ctx, "k1", "claude:a>claude:b"); err != nil || !found || again != got {
		t.Fatal(again, found, err)
	}
	if again, err := f.handoff("claude:a", "claude:b", "k1"); err != nil || again != got {
		t.Fatal(again, err)
	}
	_, err = f.handoff("claude:a", "claude:c", "k1")
	refusal(t, err, HandoffKeyReused, "claude:a")
	// A bound session hands off in turn: the chain keeps the role.
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:d", "wd", claudeAgent("d", "/work")); err != nil {
		t.Fatal(err)
	}
	if next, err := f.handoff("claude:b", "claude:d", "k2"); err != nil || next.Role != "claude:a" {
		t.Fatal(next, err)
	}
	if bound, err := f.s.BoundSession(f.ctx, "claude:a"); err != nil || bound != "claude:d" {
		t.Fatal(bound, err)
	}
	must(t, f.s.TouchWaiter(f.ctx, "claude:a", "wb"), ErrSuperseded)
}

// The old session's late poll is superseded for every state of the new
// session that a handoff accepts; the states it cannot fence are refused.
func TestHandoffLatePollFence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		setup  func(f *fixture)
		refuse string
	}{
		{name: "live", setup: func(*fixture) {}},
		{name: "silent", setup: func(f *fixture) {
			if _, err := f.s.write(`UPDATE originators SET seen_at='2000-01-01T00:00:00Z' WHERE id='claude:b'`); err != nil {
				f.t.Fatal(err)
			}
		}},
		{name: "old session ended first", setup: func(f *fixture) {
			if _, err := f.s.ReleaseWaiter(f.ctx, "claude:a", "wa"); err != nil {
				f.t.Fatal(err)
			}
		}},
		{name: "released", refuse: HandoffEnded, setup: func(f *fixture) {
			if _, err := f.s.ReleaseWaiter(f.ctx, "claude:b", "wb"); err != nil {
				f.t.Fatal(err)
			}
		}},
		{name: "same waiter", refuse: HandoffSameLoad, setup: func(f *fixture) {
			if _, err := f.s.RegisterWaiter(f.ctx, "claude:b", "wa", claudeAgent("b", "/work")); err != nil {
				f.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _, _ := handoffFixture(t)
			c.setup(f)
			_, err := f.handoff("claude:a", "claude:b", "k")
			if c.refuse != "" {
				refusal(t, err, c.refuse, "claude:b")
				if a, _ := f.s.SessionRole(f.ctx, "claude:a"); a.State != "" {
					t.Fatal("a refused handoff retired the old session")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			must(t, f.s.TouchWaiter(f.ctx, "claude:a", "wa"), ErrSuperseded)
			if released, err := f.s.ReleaseWaiter(f.ctx, "claude:a", "wa"); err != nil || released {
				t.Fatal(released, err)
			}
		})
	}
}

func TestHandoffRefusals(t *testing.T) {
	t.Parallel()
	f, _, _ := handoffFixture(t)
	_, err := f.handoff("claude:a", "claude:z", "k")
	refusal(t, err, HandoffUnregistered, "claude:z")
	_, err = f.handoff("claude:a", "claude:a", "k")
	must(t, err, ErrInvalid)

	// A retired session, and a session that already serves another role.
	if _, err := f.handoff("claude:a", "claude:b", "k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RegisterWaiter(f.ctx, "claude:c", "wc", claudeAgent("c", "/work")); err != nil {
		t.Fatal(err)
	}
	_, err = f.handoff("claude:a", "claude:c", "k2")
	refusal(t, err, HandoffRetired, "claude:b")
	_, err = f.handoff("claude:c", "claude:b", "k3")
	refusal(t, err, HandoffBound, "claude:a")
}

// A record that names the new session's key or handle refuses the
// handoff and changes nothing; its turns and offers do not.
func TestHandoffRefusesTheNewSessionsWork(t *testing.T) {
	t.Parallel()
	own := func(t *testing.T) (*fixture, string) {
		f, _, _ := handoffFixture(t)
		b, err := f.s.AgentsOf(f.ctx, "claude:b")
		if err != nil || len(b) != 1 {
			t.Fatal(b, err)
		}
		return f, b[0].Handle
	}
	for _, c := range []struct {
		name string
		add  func(f *fixture, handle string)
	}{
		{"delegated task", func(f *fixture, _ string) {
			f.delegate("kb", "b's own", func(d *Delegate) { d.Originator = "claude:b" })
		}},
		{"schedule to its handle", func(f *fixture, h string) { f.heartbeat(h, "") }},
		{"peer message it sent", func(f *fixture, h string) {
			f.send(SendIn{Sender: h, Recipient: f.peer("c"), Key: "m", Body: "keep my sender"})
		}},
		{"peer message to it", func(f *fixture, h string) {
			f.send(SendIn{Sender: f.peer("c"), Recipient: h, Key: "m", Body: "for b"})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h := own(t)
			c.add(f, h)
			_, err := f.handoff("claude:a", "claude:b", "k")
			refusal(t, err, HandoffOwnRecords, "claude:b")
			if b, _ := f.s.SessionRole(f.ctx, "claude:b"); b.State != "" {
				t.Fatal("a refused handoff wrote a binding", b)
			}
		})
	}
	f, _ := own(t)
	if _, err := f.s.write(`INSERT INTO session_turns(originator,turn_id,ended,seen_at) VALUES('claude:b','t1',1,'2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handoff("claude:a", "claude:b", "k"); err != nil {
		t.Fatal(err)
	}
	var turns int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM session_turns WHERE originator='claude:b'`).Scan(&turns); err != nil || turns != 0 {
		t.Fatal(turns, err)
	}
}

// Every column that can name a session's key or handle is in one of the
// handoff's lists or exempt with its reason, so a new referring column
// fails here until it is placed.
func TestHandoffRefsCoverTheSchema(t *testing.T) {
	t.Parallel()
	exempt := map[string]string{
		"session_roles.session":                "the binding itself, checked by its state",
		"session_roles.role":                   "the binding itself, checked by its state",
		"session_roles.successor":              "the binding itself, checked by its state",
		"agents.handle":                        "the entry's own handle, deleted with the entry",
		"approvals.session_id":                 "an executor session",
		"questions.session_id":                 "an executor session",
		"attempts.session_id":                  "an executor session",
		"sibling_sends.session_id":             "an executor session",
		"sibling_sends.target":                 "an executor's sibling handle",
		"approvals.decided_by":                 "a decision on a task, which is the record",
		"approvals.outcome_by":                 "a decision on a task, which is the record",
		"questions.answered_by":                "an answer on a task, which is the record",
		"questions.outcome_by":                 "an answer on a task, which is the record",
		"provider_limits.responded_by":         "a provider response, not a session's",
		"joined_responses.session":             "a provider response, not a session's",
		"channel_subscriptions.target":         "a delivery target; the subscription's originator is checked",
		"contexts.remote_from":                 "a session of another machine",
		"peer_messages.remote_handle":          "a session of another machine",
		"repo_bases.set_by":                    "a repository's setting, not a session's work",
		"schedules.target":                     "a target kind",
		"tables.role":                          "a table role",
		"usage_items.session":                  "usage is kept by native session, not by role",
		"usage_items.agent":                    "usage is kept by native session, not by role",
		"usage_loads.session":                  "usage is kept by native session, not by role",
		"usage_series.session":                 "usage is kept by native session, not by role",
		"usage_series.role":                    "usage is kept by native session, not by role",
		"usage_tokens.session_id":              "usage is kept by native session, not by role",
		"usage_turns.session_id":               "usage is kept by native session, not by role",
		"schedule_occurrences.peer_message_id": "a message id, its message is checked",
		"swarm_members.role":                   "a member's role in its swarm, text its caller wrote",
	}
	identity := regexp.MustCompile(`^(originator|route|key_owner|set_by|sender|recipient|handle|remote_handle|assignee|created_by|[a-z]+_by|session|session_id|agent|target|remote_from|successor|role)$`)
	listed := map[string]bool{}
	for _, r := range append(slices.Clone(handoffRefs), handoffRegistration...) {
		listed[r.table+"."+r.column] = true
	}
	f := newFixture(t)
	rows, err := f.s.db.QueryContext(f.ctx, `SELECT m.name,p.name FROM sqlite_master m, pragma_table_info(m.name) p WHERE m.type='table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		at := table + "." + column
		seen[at] = true
		if identity.MatchString(column) && !listed[at] && exempt[at] == "" {
			t.Errorf("%s can name a session: add it to handoffRefs, handoffRegistration, or this test's exemptions with the reason", at)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for at := range listed {
		if !seen[at] {
			t.Errorf("%s is listed but not in the ledger", at)
		}
	}
	for at := range exempt {
		if !seen[at] {
			t.Errorf("%s is exempt but not in the ledger", at)
		}
	}
}

// While a peer task handed to the old session has not ended, the handoff
// is refused and names the task: its turn's end would be inferred from the
// new session's turns. Once the task ended, it hands off.
func TestHandoffRefusesWhileAPeerTurnRuns(t *testing.T) {
	t.Parallel()
	p := newPeerFixture(t)
	p.peer("p2")
	work := p.delegate("k", "peer work")
	p.show("turn-from", p.assigned()...)
	p.state(work.ID, Working)
	_, err := p.handoff("claude:p1", "claude:p2", "k1")
	refusal(t, err, HandoffBusy, work.ID)
	if b, _ := p.s.SessionRole(p.ctx, "claude:p1"); b.State != "" {
		t.Fatal("a refused handoff retired the old session", b)
	}
	// The turn ended without a report: the task has not ended, still busy.
	p.turn("turn-from", false)
	p.state(work.ID, InputRequired+"/"+ReasonNoReport)
	_, err = p.handoff("claude:p1", "claude:p2", "k1")
	refusal(t, err, HandoffBusy, work.ID)
	// A task that ended frees the role.
	if got, _ := p.report(work, work.AttemptID, "succeeded"); got.State != Completed {
		t.Fatal(got.State)
	}
	if _, err := p.handoff("claude:p1", "claude:p2", "k1"); err != nil {
		t.Fatal(err)
	}
}

// An accepted residual. A follow-up attempt completes the task
// while the first attempt has no recorded end. Unbound, nothing ever ends
// that attempt, not even a newer turn of its own session; so busy is the
// task's state only, and the handoff goes on. Bound, a newer turn of the
// role's session (after a handoff, the new session's) ends it, as a newer
// turn of the old session would on main: the attempt row, its audit event
// and the task's version (the attempt trigger) change, with no task state,
// notice or digest.
func TestHandoffOrphanAttemptIsAResidual(t *testing.T) {
	t.Parallel()
	for _, bound := range []bool{true, false} {
		t.Run(fmt.Sprintf("first turn bound %t", bound), func(t *testing.T) {
			p := newPeerFixture(t)
			p.peer("p2")
			work := p.delegate("work", "first attempt")
			first := p.assigned()
			if len(first) != 1 {
				t.Fatal(first)
			}
			turn := ""
			if bound {
				turn = "source-first-turn"
			}
			p.show(turn, first[0])
			p.state(work.ID, Working)
			if _, _, err := p.s.Message(p.ctx, MessageIn{Originator: "claude:lead", TaskID: work.ID, Key: "next", Text: "follow up", WhenBusy: FollowUp}); err != nil {
				t.Fatal(err)
			}
			second := p.assigned()
			if len(second) != 1 || second[0].AttemptID == work.AttemptID {
				t.Fatal(second)
			}
			p.show("source-second-turn", second[0])
			if result, _ := p.report(work, second[0].AttemptID, "succeeded"); result.State != Completed {
				t.Fatal(result.State)
			}
			count := func(query string) (n int) {
				t.Helper()
				if err := p.s.db.QueryRow(query, work.ID).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			const notices = `SELECT count(*) FROM notices WHERE task_id=?`
			const digests = `SELECT count(*) FROM digest_notices dn JOIN notices n ON n.id=dn.notice_id WHERE n.task_id=?`
			const ended = `SELECT count(*) FROM events WHERE task_id=? AND kind='attempt.ended'`
			before := [3]int{count(notices), count(digests), count(ended)}
			version := p.get(work.ID).Version
			if !bound {
				// The old session's own newer turn ends nothing: no path
				// ends an attempt with no bound turn.
				p.turn("source-third-turn", true)
				if a, err := attemptByID(p.ctx, p.s.db, work.AttemptID); err != nil || a.Phase != PhaseRunning || a.EndedAt != "" {
					t.Fatalf("first attempt: %+v %v", a, err)
				}
			}
			if _, err := p.handoff("claude:p1", "claude:p2", "k"); err != nil {
				t.Fatal("an orphan attempt of a completed task keeps the role busy", err)
			}
			if _, _, err := p.s.RegisterSessionWaiter(p.ctx, "claude:p2", "wtr_p2", claudeAgent("p2", "/w")); err != nil {
				t.Fatal(err)
			}
			if _, _, err := p.s.ObserveSession(p.ctx, "claude:p1", "wtr_p2", 1, json.RawMessage(`{"turnId":"destination-turn","running":true}`), true); err != nil {
				t.Fatal(err)
			}
			p.state(work.ID, Completed)
			a, err := attemptByID(p.ctx, p.s.db, work.AttemptID)
			if err != nil {
				t.Fatal(err)
			}
			wantEnded := 0
			if bound {
				wantEnded = 1
				if a.Phase != PhaseEnded || a.EndedAt == "" {
					t.Fatalf("bound first attempt: %+v", a)
				}
			} else if a.Phase != PhaseRunning || a.EndedAt != "" {
				t.Fatalf("unbound first attempt: %+v", a)
			}
			after := [3]int{count(notices), count(digests), count(ended)}
			if after != [3]int{before[0], before[1], before[2] + wantEnded} {
				t.Fatalf("notices, digest members, attempt.ended events: before %v, after %v", before, after)
			}
			// The attempt trigger moves the task's version with the
			// attempt's update: task views carry attempts.
			if got := p.get(work.ID).Version; got != version+int64(wantEnded) {
				t.Fatalf("task version: before %d, after %d", version, got)
			}
		})
	}
}
