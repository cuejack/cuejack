package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ledgerdb"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// digestEnv is a pull originator "lead" with a peer "review-bot" and the
// ledger's path.
type digestEnv struct {
	t     *testing.T
	svc   *Service
	store *task.Store
	path  string
	h     map[string]string
}

func digestSetup(t *testing.T) *digestEnv {
	t.Helper()
	p := fixtureProfile
	p.Provider, p.Path = "claude", "/bin/sh"
	return digestSetupWith(t, p)
}

// digestSetupWith is digestSetup with the executor profile p.
func digestSetupWith(t *testing.T, p host.Profile) *digestEnv {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	names := &sync.Map{}
	reg, err := newRegistry(pullFake{names: names})
	if err != nil {
		t.Fatal(err)
	}
	svc := New(s, host.ProfilesConfig(reg, []host.Profile{p}), reg)
	svc.SetWorktreeRoot(t.TempDir())
	svc.SetWaits(Waits{Report: 0, LinkReport: 0})
	frozenBudget(svc)
	h := peers(t, svc, names, map[string]string{"lead": "lead", "bot": "review-bot"})
	return &digestEnv{t: t, svc: svc, store: s, path: path, h: h}
}

// reported delegates a task from lead and imports its report and turn end.
func (e *digestEnv) reported(title string, r task.ObservedReport) Task {
	e.t.Helper()
	tk, err := e.svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "pull:lead", Key: title, Profile: "fake", Brief: "fixture",
		Title: title, Cwd: e.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		e.t.Fatal(err)
	}
	ses := started(e.t, e.store, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &r}, task.Observation{Kind: task.ObsTurnEnd})
	return tk
}

// push begins one push digest of lead's pending notices.
func (e *digestEnv) push() task.Digest {
	e.t.Helper()
	d, err := e.store.BeginDigest(context.Background(), "pull:lead", "pull", task.DigestOptions{Fit: delivery.Tools(nil).Fit})
	if err != nil || d == nil {
		e.t.Fatal("digest", d, err)
	}
	return *d
}

