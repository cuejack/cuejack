package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/task"
)

// open delegates a task from originator and starts its attempt; idle
// ends its turn without a report (input-required, no-report).
func (e *digestEnv) open(originator, title string, idle bool) Task {
	e.t.Helper()
	tk, err := e.svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: originator, Key: title, Profile: "fake", Brief: "fixture",
		Title: title, Cwd: e.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		e.t.Fatal(err)
	}
	ses := started(e.t, e.store, tk)
	if idle {
		ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	}
	return tk
}

// reportedBy delegates a task from originator and imports its report and
// turn end.
func (e *digestEnv) reportedBy(originator, title string, r task.ObservedReport) Task {
	e.t.Helper()
	tk, err := e.svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: originator, Key: title, Profile: "fake", Brief: "fixture",
		Title: title, Cwd: e.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		e.t.Fatal(err)
	}
	ses := started(e.t, e.store, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &r}, task.Observation{Kind: task.ObsTurnEnd})
	return tk
}

func (e *digestEnv) view(ids ...string) SessionView {
	e.t.Helper()
	v, err := e.svc.SessionView(context.Background(), Owner, SessionViewRequest{Sessions: ids})
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func mustSize(t *testing.T, v any) int {
	t.Helper()
	n, err := answerSize(v)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// sessionFlow is the lead session's life: it registered with its harness
// session id (digestSetup), originates a task whose result a pull poll
// hands over, a working and a waiting task, and ends.
func sessionFlow(t *testing.T) (e *digestEnv, polled string, working, waiting Task) {
	t.Helper()
	e = digestSetup(t)
	ctx := context.Background()
	e.reported("first", task.ObservedReport{Outcome: "succeeded", Summary: "first done"})
	w := WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}
	p, err := e.svc.Poll(ctx, Agent, w, 0)
	if err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	polled = delivery.DigestIn(p.Text)
	if _, err := e.svc.Ack(ctx, Agent, AckRequest{Originator: "pull:lead", IDs: []string{p.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	working = e.open("pull:lead", "build the view", false)
	waiting = e.open("pull:lead", "wait for me", true)
	if r, err := e.svc.ReleaseWaiter(ctx, Agent, w); err != nil || !r["released"] {
		t.Fatal("the session end", r, err)
	}
	return e, polled, working, waiting
}

func TestSessionViewByHarnessSessionID(t *testing.T) {
	t.Parallel()
	e, polled, working, waiting := sessionFlow(t)
	before := e.view("lead")
	v := e.view("lead")
	if len(v.Sessions) != 1 {
		t.Fatalf("%+v", v)
	}
	s := v.Sessions[0]
	if s.Unknown || s.SessionID != "lead" || s.Harness != "pull" || s.Kind != task.KindSession || s.Handle != e.h["lead"] || s.Role != "pull:lead" ||
		s.Name == "" || s.State != task.AgentGone || !s.Stopped || s.Binding != "" {
		t.Fatalf("%+v", s)
	}
	if len(s.Tasks) != 2 || s.Tasks[0].TaskID != working.ID || s.Tasks[0].State != task.Working || s.Tasks[0].Title != "build the view" || s.Tasks[0].CreatedAt == "" ||
		s.Tasks[1].TaskID != waiting.ID || s.Tasks[1].State != task.InputRequired || s.Tasks[1].Reason != task.ReasonNoReport || s.TasksOmitted != 0 {
		t.Fatalf("%+v", s.Tasks)
	}
	if len(s.Notices) != 1 || s.Notices[0].DigestID != polled || s.Notices[0].Phase != task.DigestHanded || s.Notices[0].Handoff != HandoffHanded ||
		s.Notices[0].HandedAt == "" || s.Notices[0].Notice.Summary != "first done" || s.Notices[0].Evidence != EvidenceVisible ||
		s.Notices[0].Task == nil || s.Notices[0].Task.Title != "first" || s.NoticesOmitted != 0 {
		t.Fatalf("%+v", s.Notices)
	}
	// The same as the digest read gives for the item.
	d := e.read(polled)
	if s.Notices[0].Notice.ID != d.Items[0].Notice.ID || s.Notices[0].Task.State != d.Items[0].Task.State {
		t.Fatalf("%+v\n%+v", s.Notices[0], d.Items[0])
	}
	if mustSize(t, before) != mustSize(t, v) {
		t.Fatal("a second read differs: the read changed something")
	}
}

// receiptPush is a push plugin whose sessions take every send; a delivery
// shows as received while receipts is set.
type receiptPush struct {
	mu       sync.Mutex
	receipts bool
	inbox    map[string]bool
}

func (*receiptPush) Name() string                       { return "push" }
func (*receiptPush) Kind() harness.Kind                 { return harness.Push }
func (*receiptPush) CheckAddress(json.RawMessage) error { return nil }
func (p *receiptPush) Open(context.Context, harness.Target) (harness.Session, error) {
	return receiptSession{p}, nil
}

type receiptSession struct{ p *receiptPush }

func (receiptSession) Ready(context.Context) (bool, error) { return true, nil }
func (s receiptSession) Send(_ context.Context, d harness.Delivery) error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	if s.p.receipts {
		s.p.inbox[d.ID] = true
	}
	return nil
}
func (s receiptSession) Received(_ context.Context, id string) (bool, error) {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return s.p.inbox[id], nil
}
func (receiptSession) Close() {}

func TestSessionViewPushHandoffs(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	push := &receiptPush{receipts: true, inbox: map[string]bool{}}
	reg, err := newRegistry(push)
	if err != nil {
		t.Fatal(err)
	}
	p := fixtureProfile
	p.Provider, p.Path = "claude", "/bin/sh"
	svc := New(s, host.ProfilesConfig(reg, []host.Profile{p}), reg)
	svc.SetWorktreeRoot(t.TempDir())
	frozenBudget(svc)
	e := &digestEnv{t: t, svc: svc, store: s, path: path}
	ctx := context.Background()
	const role = "push:t1"
	if _, err := s.RegisterOriginator(ctx, role, json.RawMessage(`{"where":"here"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterAgent(ctx, task.AgentRegistration{Harness: "push", Surface: "cli", NativeKey: "t1", Cwd: "/", Repository: "/"}); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		delivery.Run(run, s, reg, delivery.Options{Interval: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	}()
	stopped := false
	halt := func() {
		if !stopped {
			stopped = true
			stop()
			<-done
		}
	}
	t.Cleanup(halt)
	// until waits for the dispatcher to leave the digest of the task's
	// notice in phase with the sent mark.
	until := func(taskID, phase string) string {
		t.Helper()
		end := time.Now().Add(10 * time.Second)
		for time.Now().Before(end) {
			var id string
			err := e.rawScan(`SELECT d.id FROM digests d JOIN digest_notices dn ON dn.digest_id=d.id JOIN notices n ON n.id=dn.notice_id
WHERE n.task_id=? AND d.phase=? AND d.sent=1`, []any{taskID, phase}, &id)
			if err == nil {
				return id
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("no %s digest of %s", phase, taskID)
		return ""
	}
	first := e.reportedBy(role, "first", task.ObservedReport{Outcome: "succeeded", Summary: "first done"})
	delivered := until(first.ID, task.DigestDelivered)
	push.mu.Lock()
	push.receipts = false
	push.mu.Unlock()
	second := e.reportedBy(role, "second", task.ObservedReport{Outcome: "succeeded", Summary: "second done"})
	sent := until(second.ID, task.DigestSending)
	halt()
	// A send intent withdrawn before any send.
	third := e.reportedBy(role, "third", task.ObservedReport{Outcome: "succeeded", Summary: "third done"})
	intent, err := s.BeginDigest(ctx, role, "push", task.DigestOptions{})
	if err != nil || intent == nil || intent.Notices[0].TaskID != third.ID {
		t.Fatal(intent, err)
	}
	if err := s.WithdrawDigest(ctx, intent.ID, intent.Sequence, "refused"); err != nil {
		t.Fatal(err)
	}
	n := e.view("t1").Sessions[0].Notices
	if len(n) != 2 || n[0].DigestID != sent || n[0].Handoff != HandoffSent || n[0].Phase != task.DigestSending || n[0].HandedAt != "" ||
		n[1].DigestID != delivered || n[1].Handoff != HandoffDelivered || n[1].Notice.TaskID != first.ID {
		t.Fatalf("%+v", n)
	}
}

// rawScan reads one row of the ledger behind the store's back.
func (e *digestEnv) rawScan(q string, args []any, dest ...any) error {
	e.t.Helper()
	dsn, err := ledgerdb.DSN(e.path)
	if err != nil {
		e.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	return db.QueryRow(q, args...).Scan(dest...)
}

func TestSessionViewUnknownAndListing(t *testing.T) {
	t.Parallel()
	e, _, _, _ := sessionFlow(t)
	bot := e.open("pull:bot", "bot work", false)
	v := e.view("nobody", "lead")
	if len(v.Sessions) != 2 || !v.Sessions[0].Unknown || v.Sessions[0].SessionID != "nobody" || v.Sessions[0].Handle != "" || v.Sessions[0].Tasks == nil ||
		v.Sessions[1].Unknown || v.Sessions[1].SessionID != "lead" {
		t.Fatalf("%+v", v.Sessions)
	}
	all := e.view()
	// A listing is in registration order (the roster's rowid); the
	// fixture registers its sessions in a map's order, so the test reads
	// which came first.
	var first string
	if err := e.rawScan(`SELECT native_key FROM agents WHERE native_key IN ('lead','bot') ORDER BY rowid LIMIT 1`, nil, &first); err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionEntry{}
	for _, s := range all.Sessions {
		if _, dup := byID[s.SessionID]; dup {
			t.Fatalf("two entries of %s", s.SessionID)
		}
		byID[s.SessionID] = s
	}
	if len(all.Sessions) != 2 || all.Sessions[0].SessionID != first || len(byID["lead"].Notices) != 1 || len(byID["bot"].Tasks) != 1 || byID["bot"].Tasks[0].TaskID != bot.ID ||
		len(all.NotCovered) != 1 || all.NotCovered[0] != NotCoveredRemoteTasks || all.RosterCut || all.Omitted != 0 {
		t.Fatalf("%+v", all)
	}
	// A session with nothing to show: left out of a listing, shown when asked.
	e.raw(`DELETE FROM tasks WHERE id=?`, bot.ID)
	if all := e.view(); len(all.Sessions) != 1 || all.Sessions[0].SessionID != "lead" {
		t.Fatalf("%+v", all.Sessions)
	}
	if v := e.view("bot"); len(v.Sessions) != 1 || v.Sessions[0].Unknown || len(v.Sessions[0].Tasks) != 0 || len(v.Sessions[0].Notices) != 0 {
		t.Fatalf("%+v", v.Sessions)
	}
}

// Many older open tasks of another role.
func TestSessionViewTasksInTheirScope(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	other := e.open("pull:lead", "other's", false)
	e.raw(`WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i<600)
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'task_crowd'||i,context_id,'pull:lead','crowd'||i,request_digest,profile,cwd,brief,'submitted',created_at,updated_at FROM x, tasks WHERE id=?`, other.ID)
	bot := e.open("pull:bot", "bot work", false)
	s := e.view("bot").Sessions[0]
	if len(s.Tasks) != 1 || s.Tasks[0].TaskID != bot.ID || s.TasksOmitted != 0 {
		t.Fatalf("%+v", s)
	}
	lead := e.view("lead")
	if l := lead.Sessions[0]; len(l.Tasks) != sessionTasks || l.TasksOmitted != 601-sessionTasks || !lead.TasksCut {
		t.Fatalf("%d %d %v", len(l.Tasks), l.TasksOmitted, lead.TasksCut)
	}
}

// A session whose only handed notice went with its table.
func TestSessionViewKeepsDeletedEvidence(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	e.reported("first", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
	if err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	// What deleting a table leaves, and no open task.
	e.raw(`DELETE FROM digest_notices WHERE digest_id=?`, p.Digest)
	e.raw(`UPDATE digests SET removed=1 WHERE id=?`, p.Digest)
	all := e.view()
	if len(all.Sessions) != 1 || all.Sessions[0].SessionID != "lead" || all.Sessions[0].NoticesDeleted != 1 || len(all.Sessions[0].Notices) != 0 {
		t.Fatalf("%+v", all.Sessions)
	}
}

// A notice whose task is gone and one whose read fails.
func TestSessionViewItemEvidence(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	gone := e.reported("gone", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	sent, err := e.svc.Send(context.Background(), Agent, SendRequest{Originator: "pull:bot", To: e.h["lead"], Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	kept := e.reported("kept", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	d := e.push()
	if err := e.store.DigestSent(context.Background(), d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	e.raw(`DELETE FROM tasks WHERE id=?`, gone.ID)
	e.raw(`UPDATE peer_messages SET hop='not a number' WHERE id=?`, sent.MessageID)
	n := e.view("lead").Sessions[0].Notices
	if len(n) != 3 || n[0].Evidence != EvidenceVisible || n[0].Notice.TaskID != kept.ID ||
		n[1].Evidence != EvidenceUnreadable || n[1].Notice.ID != d.Notices[1].ID ||
		n[2].Evidence != EvidenceGone || n[2].Notice.TaskID != gone.ID || n[2].Task != nil {
		t.Fatalf("%+v", n)
	}
}

func TestSessionViewBounds(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	for i := range sessionNotices + 3 {
		e.reported(strings.Repeat("t", i+1), task.ObservedReport{Outcome: "succeeded", Summary: "done"})
		d := e.push()
		if err := e.store.DigestSent(context.Background(), d.ID, d.Sequence); err != nil {
			t.Fatal(err)
		}
	}
	s := e.view("lead").Sessions[0]
	if len(s.Notices) != sessionNotices || s.NoticesOmitted != 3 || s.NoticesOmittedAtLeast || s.Notices[0].Task.Title != strings.Repeat("t", sessionNotices+3) {
		t.Fatalf("%d %d %+v", len(s.Notices), s.NoticesOmitted, s.Notices[0])
	}
	v := e.view("lead")
	long := strings.Repeat("é", digestTextRunes)
	for i := range v.Sessions[0].Notices {
		v.Sessions[0].Notices[i].Notice.Summary = long
		v.Sessions[0].Notices[i].Notice.Detail = long
	}
	for range 40 {
		v.Sessions = append(v.Sessions, v.Sessions[0])
	}
	if mustSize(t, v) <= SessionViewBytes {
		t.Fatal("the fixture does not exceed the bound")
	}
	if err := fitSessions(&v, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if mustSize(t, v) > SessionViewBytes || v.Omitted != 0 {
		t.Fatalf("%d %d", mustSize(t, v), v.Omitted)
	}
	cut := 0
	for _, s := range v.Sessions {
		cut += s.NoticesOmitted - 3
		if len(s.Notices) > 0 && s.Notices[0].Task.Title != strings.Repeat("t", sessionNotices+3) {
			t.Fatal("the newest notice was left out")
		}
	}
	if cut == 0 {
		t.Fatal("nothing counted")
	}
}

func TestSessionViewArguments(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	if _, err := e.svc.SessionView(ctx, Agent, SessionViewRequest{}); !isCode(err, PermissionDenied) {
		t.Fatal(err)
	}
	if _, err := e.svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: []string{""}}); !isCode(err, InvalidArgument) {
		t.Fatal(err)
	}
	if _, err := e.svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: make([]string, SessionViewIDs+1)}); !isCode(err, InvalidArgument) {
		t.Fatal(err)
	}
	past, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if _, err := e.svc.SessionView(past, Owner, SessionViewRequest{Sessions: []string{"lead"}}); !isCode(err, Unavailable) || !strings.Contains(err.Error(), "ask for fewer sessions") {
		t.Fatal(err)
	}
}

// The parent context has no deadline; the clock is the service's, moved at the
// fitting step: no sleep.
func TestSessionViewBudgetCoversTheFitting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		advance time.Duration
		spent   bool
	}{{SessionViewBudget + time.Second, true}, {SessionViewBudget - time.Second, false}} {
		e := digestSetup(t)
		now := time.Now()
		var mu sync.Mutex
		e.svc.budgetNow = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}
		e.svc.beforeFit = func() {
			mu.Lock()
			defer mu.Unlock()
			now = now.Add(c.advance)
		}
		_, err := e.svc.SessionView(context.Background(), Owner, SessionViewRequest{Sessions: []string{"lead"}})
		if c.spent != (err != nil) || (c.spent && (!isCode(err, Unavailable) || !strings.Contains(err.Error(), "ask for fewer sessions"))) {
			t.Fatalf("advance %s: %v", c.advance, err)
		}
	}
}

func TestSessionViewAfterNoticesRead(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	digests := func() int {
		t.Helper()
		var n int
		if err := e.rawScan(`SELECT count(*) FROM digests`, nil, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	first := e.reported("first", task.ObservedReport{Outcome: "succeeded", Summary: "first done"})
	second := e.reported("second", task.ObservedReport{Outcome: "succeeded", Summary: "second done"})
	read, err := e.svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"})
	if err != nil || len(read.Notices) != 2 {
		t.Fatal(read, err)
	}
	n := e.view("lead").Sessions[0].Notices
	if len(n) != 2 || n[0].Handoff != HandoffHanded || n[0].Phase != task.DigestHanded || n[0].HandedAt == "" ||
		n[0].Notice.TaskID != second.ID || n[1].Notice.TaskID != first.ID || n[0].DigestID != n[1].DigestID || n[0].Evidence != EvidenceVisible {
		t.Fatalf("%+v", n)
	}
	before := digests()
	if again, err := e.svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"}); err != nil || len(again.Notices) != 2 {
		t.Fatal(again, err)
	}
	if digests() != before {
		t.Fatal("an exact repeat wrote a second record")
	}
	e.reported("third", task.ObservedReport{Outcome: "succeeded", Summary: "third done"})
	if _, err := e.svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead", Ack: []string{"ntc_unknown"}}); err == nil {
		t.Fatal("an unknown ack id was taken")
	}
	if digests() != before {
		t.Fatal("a failed read recorded a handoff")
	}
}

func TestSessionViewReadsOnlyWhatItShows(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	e.reported("first", task.ObservedReport{Outcome: "succeeded", Summary: "first done"})
	e.reported("review", review(3))
	e.reported("plain", task.ObservedReport{Outcome: "failed", Summary: "did not finish", Branch: "cuejack/y"})
	working := e.open("pull:lead", "build the view", false)
	waiting := e.open("pull:lead", "wait for me", true)
	if _, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0); err != nil {
		t.Fatal(err)
	}
	s := e.view("lead").Sessions[0]
	if len(s.Notices) < 3 || len(s.Tasks) != 2 {
		t.Fatalf("%+v", s)
	}
	n, err := e.store.RoleNoticesOf(ctx, "pull:lead", sessionNotices)
	if err != nil || len(n.Items) != len(s.Notices) {
		t.Fatal(n, err)
	}
	full := map[string]taskRead{}
	reports := 0
	for _, it := range n.Items {
		id, a := it.Entry.Notice.LocalTaskID, it.Entry.Notice.AttemptID
		x, ok := full[id]
		if !ok {
			x.settings = map[string]attemptSettingsRead{}
			if x.task, x.err = e.store.Get(ctx, id); x.err == nil {
				x.reports, x.err = e.store.AttemptResults(ctx, id)
			}
		}
		var st attemptSettingsRead
		st.turn, st.err = e.store.AttemptSettings(ctx, a)
		x.settings[a] = st
		full[id] = x
	}
	for i, it := range n.Items {
		want := digestItem(it.Entry, full)
		if got := s.Notices[i].DigestItem; string(mustJSON(t, got)) != string(mustJSON(t, want)) {
			t.Errorf("notice %d:\n got %s\nwant %s", i, mustJSON(t, got), mustJSON(t, want))
		}
		if want.Task != nil && want.Task.Report != nil {
			reports++
		}
	}
	if reports < 3 {
		t.Fatalf("only %d items carry a report: the test shows no report", reports)
	}
	for i, tk := range []Task{working, waiting} {
		d, err := e.svc.Task(ctx, Owner, tk.ID, TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		v, got := d.Task, s.Tasks[i]
		if p := v.LatestPlan.Summary(); p != nil && got.Step != p.Current {
			t.Errorf("open task %d step %q, view %q", i, got.Step, p.Current)
		}
		if got.TaskID != v.ID || got.Title != shownTitle(v) || got.Executor != v.Executor || got.State != v.State || got.Reason != v.Reason ||
			got.Waiting != v.Waiting || got.AskedAt != v.AskedAt || got.CreatedAt != v.CreatedAt || got.Settings == nil || got.Settings.Provider != v.Provider {
			t.Errorf("open task %d:\n got %+v\nview %+v", i, got, v)
		}
	}
}

// Each open task says whom it waits for, as its page does (TaskWait.For): an
// approval that only the caller's liveness decides is unknown. The reason stays
// the state's; waitFor names the request it waits by, which can be another.
func TestSessionViewTaskWaits(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	approval := task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "a", Options: []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}}
	form := task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "f", Mode: "form", Message: "Which?", Request: []byte(`{"requestedSchema":{"type":"object","properties":{"a":{"type":"string"}}}}`)}}
	link := task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "l", Mode: "url", Message: "Visit", URL: "https://example.invalid/"}}
	type want struct{ reason, waitFor, wait, held string } // held: the wait while delivery is held
	cases := []struct {
		name     string
		escalate bool
		obs      []task.Observation
		want     want
	}{
		{"none", false, nil, want{}},
		{"approval", false, []task.Observation{approval}, want{task.ReasonApproval, task.ReasonApproval, WaitUnknown, WaitOwner}},
		{"approval escalated", true, []task.Observation{approval}, want{task.ReasonApproval, task.ReasonApproval, WaitOwner, WaitOwner}},
		{"form", false, []task.Observation{form}, want{task.ReasonQuestion, task.ReasonQuestion, WaitCaller, WaitCaller}},
		{"form escalated", true, []task.Observation{form}, want{task.ReasonQuestion, task.ReasonQuestion, WaitOwner, WaitOwner}},
		{"link", false, []task.Observation{link}, want{task.ReasonQuestion, task.ReasonQuestion, WaitOwner, WaitOwner}},
		{"uncertain", false, []task.Observation{{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain}}, want{task.ReasonOwnerResolution, task.ReasonOwnerResolution, WaitOwner, WaitOwner}},
		{"approval and link", false, []task.Observation{approval, link}, want{task.ReasonApproval, task.ReasonQuestion, WaitOwner, WaitOwner}},
	}
	ids := map[string]string{}
	for _, c := range cases {
		tk := e.delegateWith(c.name, "", "")
		ids[c.name] = tk.ID
		started(t, e.store, tk).add(c.obs...)
		if !c.escalate {
			continue
		}
		open, err := e.store.MemberRequestsOf(ctx, []string{tk.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range open.Approvals {
			_, err = e.svc.Decide(ctx, Agent, a.ID, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"})
		}
		for _, q := range open.Questions {
			_, err = e.svc.Answer(ctx, Agent, q.ID, AnswerRequest{Originator: "pull:lead", Escalate: true, Reason: "the owner decides"})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(held bool) {
		t.Helper()
		v := e.view("lead")
		for _, c := range cases {
			got, wait, waitFor := taskOf(t, v, ids[c.name]), c.want.wait, c.want.waitFor
			if held {
				wait = c.want.held
				if c.name == "approval and link" {
					waitFor = task.ReasonApproval // both are the owner's now: the older
				}
			}
			d, err := e.svc.Task(ctx, Owner, got.TaskID, TaskQuery{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Reason != c.want.reason || got.Wait != wait || got.WaitFor != waitFor || d.Page.Waits[got.TaskID].For != wait || d.Page.Waits[got.TaskID].Reason != waitFor {
				t.Errorf("%s (held %t): reason %q, wait %q for %q, page %+v; want %+v", c.name, held, got.Reason, got.Wait, got.WaitFor, d.Page.Waits[got.TaskID], c.want)
			}
			if has := strings.Contains(string(mustJSON(t, got)), `"wait":`); has != (wait != "") || strings.Contains(string(mustJSON(t, got)), `"waitFor":`) != has {
				t.Errorf("%s: %s", c.name, mustJSON(t, got))
			}
		}
	}
	check(false)
	settings, err := e.svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, Originators: map[string]bool{"pull": false}}); err != nil {
		t.Fatal(err)
	}
	check(true)
}

// A handed notice says how its request stands now, as the digest read of the
// digest that carried it: open, then answered. A request that is not there is
// unknown.
func TestSessionViewNoticeRequests(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	options := []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)
	for _, title := range []string{"approval", "broken"} {
		e.waiting(title, task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: title, Options: options}})
	}
	e.waiting("form", task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "f", Mode: "form", Message: "Which?"}})
	e.waiting("uncertain", task.Observation{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain})
	e.reported("result", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	d := e.push()
	if err := e.store.DigestSent(ctx, d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	check := func(want map[string]DigestRequest) map[string]Notice {
		t.Helper()
		read := map[string]string{}
		for _, it := range e.read(d.ID).Items {
			read[it.Notice.ID] = string(mustJSON(t, it))
		}
		got, notices := map[string]DigestRequest{}, map[string]Notice{}
		for _, n := range e.view("lead").Sessions[0].Notices {
			if x := string(mustJSON(t, n.DigestItem)); x != read[n.Notice.ID] {
				t.Errorf("session view %s\ndigest read %s", x, read[n.Notice.ID])
			}
			notices[n.Task.Title] = n.Notice
			if n.Request != nil {
				got[n.Task.Title] = *n.Request
			}
		}
		if len(notices) != 5 || !maps.Equal(got, want) {
			t.Fatalf("%d notices, %+v, want %+v", len(notices), got, want)
		}
		return notices
	}
	n := check(map[string]DigestRequest{"approval": {Wait: WaitUnknown}, "broken": {Wait: WaitUnknown}, "form": {Wait: WaitCaller}, "uncertain": {Wait: WaitOwner}})
	if _, err := e.svc.Decide(ctx, Owner, n["approval"].ApprovalID, DecideRequest{Option: "yes", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Decide(ctx, Owner, n["broken"].ApprovalID, DecideRequest{Option: "yes", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Answer(ctx, Agent, n["form"].QuestionID, AnswerRequest{Originator: "pull:lead", Decline: true, Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	e.raw(`DELETE FROM approvals WHERE id=?`, n["broken"].ApprovalID)
	check(map[string]DigestRequest{"approval": {Choice: RequestAllowedOnce, By: "owner"}, "broken": {Wait: WaitUnknown}, "form": {Choice: RequestDeclined, By: "agent"}, "uncertain": {Wait: WaitOwner}})
}

// Work whose end is not known waits for the owner also after a late report: its
// notice says so in the session view and the digest read, as the status, until
// the resolution is confirmed.
func TestSessionViewUncertainNoticeAfterALateReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := digestSetup(t)
	tk := e.delegateWith("uncertain", "", "")
	ses := started(t, e.store, tk)
	ses.add(task.Observation{Kind: task.ObsRecovery, Verdict: task.PhaseUncertain})
	d := e.push()
	if err := e.store.DigestSent(ctx, d.ID, d.Sequence); err != nil {
		t.Fatal(err)
	}
	check := func(stage string, open int, want DigestRequest) {
		t.Helper()
		v := e.view("lead").Sessions[0]
		st, err := e.svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Tasks) != open || st.TaskWaits()[tk.ID].For != want.Wait {
			t.Fatalf("%s: %d tasks, status %+v", stage, len(v.Tasks), st.TaskWaits()[tk.ID])
		}
		if n, r := v.Notices[0].Request, e.read(d.ID).Items[0].Request; n == nil || r == nil || *n != want || *r != want {
			t.Errorf("%s: session %+v, digest %+v, want %+v", stage, n, r, want)
		}
	}
	check("before the report", 1, DigestRequest{Wait: WaitOwner})
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "late", Late: true}})
	check("after the report", 0, DigestRequest{Wait: WaitOwner})
	detail, err := e.svc.Task(ctx, Owner, tk.ID, TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Resolve(ctx, tk.ID, detail.Generation, "no process left", false); err != nil {
		t.Fatal(err)
	}
	check("resolved, not confirmed", 0, DigestRequest{Wait: WaitOwner})
	ses.add(task.Observation{Kind: task.ObsResolved, Basis: "verified"})
	check("confirmed", 0, DigestRequest{End: EndResolved})
}

// A read of the requests that reached its limit may lack the owner's: no wait of
// it is the caller's. A member asks the caller and the owner while the others'
// approvals and an ordinary task's fill the read.
func TestSessionViewWaitsOfACutRead(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	in := swarmRequest(t, "s1")
	in.Originator = "pull:lead"
	in.Members.Members[1].Count = Of(3)
	p := recordSwarm(t, e.store, in, nil)
	first := p.Swarm.Members[0]
	started(t, e.store, Task{ID: first.TaskID, ContextID: first.ContextID}).add(
		task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "f", Mode: "form", Message: "Which?"}},
		task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "l", Mode: "url", Message: "Visit", URL: "https://example.invalid/"}})
	form := e.delegateWith("form", "", "")
	fill := started(t, e.store, e.delegateWith("ordinary", "", ""))
	started(t, e.store, form).add(task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "f", Mode: "form", Message: "Which?"}})
	n := 0
	approvals := func(to int) {
		var obs []task.Observation
		for ; n < to; n++ {
			obs = append(obs, asked(fmt.Sprint(n)))
		}
		fill.add(obs...)
	}
	for _, c := range []struct {
		approvals    int
		member, form string // the waits of the member and of the task that asks only the caller
	}{
		{task.MaxMemberRequests - 4, WaitOwner, WaitCaller}, // one below the limit
		{task.MaxMemberRequests - 2, WaitOwner, WaitUnknown},
		{task.MaxMemberRequests - 1, WaitUnknown, WaitUnknown}, // the link is cut
		{task.MaxMemberRequests, WaitUnknown, WaitUnknown},
	} {
		approvals(c.approvals)
		v := e.view("lead")
		if m, f := taskOf(t, v, p.ID).Swarm.Members[0].Wait, taskOf(t, v, form.ID).Wait; m != c.member || f != c.form {
			t.Errorf("%d approvals: member %q, form %q; want %q, %q", c.approvals, m, f, c.member, c.form)
		}
	}
}

// A retired session's entry names the session that serves its role now:
// after A -> B -> C, A's successor is B and B's is C, and both are served
// by C, whose handle and name (the role's) the entries show.
func TestSessionViewServedByTheChainEnd(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, newLinkFake())
	ctx := context.Background()
	handles := map[string]string{}
	for _, id := range []string{"a", "b", "c"} {
		if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
			t.Fatal(err)
		}
		agents, err := store.AgentsOf(ctx, "conv:"+id)
		if err != nil || len(agents) != 1 {
			t.Fatal(agents, err)
		}
		handles[id] = agents[0].Handle
	}
	if err := store.SetAgentName(ctx, handles["a"], "planner", "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "a", To: handles["b"], Key: "k1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Handoff(ctx, Owner, HandoffRequest{From: "b", To: handles["c"], Key: "k2"}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.SessionView(ctx, Owner, SessionViewRequest{Sessions: []string{"a", "b", "c"}})
	if err != nil || len(view.Sessions) != 3 {
		t.Fatal(view, err)
	}
	for i, want := range []struct{ binding, successor, servedBy string }{
		{task.SessionRetired, "b", "c"}, {task.SessionRetired, "c", "c"}, {task.SessionBound, "", ""},
	} {
		e := view.Sessions[i]
		if e.Binding != want.binding || e.Successor != want.successor || e.ServedBy != want.servedBy || e.Handle != handles["a"] || e.Name != "planner" {
			t.Errorf("%d: %+v", i, e)
		}
	}
}