func (e *digestEnv) read(id string) DigestView {
	e.t.Helper()
	v, err := e.svc.Digest(context.Background(), Owner, "", id)
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

// raw changes the ledger behind the store's back, with foreign keys off:
// a state the store's own writes never make, for the read's evidence.
func (e *digestEnv) raw(q string, args ...any) {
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
	conn, err := db.Conn(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys=OFF`); err != nil {
		e.t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func review(n int) task.ObservedReport {
	r := task.ObservedReport{Outcome: "succeeded", Summary: "Two findings block the merge.", Branch: "cuejack/x", Commits: []string{"aaa", "bbb", "ccc"},
		Outputs: outputs.Typed{Verdict: "NOGO", Head: "0123456789abcdef0123456789abcdef01234567"}}
	for i := range n {
		r.Outputs.Findings = append(r.Outputs.Findings, outputs.Finding{ID: fmt.Sprintf("F-%d", i+1), Severity: "P1", Location: "internal/x.go:12",
			Scenario: "a retry creates a second task\nsecond line", Evidence: "long evidence"})
	}
	return r
}

func TestDigestReadResult(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	tk := e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "Fixed the test.", Branch: "cuejack/fix-x", Commits: []string{"abc"}})
	d := e.push()
	v := e.read(d.ID)
	if v.DigestID != d.ID || v.Phase != task.DigestSending || v.Originator != "pull:lead" || v.OriginatorHandle != e.h["lead"] || v.CreatedAt == "" ||
		len(v.Items) != 1 || v.Omitted != 0 {
		t.Fatalf("%+v", v)
	}
	it := v.Items[0]
	if it.Evidence != EvidenceVisible || it.Notice.Kind != task.NoticeResult || it.Notice.TaskID != tk.ID || it.Notice.Outcome != "succeeded" ||
		it.Notice.Summary != "Fixed the test." || it.Task == nil || it.Task.Title != "fix-x" || it.Task.State != task.Completed ||
		it.Task.Profile != "fake" || it.Task.CreatedAt == "" || it.Task.Report == nil || it.Task.Report.Branch != "cuejack/fix-x" ||
		it.Task.Report.CommitCount != 1 || it.Task.Report.CreatedAt == "" || it.Cut != nil {
		t.Fatalf("%+v %+v", it, it.Task)
	}
}

// The digest names the session's entry registered last, also when that
// registration updated the older of two entries.
func TestDigestNamesTheCurrentHandle(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "Fixed."})
	d := e.push()
	for _, surface := range []string{"desktop", "cli"} {
		a, err := e.store.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "pull", Surface: surface, NativeKey: "lead"})
		if err != nil {
			t.Fatal(err)
		}
		if (a.Handle == e.h["lead"]) != (surface == "cli") {
			t.Fatalf("%s registered on %s", surface, a.Handle)
		}
		if got := e.read(d.ID).OriginatorHandle; got != a.Handle {
			t.Fatalf("after %s: handle = %s, want %s", surface, got, a.Handle)
		}
	}
}

func TestDigestReadReviewFindings(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	e.reported("review-x", review(2))
	v := e.read(e.push().ID)
	it := v.Items[0]
	if it.Notice.Verdict != "NOGO" || it.Notice.Head != "0123456789abcdef0123456789abcdef01234567" || it.Task.Report.CommitCount != 3 {
		t.Fatalf("%+v", it)
	}
	f := it.Task.Report.Findings
	if len(f) != 2 || f[0] != (DigestFinding{ID: "F-1", Severity: "P1", Location: "internal/x.go:12", Scenario: "a retry creates a second task …"}) ||
		it.Task.Report.FindingsOmitted != 0 {
		t.Fatalf("%+v", f)
	}
}

func TestDigestReadMessage(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	if _, err := e.svc.Send(context.Background(), Agent, SendRequest{Originator: "pull:bot", To: e.h["lead"], Text: "The branch is ready."}); err != nil {
		t.Fatal(err)
	}
	it := e.read(e.push().ID).Items[0]
	m := it.Notice.Message
	if it.Evidence != EvidenceVisible || it.Notice.Kind != task.NoticeMessage || m == nil || m.Metadata.From != e.h["bot"] ||
		m.Metadata.FromName != "review-bot" || len(m.Parts) != 1 || m.Parts[0].Text != "The branch is ready." || it.Task != nil {
		t.Fatalf("%+v %+v", it, m)
	}
}

// A message that its task's end dropped is a typed text, cut and marked as any
// other; the read that an agent makes has it in the detail alone.
func TestDigestReadDroppedMessage(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: "fix-x", Profile: "fake", Brief: "fixture",
		Title: "fix-x", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, e.store, tk)
	long := "Look at the log. " + strings.Repeat("é", digestTextRunes)
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Key: "m", Text: long}); err != nil {
		t.Fatal(err)
	}
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}, task.Observation{Kind: task.ObsTurnEnd})
	d := e.push()
	i := slices.IndexFunc(d.Notices, func(n task.Notice) bool { return n.Kind == task.NoticeDropped })
	if i < 0 {
		t.Fatalf("%+v", d.Notices)
	}
	it := e.read(d.ID).Items[i]
	if it.Notice.Text != string([]rune(long)[:digestTextRunes]) || fmt.Sprint(it.Cut) != "[text]" || it.Notice.Executor == "" {
		t.Fatalf("%q %v %q", it.Notice.Text, it.Cut, it.Notice.Executor)
	}
	// The conversation has it whole, without the task's title.
	c := e.svc.sessionEvents(ctx, "pull:lead").conversationNotice(task.DigestEntry{NoticeID: d.Notices[i].ID, Notice: &d.Notices[i]}, it)
	if c.Text != long || c.Title != "" || c.Name != it.Notice.Executor || c.Line != "Message to "+c.Name+" was not delivered" {
		t.Fatalf("%+v", c)
	}
	agent, err := e.svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"})
	if err != nil || len(agent.Notices) != len(d.Notices) || agent.Notices[i].Text != "" || !strings.Contains(agent.Notices[i].Detail, "Look at the log.") {
		t.Fatalf("%+v %v", agent.Notices, err)
	}
}

func TestDigestReadMixedChangesNothing(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	e.reported("fix-x", task.ObservedReport{Outcome: "failed", Summary: "Could not build."})
	if _, err := e.svc.Send(context.Background(), Agent, SendRequest{Originator: "pull:bot", To: e.h["lead"], Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	e.reported("review-x", review(1))
	d := e.push()
	v := e.read(d.ID)
	var kinds []string
	for i, it := range v.Items {
		if it.Notice.ID != d.Notices[i].ID {
			t.Fatal("order", i)
		}
		kinds = append(kinds, it.Notice.Kind)
	}
	if fmt.Sprint(kinds) != "[result message result]" || v.Items[0].Task.State != task.Failed {
		t.Fatal(kinds, v.Items[0].Task)
	}
	again := e.read(d.ID)
	b1, _ := json.Marshal(v)
	b2, _ := json.Marshal(again)
	if string(b1) != string(b2) || again.Phase != task.DigestSending {
		t.Fatal("a second read differs")
	}
	pending, err := e.svc.Notices(context.Background(), Agent, NoticesRequest{Originator: "pull:lead"})
	if err != nil || len(pending.Notices) != 3 {
		t.Fatal(pending, err)
	}
}

func TestDigestReadNotFound(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	if _, err := e.svc.Digest(context.Background(), Owner, "", "dgt_00000000000000000000000000000000"); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if _, err := e.svc.Digest(context.Background(), Owner, "", ""); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	// An agent names its originator.
	if _, err := e.svc.Digest(context.Background(), Agent, "", "dgt_x"); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
}

func TestDigestReadGoneTask(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	gone := e.reported("gone", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	e.reported("kept", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	d := e.push()
	e.raw(`DELETE FROM tasks WHERE id=?`, gone.ID)
	v := e.read(d.ID)
	if len(v.Items) != 2 || v.Items[0].Evidence != EvidenceGone || v.Items[0].Task != nil || v.Items[0].Notice.TaskID != gone.ID ||
		v.Items[1].Evidence != EvidenceVisible || v.Items[1].Task == nil {
		t.Fatalf("%+v", v.Items)
	}
}

func TestDigestReadCut(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	long := strings.Repeat("é", digestTextRunes+50)
	r := review(digestFindings + 3)
	r.Summary = long
	e.reported("long", r)
	it := e.read(e.push().ID).Items[0]
	if []rune(it.Notice.Summary)[digestTextRunes-1] != 'é' || len([]rune(it.Notice.Summary)) != digestTextRunes ||
		len(it.Task.Report.Findings) != digestFindings || it.Task.Report.FindingsOmitted != 3 || fmt.Sprint(it.Cut) != "[findings summary]" {
		t.Fatalf("%d %d %v", len([]rune(it.Notice.Summary)), it.Task.Report.FindingsOmitted, it.Cut)
	}
	// Many long messages: the oldest are left out.
	for i := range 60 {
		if _, err := e.svc.Send(context.Background(), Agent, SendRequest{Originator: "pull:bot", To: e.h["lead"], Text: fmt.Sprintf("%02d %s", i, long)}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := e.store.BeginDigest(context.Background(), "pull:lead", "pull", task.DigestOptions{})
	if err != nil || d == nil || len(d.Notices) != 60 {
		t.Fatal(d, err)
	}
	v := e.read(d.ID)
	size, err := answerSize(v)
	if err != nil || size > DigestViewBytes || v.Omitted == 0 || v.Omitted+len(v.Items) != 60 {
		t.Fatal(size, v.Omitted, len(v.Items), err)
	}
	last := v.Items[len(v.Items)-1]
	if !strings.HasPrefix(last.Notice.Message.Parts[0].Text, "59 ") || fmt.Sprint(last.Cut) != "[message]" ||
		v.Items[0].Notice.ID != d.Notices[v.Omitted].ID {
		t.Fatal(last.Cut, v.Items[0].Notice.ID)
	}
}

// An idle notice of attempt a, whose late report came after attempt b
// started.
func TestDigestReadNoticesOwnAttempt(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: "two", Profile: "fake", Brief: "fixture", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, e.store, tk)
	a := ses.att
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: a})
	first := e.push()
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	b := ses.att
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: a, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "late", Branch: "late/a", Late: true}})
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: b, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "now", Branch: "now/b", Commits: []string{"c1", "c2"}}},
		task.Observation{Kind: task.ObsTurnEnd})
	if cur, err := e.store.Get(ctx, tk.ID); err != nil || cur.AttemptID != b || a == b {
		t.Fatal(cur.AttemptID, err)
	}
	old := e.read(first.ID).Items
	if len(old) != 1 || old[0].Notice.AttemptID != a || old[0].Notice.Kind != task.NoticeIdle || old[0].Task == nil || old[0].Task.Report != nil ||
		old[0].Notice.Outcome != "" || old[0].Notice.Summary != "" {
		t.Fatalf("%+v", old)
	}
	var lateSeen, nowSeen bool
	for _, it := range e.read(e.push().ID).Items {
		switch it.Notice.AttemptID {
		case a:
			lateSeen = it.Notice.Kind == task.NoticeUpdate && it.Task.Report != nil && it.Task.Report.Branch == "late/a"
		case b:
			nowSeen = it.Task.Report != nil && it.Task.Report.Branch == "now/b" && it.Task.Report.CommitCount == 2
		}
	}
	if !lateSeen || !nowSeen {
		t.Fatalf("late report on its update %v, current report %v", lateSeen, nowSeen)
	}
}

func TestDigestReadFailedPayloadKeepsTheOthers(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	tk := e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	sent, err := e.svc.Send(context.Background(), Agent, SendRequest{Originator: "pull:bot", To: e.h["lead"], Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	d := e.push()
	e.raw(`UPDATE peer_messages SET hop='not a number' WHERE id=?`, sent.MessageID)
	v := e.read(d.ID)
	if len(v.Items) != 2 || v.Items[0].Evidence != EvidenceVisible || v.Items[0].Notice.TaskID != tk.ID || v.Items[0].Task == nil ||
		v.Items[1].Evidence != EvidenceUnreadable || v.Items[1].Notice.ID != d.Notices[1].ID || v.Items[1].Notice.Message != nil {
		t.Fatalf("%+v", v.Items)
	}
}

// A session's task from another machine's agent (its notice names that
// machine), and an imported notice whose task id equals a local task's.
func TestDigestReadTaskProvenance(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	// A session's peer task whose sender is another machine's agent: the
	// columns a machine's delegate writes (task.Delegate's From).
	peer, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:bot", To: e.h["lead"], Brief: "look at it"})
	if err != nil {
		t.Fatal(err)
	}
	e.raw(`UPDATE contexts SET remote_from='claude-cli-bbbbbb@b',remote_from_name='mini' WHERE id=?`, peer.ContextID)
	local := e.reported("local", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	e.raw(`INSERT INTO notices(id,originator,kind,fact,machine_id,created_at) VALUES('ntc_imported','pull:lead','result','imported:1',?,?)`,
		"mch_"+strings.Repeat("c", 32), task.Stamp(time.Now()))
	e.raw(`INSERT INTO imported_notices(machine_id,notice_id,pairing_id,epoch,sequence,kind,task_id,context_id,attempt_id,approval_id,question_id,outcome,local_notice_id,created_at,imported_at,digest)
VALUES(?1,'ntc_remote','pai_c',?2,1,'result',?3,'','att_remote','','','delivered','ntc_imported',?4,?4,?5)`,
		"mch_"+strings.Repeat("c", 32), strings.Repeat("e", 36), local.ID, task.Stamp(time.Now()), strings.Repeat("d", 64))
	v := e.read(e.push().ID)
	byKind := map[string]DigestItem{}
	for _, it := range v.Items {
		byKind[it.Notice.ID] = it
		if it.Notice.Kind == task.NoticeAssigned {
			byKind["assigned"] = it
		}
	}
	as, ok := byKind["assigned"]
	if !ok || as.Notice.Machine != "b" || as.Notice.TaskID != peer.ID || as.Task == nil || as.Task.State == "" || as.Evidence != EvidenceVisible {
		t.Fatalf("assigned: %+v", as)
	}
	imp, ok := byKind["ntc_imported"]
	if !ok || imp.Notice.TaskID != local.ID || imp.Task != nil || imp.Evidence != EvidenceVisible {
		t.Fatalf("imported: %+v", imp)
	}
}

// One item too large alone: a branch of 70 KiB.
func TestDigestReadOneLargeItemFits(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	r := review(digestFindings)
	r.Branch = strings.Repeat("b", 70<<10)
	tk := e.reported("big", r)
	v := e.read(e.push().ID)
	n, err := answerSize(v)
	it := v.Items[0]
	if err != nil || n > DigestViewBytes || len(v.Items) != 1 || it.Notice.TaskID != tk.ID || it.Notice.Verdict != "NOGO" || it.Notice.Outcome != "succeeded" ||
		len(it.Task.Report.Branch) != digestTextRunes || !slices.Contains(it.Cut, "branch") {
		t.Fatalf("%d %+v %v", n, it.Cut, err)
	}
	// Strings that escape to six bytes each, in every member: findings go
	// first, then each string is cut tighter; the identity stays whole.
	huge := strings.Repeat("\x01", 3000)
	item := DigestItem{Evidence: EvidenceVisible, Notice: Notice{ID: "ntc_1", Kind: "result", TaskID: "task_1", Outcome: "failed", Verdict: "NOGO",
		Summary: huge, Detail: huge, Text: huge, HeadUnverified: huge, Options: huge, Form: huge, From: huge, ScheduleName: huge},
		Task: &DigestTask{Title: huge, State: huge, Report: &DigestReport{Branch: huge}}}
	for range 20 {
		item.Task.Report.Findings = append(item.Task.Report.Findings, DigestFinding{ID: huge, Severity: huge, Location: huge, Scenario: huge})
	}
	cutItem(&item, digestTextRunes)
	one := DigestView{DigestID: "dgt_1", Items: []DigestItem{item}}
	if err := fitDigest(&one); err != nil {
		t.Fatal(err)
	}
	got := one.Items[0]
	if n, err := answerSize(one); err != nil || n > DigestViewBytes || got.Notice.ID != "ntc_1" || got.Notice.TaskID != "task_1" || got.Notice.Verdict != "NOGO" ||
		got.Task.Report.Findings != nil || got.Task.Report.FindingsOmitted != 20 || !slices.Contains(got.Cut, CutFindings) || !slices.Contains(got.Cut, "title") {
		t.Fatalf("%d %+v %v", n, got.Cut, err)
	}
}

// A Claude Code session gets its digests from the pull poll, as the Mod
// does: poll, the acknowledgement with the turn, the poll after the turn
// and the waiter's release at the session's end. The id in the pushed
// text's footer is the only id the external tool has.
func TestDigestReadAfterPullPoll(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	tk := e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done", Branch: "cuejack/fix-x"})
	w := WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}
	p, err := e.svc.Poll(ctx, Agent, w, 0)
	if err != nil || len(p.Notices) != 1 || p.Text == "" {
		t.Fatal(p, err)
	}
	id := delivery.DigestIn(p.Text)
	if id == "" || id != p.Digest {
		t.Fatalf("footer %q, digest %q", id, p.Digest)
	}
	running := true
	if _, err := e.svc.Ack(ctx, Agent, AckRequest{Originator: "pull:lead", Refs: []NoticeRef{{ID: p.Notices[0].ID, RouteVersion: p.Notices[0].RouteVersion,
		TurnID: "turn-1", TurnRunning: &running}}}); err != nil {
		t.Fatal(err)
	}
	if after, err := e.svc.Poll(ctx, Agent, w, 0); err != nil || len(after.Notices) != 0 {
		t.Fatal(after, err)
	}
	if _, err := e.svc.ReleaseWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	v, err := e.svc.Digest(ctx, Owner, "", id)
	if err != nil || v.DigestID != id || v.Phase != "handed" || len(v.Items) != 1 || v.Items[0].Notice.TaskID != tk.ID ||
		v.Items[0].Task == nil || v.Items[0].Task.Report.Branch != "cuejack/fix-x" {
		t.Fatalf("%+v %v", v, err)
	}
}

// A push of the same id takes over a digest the session got from its
// poll and is released as never sent.
func TestDigestReadAfterPushOfTheSameIDReleased(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	tk := e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	w := WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}
	p, err := e.svc.Poll(ctx, Agent, w, 0)
	if err != nil || len(p.Notices) != 1 {
		t.Fatal(p, err)
	}
	id := delivery.DigestIn(p.Text)
	if d := e.push(); d.ID != id {
		t.Fatal("the push is another delivery", d.ID, id)
	}
	if _, err := e.store.OwnerReleaseDigest(ctx, id, "never shown"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Ack(ctx, Agent, AckRequest{Originator: "pull:lead", IDs: []string{p.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ReleaseWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	v := e.read(id)
	if v.Phase != task.DigestHanded || v.HandedAt == "" || len(v.Items) != 1 || v.Items[0].Notice.TaskID != tk.ID || v.Items[0].Task == nil {
		t.Fatalf("%+v", v)
	}
}

func TestDigestReadCountsDeletedTableItems(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	key := strings.Repeat("a", 64)
	tb, err := e.store.CreateTable(ctx, task.Table{Name: "t", HostKey: key, HostName: "Robin", SelfName: "Robin"})
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.Now() }
	if err := e.store.SeatAgent(ctx, tb.ID, e.h["lead"], clock); err != nil {
		t.Fatal(err)
	}
	e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	if _, _, err := e.store.ReceiveTableMessage(ctx, task.TableInbound{Table: tb.ID, Sender: "table:x:" + key + ":claude-cli-aaaaaa", WireID: "msg_" + strings.Repeat("1", 32),
		Thread: "thr_" + strings.Repeat("1", 32), Recipient: e.h["lead"], Body: "hi", Delivery: task.DeliveryQueue,
		Party: task.TableParty{Handle: "claude-cli-aaaaaa#00000000", Name: "a", Person: "Alice"}}, clock); err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
	if err != nil || len(p.Notices) != 2 {
		t.Fatal(p, err)
	}
	if err := e.store.DeleteTable(ctx, tb.ID); err != nil {
		t.Fatal(err)
	}
	v := e.read(p.Digest)
	if v.ItemsDeleted != 1 || v.Omitted != 0 || len(v.Items) != 1 || v.Items[0].Notice.Kind != task.NoticeResult {
		t.Fatalf("%+v", v)
	}
}

// The routes served here: a hook handoff, a poll's queue digest and a
// steer handed alone by the poll.
func TestServedRoutesFooterIsRecorded(t *testing.T) {
	t.Parallel()
	backed := func(t *testing.T, e *digestEnv, route, id, text string) {
		t.Helper()
		if got := delivery.DigestIn(text); got == "" || got != id {
			t.Fatalf("%s: footer %q, answer %q:\n%s", route, got, id, text)
		}
		if v, err := e.svc.Digest(context.Background(), Owner, "", id); err != nil || len(v.Items) == 0 {
			t.Fatalf("%s: the read by the footer id: %+v %v", route, v, err)
		}
	}
	ctx := context.Background()
	t.Run("hook", func(t *testing.T) {
		t.Parallel()
		e := digestSetup(t)
		e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
		out, err := e.svc.Hook(ctx, Agent, HookRequest{Originator: "pull:lead", Event: harness.HookPromptSubmit, TurnID: "t1"})
		if err != nil {
			t.Fatal(err)
		}
		backed(t, e, "hook", out.Digest, out.Text)
	})
	t.Run("queue poll", func(t *testing.T) {
		t.Parallel()
		e := digestSetup(t)
		e.reported("fix-x", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
		p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
		if err != nil || p.Control != nil {
			t.Fatal(p, err)
		}
		backed(t, e, "queue poll", p.Digest, p.Text)
	})
	t.Run("control poll", func(t *testing.T) {
		t.Parallel()
		e := digestSetup(t)
		if _, _, err := e.store.Send(ctx, task.SendIn{Sender: e.h["bot"], To: e.h["lead"], Recipient: e.h["lead"], Key: "s", Body: "steer body",
			Delivery: task.DeliverySteer, Mode: task.DeliverySteer, TurnID: "t1"}); err != nil {
			t.Fatal(err)
		}
		p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
		if err != nil || p.Control == nil {
			t.Fatal(p, err)
		}
		backed(t, e, "control poll", p.Digest, p.Text)
	})
}

// frozenBudget gives svc a budget clock that does not move: the budget of
// a read ends only where a test moves the clock, so a test
// whose subject is not the budget does not depend on how long a loaded
// machine or the race detector takes.
func frozenBudget(svc *Service) {
	at := time.Now()
	svc.budgetNow = func() time.Time { return at }
}

// An idle item's task is canceled, and then the attempt reports.
func TestCanceledTaskLateReportKeepsTheIdleItemAndOffersNoAccept(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	const who = "pull:lead"
	tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r", Profile: "fake", Brief: "Review", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, e.store, tk)
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	id := e.push().ID
	if out, err := e.store.Cancel(ctx, task.CancelRequest{Originator: who, TaskID: tk.ID, Reason: "stop"}); err != nil || out.State != task.Canceled {
		t.Fatal(out, err)
	}
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "late result", Branch: "late/b", Late: true}})
	after := e.read(id).Items
	if len(after) != 1 {
		t.Fatal(after)
	}
	if n := after[0]; n.Notice.Kind != task.NoticeIdle || n.Notice.Outcome != "" || n.Notice.Summary != "" || n.Task.Report != nil {
		t.Fatalf("the idle item carries the later report: %+v %+v", n.Notice, n.Task.Report)
	}
	d := e.push()
	if len(d.Notices) != 1 || d.Notices[0].Kind != task.NoticeUpdate || d.Notices[0].State != task.Canceled || d.Notices[0].Outcome != "succeeded" {
		t.Fatal(d.Notices)
	}
	if text := delivery.Tools(nil).Text(d); strings.Contains(text, "accept a good report") || !strings.Contains(text, "nothing to accept") {
		t.Fatalf("the update of a canceled task offers accept: %s", text)
	}
	if items := e.read(d.ID).Items; len(items) != 1 || items[0].Task.Report == nil || items[0].Task.Report.Branch != "late/b" {
		t.Fatalf("the update item lacks its report: %+v", items)
	}
}

// Attempt a ends idle, attempt b fails, then a reports late; and a
// report after an acknowledged idle notice.
func TestOnlyTheNoticeOfTheTasksReportOffersAccept(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	const who = "pull:lead"
	pulled := func(id string) Notice {
		t.Helper()
		got, err := e.svc.Notices(ctx, Agent, NoticesRequest{Originator: who})
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range got.Notices {
			if n.ID == id {
				return n
			}
		}
		t.Fatalf("notice %s not pulled: %+v", id, got.Notices)
		return Notice{}
	}
	offers := func(d task.Digest) bool { return strings.Contains(delivery.Tools(nil).Text(d), "accept a good report") }
	ack := func(id string) {
		t.Helper()
		if err := e.store.Ack(ctx, who, task.Refs([]string{id})); err != nil {
			t.Fatal(err)
		}
	}

	tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "r", Profile: "fake", Brief: "Review", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, e.store, tk)
	old := ses.att
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: old})
	ack(e.push().Notices[0].ID)
	if _, err := e.svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: who, Text: "Review again"}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	cur := ses.att
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: cur, Report: &task.ObservedReport{Outcome: "failed", Summary: "new attempt failed"}},
		task.Observation{Kind: task.ObsTurnEnd})
	d := e.push()
	if len(d.Notices) != 1 || d.Notices[0].AttemptID != cur || !d.Notices[0].CarriesReport || !offers(d) || !pulled(d.Notices[0].ID).CarriesReport {
		t.Fatalf("the notice of the task's report: %+v", d.Notices)
	}
	ack(d.Notices[0].ID)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: old, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "old attempt succeeded", Late: true}})
	d = e.push()
	if len(d.Notices) != 1 || d.Notices[0].Kind != task.NoticeUpdate || d.Notices[0].State != task.Failed || d.Notices[0].AttemptID != old ||
		d.Notices[0].CarriesReport || offers(d) || pulled(d.Notices[0].ID).CarriesReport {
		t.Fatalf("an older attempt's update offers accept of another report: %+v", d.Notices)
	}

	// A governing update: the report follows an acknowledged idle notice.
	gov, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Key: "g", Profile: "fake", Brief: "Fix", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ack(d.Notices[0].ID)
	gs := started(t, e.store, gov)
	gs.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: gs.att})
	ack(e.push().Notices[0].ID)
	gs.add(task.Observation{Kind: task.ObsReport, AttemptID: gs.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done", Late: true}})
	d = e.push()
	if len(d.Notices) != 1 || d.Notices[0].Kind != task.NoticeUpdate || d.Notices[0].State != task.Completed || !d.Notices[0].CarriesReport ||
		!offers(d) || !pulled(d.Notices[0].ID).CarriesReport {
		t.Fatalf("a governing update offers no accept: %+v", d.Notices)
	}
}

// waiting delegates a task from lead whose executor asks: an observation of
// an approval or a question.
func (e *digestEnv) waiting(title string, ask task.Observation) Task {
	e.t.Helper()
	tk, err := e.svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "pull:lead", Key: title, Profile: "fake", Brief: "fixture",
		Title: title, Cwd: e.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		e.t.Fatal(err)
	}
	started(e.t, e.store, tk).add(ask)
	return tk
}

// request is the request of the digest's only item, and the wait of its
// task on the caller's list.
func (e *digestEnv) request(id string) (DigestRequest, string) {
	e.t.Helper()
	v := e.read(id)
	if len(v.Items) != 1 || v.Items[0].Request == nil {
		e.t.Fatalf("%+v", v.Items)
	}
	page, err := e.svc.Tasks(context.Background(), Agent, TasksQuery{Originator: "pull:lead", All: true})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, t := range page.Tasks {
		if t.ID == v.Items[0].Notice.TaskID {
			return *v.Items[0].Request, t.Wait
		}
	}
	e.t.Fatal("the task is not on the list")
	return DigestRequest{}, ""
}

// An approval's request says whom it waits for by the needs selection
// (unknown while only the caller's liveness could say: the read observes
// no session), then how it was settled and by whom; the task list has the
// same wait.
func TestDigestReadApprovalRequest(t *testing.T) {
	t.Parallel()
	once := `[{"optionId":"allow","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`
	ask := func(options string) task.Observation {
		return task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "apr_1", Options: []byte(options)}}
	}
	want := func(e *digestEnv, id, when string, r DigestRequest, wait string) {
		t.Helper()
		if got, listed := e.request(id); got != r || listed != wait {
			t.Fatalf("%s: %+v, listed %q; want %+v, %q", when, got, listed, r, wait)
		}
	}
	ctx := context.Background()

	e := digestSetup(t)
	e.waiting("asks", ask(once))
	d := e.push()
	apr := e.read(d.ID).Items[0].Notice.ApprovalID
	want(e, d.ID, "asked", DigestRequest{Wait: WaitUnknown}, WaitUnknown)
	e.svc.SetClock(func() time.Time { return time.Now().Add(AgentWindow + time.Second) })
	want(e, d.ID, "the caller's window ended", DigestRequest{Wait: WaitOwner}, WaitOwner)
	e.svc.SetClock(time.Now)
	want(e, d.ID, "the read kept no window end", DigestRequest{Wait: WaitUnknown}, WaitUnknown)
	if _, err := e.svc.Decide(ctx, Agent, apr, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "yours"}); err != nil {
		t.Fatal(err)
	}
	want(e, d.ID, "escalated", DigestRequest{Wait: WaitOwner}, WaitOwner)
	if _, err := e.svc.Decide(ctx, Owner, apr, DecideRequest{Option: "allow", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	want(e, d.ID, "decided", DigestRequest{Choice: RequestAllowedOnce, By: "owner"}, "")

	e = digestSetup(t)
	e.waiting("rejected", ask(once))
	d = e.push()
	if _, err := e.svc.Decide(ctx, Agent, e.read(d.ID).Items[0].Notice.ApprovalID, DecideRequest{Originator: "pull:lead", Option: "no", Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	want(e, d.ID, "rejected", DigestRequest{Choice: RequestRejected, By: "agent"}, "")

	e = digestSetup(t)
	e.waiting("owner only", ask(`[{"optionId":"always","kind":"allow_always"}]`))
	d = e.push()
	want(e, d.ID, "no one-time choices", DigestRequest{Wait: WaitOwner}, WaitOwner)
	if _, err := e.svc.Decide(ctx, Owner, e.read(d.ID).Items[0].Notice.ApprovalID, DecideRequest{Option: "always", Reason: "ok"}); err != nil {
		t.Fatal(err)
	}
	want(e, d.ID, "always", DigestRequest{Choice: RequestAllowedAlways, By: "owner"}, "")
}

// A form question is the caller's to answer and a URL question the owner's;
// uncertain work waits for the owner until it is resolved.
func TestDigestReadQuestionAndUncertainRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := digestSetup(t)
	e.waiting("form", task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?"}})
	d := e.push()
	if r, wait := e.request(d.ID); r != (DigestRequest{Wait: WaitCaller}) || wait != WaitCaller {
		t.Fatalf("form: %+v, %q", r, wait)
	}
	if _, err := e.svc.Answer(ctx, Agent, e.read(d.ID).Items[0].Notice.QuestionID, AnswerRequest{Originator: "pull:lead", Decline: true, Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.request(d.ID); r != (DigestRequest{Choice: RequestDeclined, By: "agent"}) {
		t.Fatalf("declined: %+v", r)
	}

	e = digestSetup(t)
	e.waiting("url", task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "url", Message: "Sign in", URL: "https://example.com"}})
	d = e.push()
	if r, wait := e.request(d.ID); r != (DigestRequest{Wait: WaitOwner}) || wait != WaitOwner {
		t.Fatalf("url: %+v, %q", r, wait)
	}

	n := task.Notice{Kind: task.NoticeUncertain, LocalTaskID: "t", AttemptID: "a"}
	for _, c := range []struct {
		t    task.Task
		want DigestRequest
	}{
		{task.Task{State: task.InputRequired, EndUnknown: true, AttemptID: "a"}, DigestRequest{Wait: WaitOwner}},
		{task.Task{State: task.Completed, EndUnknown: true, AttemptID: "a"}, DigestRequest{Wait: WaitOwner}},
		{task.Task{AttemptID: "a"}, DigestRequest{Wait: WaitUnknown}},
		{task.Task{State: task.InputRequired, EndUnknown: true, AttemptID: "b"}, DigestRequest{End: EndResolved}},
		{task.Task{State: task.Working, AttemptID: "a"}, DigestRequest{End: EndResolved}},
	} {
		if r := e.svc.digestRequest(n, c.t, task.RequestRows{}, nil); r == nil || *r != c.want {
			t.Errorf("uncertain, task %+v: %+v, want %+v", c.t, r, c.want)
		}
	}
	if r := e.svc.digestRequest(task.Notice{Kind: task.NoticeApproval}, task.Task{}, task.RequestRows{}, nil); r != nil {
		t.Errorf("another machine's request: %+v", r)
	}
}

// An item names the harness that did the work and marks a swarm's
// finalizer; the swarm's own result is its finalizer's, and another
// machine's task names the harness its machine told.
func TestDigestReadHarnessAndFinalizer(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	done := task.ObservedReport{Outcome: "succeeded", Summary: "done"}
	parent, member, plain := e.reported("parent", done), e.reported("member", done), e.reported("plain", done)
	e.raw(`UPDATE contexts SET provider='codex' WHERE id=?`, member.ContextID)
	e.raw(`INSERT INTO swarm_members(parent_task,position,name,context_id,finalizer) VALUES(?,0,'lead',?,1)`, parent.ID, member.ContextID)
	e.raw(`INSERT INTO notices(id,originator,kind,fact,machine_id,created_at) VALUES('ntc_far','pull:lead','result','imported:1',?,?)`,
		"mch_"+strings.Repeat("c", 32), task.Stamp(time.Now()))
	e.raw(`INSERT INTO imported_notices(machine_id,notice_id,pairing_id,epoch,sequence,kind,task_id,context_id,attempt_id,approval_id,question_id,outcome,local_notice_id,created_at,imported_at,digest)
VALUES(?1,'ntc_remote','pai_c',?2,1,'result','tsk_far','','att_remote','','','delivered','ntc_far',?3,?3,?4)`,
		"mch_"+strings.Repeat("c", 32), strings.Repeat("e", 36), task.Stamp(time.Now()), strings.Repeat("d", 64))
	e.raw(`INSERT INTO remote_tasks(machine_id,task_id,context_id,forward_id,epoch,version,detail,confirmed_at) VALUES(?,'tsk_far','ctx_far','fwd',?,1,'{"provider":"antigravity"}',?)`,
		"mch_"+strings.Repeat("c", 32), strings.Repeat("e", 36), task.Stamp(time.Now()))
	got := map[string]string{}
	for _, it := range e.read(e.push().ID).Items {
		got[it.Notice.TaskID] = fmt.Sprint(it.Harness, " ", it.Finalizer)
	}
	want := map[string]string{parent.ID: "codex true", member.ID: "codex true", plain.ID: "claude false", "tsk_far": "antigravity false"}
	if !maps.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// The recorded answer, who made it when the ledger names an agent or the
// owner, and how the request ended: nothing about the delivery, which nobody
// knows, and no answer on a request that ended otherwise.
func TestDigestReadRequestEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	options := []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"},{"optionId":"odd","kind":"new_kind"},{"optionId":"cancelled","kind":"allow_once"}]`)
	// after is the request of a digest once ask was answered (answer, when
	// given) and end came.
	after := func(ask task.Observation, answer func(*digestEnv, Notice) error, end ...task.Observation) DigestItem {
		t.Helper()
		e := digestSetup(t)
		tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: "a", Profile: "fake", Brief: "fixture", Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		ses := started(t, e.store, tk)
		ses.add(ask)
		d := e.push()
		if answer != nil {
			if err := answer(e, e.read(d.ID).Items[0].Notice); err != nil {
				t.Fatal(err)
			}
		}
		ses.add(end...)
		item := e.read(d.ID).Items[0]
		if item.Notice.ApprovalID != "" {
			// The status says the same of it.
			st, err := e.svc.Status(ctx, Owner, StatusRequest{})
			if err != nil || len(st.EndedApprovals) != 1 || item.Request == nil || st.EndedApprovals[0].DigestRequest != *item.Request {
				t.Errorf("the digest says %+v, the status %+v, %v", item.Request, st.EndedApprovals, err)
			}
		}
		return item
	}
	approval := task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "a", Options: options}}
	decide := func(option string) func(*digestEnv, Notice) error {
		return func(e *digestEnv, n Notice) error {
			_, err := e.svc.Decide(ctx, Owner, n.ApprovalID, DecideRequest{Option: option, Reason: "r"})
			return err
		}
	}
	approvalEnd := func(kind string, o task.ObservedApproval) task.Observation {
		o.HostID = "a"
		return task.Observation{Kind: kind, Approval: &o}
	}
	question := func(mode string) task.Observation {
		return task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: mode, Message: "Which?", URL: "https://example.com"}}
	}
	decline := func(e *digestEnv, n Notice) error {
		_, err := e.svc.Answer(ctx, Agent, n.QuestionID, AnswerRequest{Originator: "pull:lead", Decline: true, Reason: "no"})
		return err
	}
	questionEnd := func(kind string, o task.ObservedQuestion) task.Observation {
		o.HostID = "q"
		return task.Observation{Kind: kind, Question: &o}
	}
	for _, c := range []struct {
		name string
		got  DigestItem
		want DigestRequest
	}{
		{"approval taken", after(approval, decide("yes"), approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{OptionID: "yes", By: "link"})), DigestRequest{Choice: RequestAllowedOnce, By: "owner", End: EndAnswered}},
		{"the host's policy chose the same", after(approval, decide("yes"), approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{OptionID: "yes", By: "policy"})), DigestRequest{Choice: RequestAllowedOnce, End: EndAnswered}},
		{"the host's policy chose otherwise", after(approval, decide("yes"), approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{OptionID: "no", By: "policy"})), DigestRequest{End: EndAnswered}},
		{"the host's policy chose alone", after(approval, nil, approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{OptionID: "no", By: "policy"})), DigestRequest{Choice: RequestRejected, End: EndAnswered}},
		{"an option of a new kind", after(approval, decide("odd"), approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{OptionID: "odd", By: "link"})), DigestRequest{Choice: RequestChosen, By: "owner", End: EndAnswered}},
		{"approval canceled after the choice", after(approval, decide("yes"), approvalEnd(task.ObsApprovalDecided, task.ObservedApproval{Outcome: "cancelled", By: "cancel"})), DigestRequest{End: EndCanceled}},
		{"approval withdrawn after the choice", after(approval, decide("yes"), approvalEnd(task.ObsApprovalWithdrawn, task.ObservedApproval{})), DigestRequest{End: EndWithdrawn}},
		{"approval lost", after(approval, nil, approvalEnd(task.ObsApprovalLost, task.ObservedApproval{})), DigestRequest{End: EndLost}},
		{"answer taken", after(question("form"), decline, questionEnd(task.ObsQuestionAnswered, task.ObservedQuestion{Action: "decline", By: "link"})), DigestRequest{Choice: RequestDeclined, By: "agent", End: EndAnswered}},
		{"answered by an unknown source", after(question("form"), nil, questionEnd(task.ObsQuestionAnswered, task.ObservedQuestion{Action: "accept"})), DigestRequest{Choice: RequestAnswered, End: EndAnswered}},
		{"question canceled after the answer", after(question("form"), decline, questionEnd(task.ObsQuestionAnswered, task.ObservedQuestion{Action: "cancel", By: "cancel"})), DigestRequest{End: EndCanceled}},
		{"answer lost", after(question("form"), decline, questionEnd(task.ObsQuestionLost, task.ObservedQuestion{By: "adapter"})), DigestRequest{End: EndLost}},
		{"answer withdrawn", after(question("form"), decline, questionEnd(task.ObsQuestionWithdrawn, task.ObservedQuestion{By: "adapter"})), DigestRequest{End: EndWithdrawn}},
		{"session closed", after(question("form"), decline, questionEnd(task.ObsQuestionLost, task.ObservedQuestion{By: "close"})), DigestRequest{End: EndClosed}},
		{"link finished", after(question("url"), decline, questionEnd(task.ObsQuestionCompleted, task.ObservedQuestion{})), DigestRequest{End: EndCompleted}},
	} {
		if c.got.Request == nil || *c.got.Request != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, c.got.Request, c.want)
		}
	}
}

// Whom a parent waits for is asked over every open request of its members:
// the owner's one is found behind any number of others, and a member's
// uncertain work counts. A read that fails says unknown, never caller.
func TestTasksWaitOverEveryRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fill := func(ask func(i int) task.Observation, last ...task.Observation) (*digestEnv, Task) {
		e := digestSetup(t)
		in := swarmRequest(t, "s1")
		in.Originator = "pull:lead"
		in.Members.Members[1].Count = Of(31)
		p := recordSwarm(t, e.store, in, nil)
		var ses *session
		for _, m := range p.Swarm.Members {
			ses = started(t, e.store, Task{ID: m.TaskID, ContextID: m.ContextID})
			obs := []task.Observation{}
			for i := range 32 {
				obs = append(obs, ask(i))
			}
			ses.add(obs...)
		}
		ses.add(last...)
		return e, Task{ID: p.ID}
	}
	form := func(i int) task.Observation {
		return task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: fmt.Sprint(i), Mode: "form", Message: "Which?"}}
	}
	approval := func(i int) task.Observation {
		return task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: fmt.Sprint(i), Options: []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}}
	}
	url := task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "url", Mode: "url", Message: "owner", URL: "https://example.com"}}
	wait := func(e *digestEnv, p Task) string {
		t.Helper()
		page, err := e.svc.Tasks(ctx, Agent, TasksQuery{Originator: "pull:lead"})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(page.Tasks, func(t Task) bool { return t.ID == p.ID })
		if i < 0 {
			t.Fatal("the parent is not listed")
		}
		return page.Tasks[i].Wait
	}
	for _, c := range []struct {
		name string
		ask  func(int) task.Observation
		last []task.Observation
		want string
	}{
		{"forms", form, nil, WaitCaller},
		{"forms and one link", form, []task.Observation{url}, WaitOwner},
		{"approvals", approval, nil, WaitUnknown},
		{"approvals and one link", approval, []task.Observation{url}, WaitOwner},
	} {
		e, p := fill(c.ask, c.last...)
		if got := wait(e, p); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if c.name == "forms" {
			e.raw(`ALTER TABLE questions RENAME COLUMN mode TO kept_mode`)
			if rows := make([]Task, 1); !unread(e.svc.publicNeeds(ctx, []task.Task{{ID: p.ID}}, rows)) || rows[0].Request != nil {
				t.Errorf("an unreadable ledger: %+v", rows)
			}
			if got := taskWait(task.InputRequired, task.ReasonQuestion, TaskWait{}).For; got != WaitUnknown {
				t.Errorf("no evidence: %q", got)
			}
		}
	}
}

// unread says that publicNeeds could not be read.
func unread(_ map[string]bool, known bool) bool { return !known }

// asked is a permission request of host id.
func asked(id string) task.Observation {
	return task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: id, Options: []byte(`[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)}}
}

// listed is task id on lead's list, nil when it is not there.
func (e *digestEnv) listed(id string, asking bool) *Task {
	e.t.Helper()
	page, err := e.svc.Tasks(context.Background(), Agent, TasksQuery{Originator: "pull:lead", Asking: asking})
	if err != nil {
		e.t.Fatal(err)
	}
	if i := slices.IndexFunc(page.Tasks, func(t Task) bool { return t.ID == id }); i >= 0 {
		return &page.Tasks[i]
	}
	return nil
}

// A row has the strongest wait of all its open requests, the oldest request
// that has it, and how many others are open; a swarm's parent has its
// members', their uncertain work included.
func TestTasksShowOneRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := digestSetup(t)
	check := func(name, id, wait, kind, request string, more int) {
		t.Helper()
		got := e.listed(id, false)
		if got == nil || got.Request == nil {
			t.Fatalf("%s: %+v", name, got)
		}
		if r := *got.Request; got.Wait != wait || r.Kind != kind || request != "" && r.ID != request || (r.ID == "") != (kind == task.NoticeUncertain) || r.CreatedAt == "" || got.RequestsMore != more {
			t.Errorf("%s: %q %+v +%d", name, got.Wait, r, got.RequestsMore)
		}
	}
	tk := e.waiting("both", asked("a"))
	first := e.listed(tk.ID, false).ApprovalID
	check("an approval", tk.ID, WaitUnknown, task.NoticeApproval, first, 0)
	e.raw(`INSERT INTO questions(id,session_id,host_id,task_id,attempt_id,mode,message,request,state,created_at)
SELECT 'ques_'||n.v,session_id,n.v,task_id,attempt_id,CASE n.v WHEN 'form' THEN 'form' ELSE 'url' END,'Which?','{}','pending','2099-01-0'||n.d||'T00:00:00Z'
FROM approvals,(SELECT 'form' AS v,1 AS d UNION SELECT 'link2',3 UNION SELECT 'link1',2) n WHERE approvals.id=?`, first)
	check("a newer link needs the owner", tk.ID, WaitOwner, task.NoticeQuestion, "ques_link1", 3)
	if _, err := e.svc.Decide(ctx, Agent, first, DecideRequest{Originator: "pull:lead", Escalate: true, Reason: "yours"}); err != nil {
		t.Fatal(err)
	}
	check("the older approval escalated", tk.ID, WaitOwner, task.NoticeApproval, first, 3)

	in := swarmRequest(t, "s1")
	in.Originator = "pull:lead"
	p := recordSwarm(t, e.store, in, nil)
	for i, m := range p.Swarm.Members[:2] {
		started(t, e.store, Task{ID: m.TaskID, ContextID: m.ContextID}).add(asked(fmt.Sprint(i)))
	}
	check("two members ask", p.ID, WaitUnknown, task.NoticeApproval, "", 1)
	e.raw(`UPDATE tasks SET state='input-required',reason='owner-resolution' WHERE id=?`, p.Swarm.Members[2].TaskID)
	check("a member's uncertain work", p.ID, WaitOwner, task.NoticeUncertain, "", 2)
}

// asking adds to the list only what the owner alone may still answer after
// the report is signed; a read that fails says "not known" and keeps the row.
// The plain list is as without it.
func TestTasksAskingListsSignedRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := digestSetup(t)
	tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: "done", Profile: "fake", Brief: "fixture", Title: "done", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, e.store, tk)
	form := task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?", OutsideTurn: true}}
	ses.add(form, task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}, task.Observation{Kind: task.ObsTurnEnd})
	q := e.listed(tk.ID, false).QuestionID
	if _, err := e.svc.Accept(ctx, Agent, tk.ID, OriginatorRequest{Originator: "pull:lead"}); err != nil {
		t.Fatal(err)
	}
	for _, asking := range []bool{false, true} {
		if got := e.listed(tk.ID, asking); got == nil || got.Wait != WaitCaller {
			t.Fatalf("the caller's form, asking %v: %+v", asking, got)
		}
	}
	if _, err := e.svc.Answer(ctx, Agent, q, AnswerRequest{Originator: "pull:lead", Escalate: true, Reason: "yours"}); err != nil {
		t.Fatal(err)
	}
	if got := e.listed(tk.ID, false); got != nil {
		t.Errorf("the agents' list has the owner's form: %+v", got)
	}
	if got := e.listed(tk.ID, true); got == nil || got.Wait != WaitOwner || got.Request == nil || got.Request.ID != q {
		t.Errorf("asking: %+v", got)
	}
	e.raw(`ALTER TABLE questions RENAME COLUMN mode TO kept_mode`)
	if got := e.listed(tk.ID, true); got == nil || got.Wait != WaitUnknown || got.Request != nil {
		t.Errorf("needs that cannot be read: %+v", got)
	}
	e.raw(`ALTER TABLE questions RENAME COLUMN kept_mode TO mode`)
	e.raw(`UPDATE sessions SET state='closing' WHERE id=?`, ses.id)
	if got := e.listed(tk.ID, true); got != nil {
		t.Errorf("its session takes no answer any more: %+v", got)
	}
}

// A request that nobody can answer, as its session closes, is no need and
// keeps no row on the asking list, whichever condition admitted the row; the
// plain list keeps its rows. Another member's open request stays.
func TestTasksAskingLeavesOutUnanswerableRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := digestSetup(t)
	closing := func(id string) { e.raw(`UPDATE sessions SET state='closing' WHERE id=?`, id) }
	link := func(outside bool) task.Observation {
		return task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "url", Message: "Sign in?", URL: "https://example.com", OutsideTurn: outside}}
	}
	run := func(key string, obs func(*session) []task.Observation) (Task, *session) {
		t.Helper()
		tk, err := e.svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", Key: key, Profile: "fake", Brief: "fixture", Title: key, Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		ses := started(t, e.store, tk)
		ses.add(obs(ses)...)
		return tk, ses
	}
	report := func(ses *session) []task.Observation {
		return []task.Observation{link(true), {Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}, {Kind: task.ObsTurnEnd}}
	}
	check := func(name, id string, plain, asking bool, wait string) {
		t.Helper()
		got := e.listed(id, true)
		if (e.listed(id, false) != nil) != plain || (got != nil) != asking || got != nil && (got.Wait != wait || (got.Request != nil) != (wait != "")) {
			t.Errorf("%s: plain %v, asking %+v", name, e.listed(id, false) != nil, got)
		}
	}
	// A link that is not escalated is on the plain list too.
	signed, ses := run("signed", report)
	if _, err := e.svc.Accept(ctx, Agent, signed.ID, OriginatorRequest{Originator: "pull:lead"}); err != nil {
		t.Fatal(err)
	}
	check("signed, open link", signed.ID, true, true, WaitOwner)
	closing(ses.id)
	check("signed, closing", signed.ID, true, false, "")
	unsigned, ses := run("unsigned", report)
	closing(ses.id)
	check("to sign, closing", unsigned.ID, true, true, "")
	asks, ses := run("asks", func(*session) []task.Observation { return []task.Observation{link(false)} })
	check("asks", asks.ID, true, true, WaitOwner)
	closing(ses.id)
	check("asks, closing", asks.ID, true, false, "")

	in := swarmRequest(t, "s1")
	in.Originator = "pull:lead"
	p := recordSwarm(t, e.store, in, nil)
	var members []*session
	for _, m := range p.Swarm.Members[:2] {
		ses := started(t, e.store, Task{ID: m.TaskID, ContextID: m.ContextID})
		ses.add(link(false))
		members = append(members, ses)
	}
	first := e.listed(p.ID, true).Request.ID
	closing(members[0].id)
	if got := e.listed(p.ID, true); got == nil || got.Wait != WaitOwner || got.RequestsMore != 0 || got.Request == nil || got.Request.ID == first {
		t.Errorf("the other member's need: %+v", got)
	}
}

// Of a remote approval and question the older of two known times is shown,
// else the approval.
func TestRemoteNeedIsTheOlder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ approval, question, want string }{
		{"2026-12-03T00:00:00Z", "2026-12-22T00:00:00Z", "a"}, {"2026-12-22T00:00:00Z", "2026-12-03T00:00:00Z", "q"},
		{"", "2026-12-03T00:00:00Z", "a"}, {"2026-12-22T00:00:00Z", "", "a"}, {"", "", "a"},
	} {
		var row Task
		remoteNeed(&row, TaskDetail{Task: Task{ApprovalID: "a", QuestionID: "q"}, Approval: &Approval{ID: "a", CreatedAt: c.approval}, Question: &Question{ID: "q", CreatedAt: c.question}, OtherApprovals: []string{"b"}})
		if row.Wait != WaitUnknown || row.Request == nil || row.Request.ID != c.want || row.RequestsMore != 2 {
			t.Errorf("%+v: %q %+v +%d", c, row.Wait, row.Request, row.RequestsMore)
		}
	}
	var row Task
	remoteNeed(&row, TaskDetail{})
	if row.Wait != "" || row.Request != nil {
		t.Errorf("no request: %+v", row)
	}
}

// The page says when more of the other machines' lines exist than it has, and
// a remote line names its request without knowing whom it waits for.
func TestTasksSayRemoteLinesAreCut(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	at := task.Stamp(time.Now())
	fwd := func(i int) string { return fmt.Sprintf("fwd_%032d", i) }
	for i := range 3 {
		e.raw(`INSERT INTO forwards(id,pairing_id,machine_id,originator,request_key,kind,digest,epoch,state,task_id,created_at,updated_at) VALUES(?,?,?,'pull:lead',?,'delegate',?,?,'committed',?,?,?)`,
			fwd(i), "pai_"+strings.Repeat("c", 32), "mch_"+strings.Repeat("c", 32), fmt.Sprint("k", i), strings.Repeat("d", 64), strings.Repeat("e", 36), fmt.Sprint("tsk", i), at, at)
		e.raw(`INSERT INTO remote_tasks(machine_id,task_id,context_id,forward_id,epoch,version,detail,confirmed_at) VALUES(?,?,'ctx_far',?,?,1,?,?)`,
			"mch_"+strings.Repeat("c", 32), fmt.Sprint("tsk", i), fwd(i), strings.Repeat("e", 36),
			fmt.Sprintf(`{"taskId":"tsk%d","state":"input-required","reason":"approval","approvalId":"apr%d","approval":{"approvalId":"apr%d","createdAt":"2026-12-01T00:00:00Z"}}`, i, i, i), at)
	}
	for _, limit := range []int{2, 3} {
		page, err := e.svc.Tasks(context.Background(), Agent, TasksQuery{Originator: "pull:lead", Limit: limit})
		if err != nil || len(page.Tasks) != limit || page.RemoteMore != (limit < 3) || page.NextCursor != "" {
			t.Fatalf("limit %d: %d tasks, more %v, %v", limit, len(page.Tasks), page.RemoteMore, err)
		}
		if got := page.Tasks[0]; got.Wait != WaitUnknown || got.Request == nil || *got.Request != (TaskRequest{Kind: task.NoticeApproval, ID: got.ApprovalID, CreatedAt: "2026-12-01T00:00:00Z"}) {
			t.Errorf("remote request %+v", got)
		}
	}
}

// Settings that cannot be read leave one fact unknown, the wait that needs
// them, and never the digest.
func TestDigestReadWithoutSettings(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	e.reported("done", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	asks := func(title, options string) {
		e.waiting(title, task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "apr_1", Options: []byte(options)}})
	}
	asks("asks", `[{"optionId":"allow","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]`)
	asks("owner's", `[{"optionId":"always","kind":"allow_always"}]`)
	d := e.push()
	e.raw(`DELETE FROM settings`)
	v := e.read(d.ID)
	got := map[string]string{}
	for _, it := range v.Items {
		if it.Request != nil {
			got[it.Task.Title] = it.Request.Wait
		}
	}
	if len(v.Items) != 3 || !maps.Equal(got, map[string]string{"asks": WaitUnknown, "owner's": WaitOwner}) {
		t.Fatalf("%d items, %v", len(v.Items), got)
	}
}
