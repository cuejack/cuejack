package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestExecutorTaskScope(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	reader := delegate(t, svc, "orig", "reader")
	c, err := store.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
		t.Fatal(err)
	}
	sibling, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "sibling", Profile: "fake", Brief: "worker", Cwd: reader.Cwd, Workspace: reader.Workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	// Owner authority can put another originator in the same workspace. The
	// executor's read still requires both dimensions of the scope.
	foreign, err := svc.Delegate(ctx, Owner, DelegateRequest{Originator: "other", Key: "foreign", Profile: "fake", Brief: "foreign", Cwd: reader.Cwd, Workspace: reader.Workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := delegate(t, svc, "orig", "elsewhere")
	read := func(id string) (TaskDetail, error) {
		return svc.Task(ctx, Agent, id, TaskQuery{ExecutorIncarnation: "inc_reader", Originator: "other", Prewake: true})
	}
	deniedRead := func(id string) {
		t.Helper()
		if _, err := read(id); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "your originator can add it to referenceTaskIds or forward it") {
			t.Fatalf("read %s: %v", id, err)
		}
	}
	for _, id := range []string{reader.ID, sibling.ID} {
		if d, err := read(id); err != nil || d.ID != id || d.Originator != "" {
			t.Fatalf("read: %+v %v", d, err)
		}
	}
	for _, id := range []string{elsewhere.ID, foreign.ID, "task_missing"} {
		deniedRead(id)
	}
	if _, err := svc.Task(ctx, Agent, sibling.ID, TaskQuery{ExecutorIncarnation: "inc_unknown"}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.Task(ctx, 0, sibling.ID, TaskQuery{ExecutorIncarnation: "inc_reader"}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}

	if _, err := svc.Message(ctx, Agent, sibling.ID, MessageRequest{Originator: "orig", Text: "worker input", Key: "input"}); err != nil {
		t.Fatal(err)
	}
	ses := started(t, store, sibling)
	ses.lines("worker activity", 25)
	// A read must not pre-wake the worker, even if the query asks for it.
	sleeping := &executorReadSleepers{}
	svc.SetSleepers(sleeping)
	before, err := store.Get(ctx, sibling.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err := read(sibling.ID)
	after, afterErr := store.Get(ctx, sibling.ID)
	if err != nil || afterErr != nil || len(d.Activity) != 20 || len(d.Messages) != 1 || d.Messages[0].Text != "worker input" || sleeping.wakes != 0 || before.Version != after.Version {
		t.Fatalf("read changed work or lost detail: %+v %v %v wakes=%d versions=%d/%d", d, err, afterErr, sleeping.wakes, before.Version, after.Version)
	}
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "worker report"}}, task.Observation{Kind: task.ObsTurnEnd})
	for _, close := range []bool{false, true} {
		if close {
			if _, err := store.CloseContext(ctx, "orig", sibling.ContextID); err != nil {
				t.Fatal(err)
			}
		}
		if d, err := read(sibling.ID); err != nil || d.State != task.Completed || d.Report == nil || d.Report.Summary != "worker report" || len(d.Messages) != 1 || len(d.Activity) == 0 {
			t.Fatalf("ended/closed=%v: %+v %v", close, d, err)
		}
	}
	// A claim changes the current holder. The immutable delegator and a
	// supplied originator do not keep access. Moving both routes restores it.
	if _, err := store.Claim(ctx, "fork", []string{sibling.ID}); err != nil {
		t.Fatal(err)
	}
	deniedRead(sibling.ID)
	if _, err := store.Claim(ctx, "fork", []string{reader.ID}); err != nil {
		t.Fatal(err)
	}
	if d, err := read(sibling.ID); err != nil || d.ID != sibling.ID {
		t.Fatalf("same new holder: %+v %v", d, err)
	}
	if _, err := svc.Cancel(ctx, Agent, reader.ID, CancelRequest{Originator: "fork", Reason: "done", Close: true}); err != nil {
		t.Fatal(err)
	}
	if d, err := read(sibling.ID); err != nil || d.ID != sibling.ID {
		t.Fatalf("closed reader context: %+v %v", d, err)
	}
}

// An executor reads a task that its current task references, in any
// workspace, with its whole report; the holder check still applies.
func TestExecutorTaskReadsReferences(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	ref := delegate(t, svc, "orig", "referenced")
	other := delegate(t, svc, "orig", "not-referenced")
	long := strings.Repeat("r", 20<<10) // beyond what a brief turn carries
	done := started(t, store, ref)
	done.add(task.Observation{Kind: task.ObsReport, AttemptID: done.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: long}},
		task.Observation{Kind: task.ObsTurnEnd})
	reader, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "reader", Profile: "fake", Brief: "reader",
		Cwd: t.TempDir(), Worktree: new(bool), ReferenceTaskIDs: []string{ref.ID}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
		t.Fatal(err)
	}
	read := func(id string) (TaskDetail, error) {
		return svc.Task(ctx, Agent, id, TaskQuery{ExecutorIncarnation: "inc_reader"})
	}
	// Before its turn starts the task is not current: its references are
	// not read yet.
	if _, err := read(ref.ID); CodeOf(err) != PermissionDenied {
		t.Fatalf("before the turn: %v", err)
	}
	(&session{t: t, s: store, id: c.SessionID}).next()
	if d, err := read(ref.ID); err != nil || d.ID != ref.ID || d.Report == nil || d.Report.Summary != long {
		t.Fatalf("referenced read: %+v %v", d.Report, err)
	}
	if _, err := read(other.ID); CodeOf(err) != PermissionDenied {
		t.Fatalf("not referenced: %v", err)
	}
	if _, err := store.Claim(ctx, "fork", []string{ref.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := read(ref.ID); CodeOf(err) != PermissionDenied {
		t.Fatalf("claimed elsewhere: %v", err)
	}
}

// referencedFixture is a task of orig in its own workspace with a report
// larger than a brief turn carries.
func referencedFixture(t *testing.T, svc *Service, store *task.Store, who string) (Task, string) {
	t.Helper()
	ref := delegate(t, svc, who, "referenced")
	long := strings.Repeat("r", 20<<10)
	done := started(t, store, ref)
	done.add(task.Observation{Kind: task.ObsReport, AttemptID: done.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: long}},
		task.Observation{Kind: task.ObsTurnEnd})
	return ref, long
}

// executorSession gives the session of tk's context incarnation inc,
// before its first turn.
func executorSession(t *testing.T, store *task.Store, tk Task, inc string) *session {
	t.Helper()
	c, err := store.Context(context.Background(), tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(context.Background(), c.SessionID, inc); err != nil {
		t.Fatal(err)
	}
	return &session{t: t, s: store, id: c.SessionID}
}

// The references read are those of the turn the session runs now: an
// approval wait inside it keeps them; a turn that ended without a report
// opens nothing, nor lends them to the next task of the context; another
// context never reads them.
func TestExecutorReferenceFollowsTheTurn(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	ref, long := referencedFixture(t, svc, store, "orig")
	a, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "a", Profile: "fake", Brief: "a",
		Cwd: t.TempDir(), Worktree: new(bool), ReferenceTaskIDs: []string{ref.ID}})
	if err != nil {
		t.Fatal(err)
	}
	other := delegate(t, svc, "orig", "other-context")
	executorSession(t, store, other, "inc_other").next()
	ses := executorSession(t, store, a, "inc_a")
	ses.next()
	read := func(inc string) error {
		d, err := svc.Task(ctx, Agent, ref.ID, TaskQuery{ExecutorIncarnation: inc})
		if err == nil && (d.Report == nil || d.Report.Summary != long) {
			t.Fatalf("not whole: %+v", d.Report)
		}
		return err
	}
	if err := read("inc_a"); err != nil {
		t.Fatalf("in the turn: %v", err)
	}
	if err := read("inc_other"); CodeOf(err) != PermissionDenied {
		t.Fatalf("another context: %v", err)
	}
	asking, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "asking", Profile: "fake", Brief: "asking",
		Cwd: t.TempDir(), Worktree: new(bool), ReferenceTaskIDs: []string{ref.ID}})
	if err != nil {
		t.Fatal(err)
	}
	waits := executorSession(t, store, asking, "inc_asking")
	waits.next()
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})
	waits.add(task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}})
	if got, _ := store.Get(ctx, asking.ID); got.State != task.InputRequired || got.Reason != task.ReasonApproval {
		t.Fatalf("approval wait: %s/%s", got.State, got.Reason)
	}
	if err := read("inc_asking"); err != nil {
		t.Fatalf("approval wait: %v", err)
	}
	ses.add(task.Observation{Kind: task.ObsTurnEnd}, task.Observation{Kind: task.ObsIdle, AttemptID: ses.att})
	ses.add(task.Observation{Kind: task.ObsWakes, Wakes: &task.ObservedWakes{Reason: "the adapter exited"}})
	if got, _ := store.Get(ctx, a.ID); got.State != task.InputRequired || got.Reason != task.ReasonNoReport {
		t.Fatalf("idle: %s/%s", got.State, got.Reason)
	}
	if err := read("inc_a"); CodeOf(err) != PermissionDenied {
		t.Fatalf("idle after no report: %v", err)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "b", Brief: "b", ContextID: a.ContextID}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	if err := read("inc_a"); CodeOf(err) != PermissionDenied {
		t.Fatalf("a later task without references: %v", err)
	}
}

// A swarm member's first brief carries its parent's references (checked
// against the parent's holder); the member reads them whole, and only
// while that holder holds them.
func TestSwarmMemberReadsInheritedReferences(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	ref, long := referencedFixture(t, svc, store, "me")
	plain := delegate(t, svc, "me", "plain")
	in := swarmRequest(t, "swarm")
	in.ReferenceTaskIDs = []string{ref.ID}
	p, err := svc.Delegate(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	member := Task{ID: parent.Swarm.Members[0].TaskID, ContextID: parent.Swarm.Members[0].ContextID}
	ses := executorSession(t, store, member, "inc_member")
	var carried []string
	a, err := store.NextAttempt(ctx, ses.id, func(f task.Framing) string {
		for _, r := range f.References {
			carried = append(carried, r.TaskID)
		}
		return "b"
	})
	if err != nil || a == nil || !reflect.DeepEqual(carried, []string{ref.ID}) {
		t.Fatalf("brief references %v: %v %v", carried, a, err)
	}
	ses.turn, ses.att = 1, a.ID
	ses.add(task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID})
	read := func(id string) (TaskDetail, error) {
		return svc.Task(ctx, Agent, id, TaskQuery{ExecutorIncarnation: "inc_member"})
	}
	if d, err := read(ref.ID); err != nil || d.Report == nil || d.Report.Summary != long {
		t.Fatalf("inherited reference: %v", err)
	}
	if _, err := read(plain.ID); CodeOf(err) != PermissionDenied {
		t.Fatalf("the caller's other task: %v", err)
	}
	if _, err := store.Claim(ctx, "fork", []string{ref.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := read(ref.ID); CodeOf(err) != PermissionDenied {
		t.Fatalf("claimed elsewhere: %v", err)
	}
}

type executorReadSleepers struct{ wakes int }

func (*executorReadSleepers) Asleep(string) bool                     { return true }
func (*executorReadSleepers) Awake(string) *host.AwakeReason         { return nil }
func (s *executorReadSleepers) Prewake(string, string)               { s.wakes++ }
func (*executorReadSleepers) Prewakes() map[string]host.PrewakeCount { return nil }

func TestExecutorTaskRefusesRemote(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	reader := delegate(t, svc, "orig", "reader")
	c, err := store.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
		t.Fatal(err)
	}
	epoch := "hep_" + strings.Repeat("a", 32)
	m, _, err := store.AddMachine(ctx, task.Machine{PairingID: "pai_remote", Name: "remote", MachineID: "mch_" + strings.Repeat("b", 32), Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MachinePaired(ctx, m.PairingID, "grant_remote", epoch, task.Scopes{}); err != nil {
		t.Fatal(err)
	}
	fw, _, err := store.CreateForward(ctx, m.PairingID, "orig", "remote-key", "delegate", strings.Repeat("d", 64), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	// Even a cached remote task that claims the same workspace is remote.
	raw, err := json.Marshal(TaskDetail{Task: Task{ID: "task_remote", ContextID: "ctx_remote", State: task.Completed, Workspace: reader.Workspace, Report: &Report{Outcome: "succeeded", Summary: "remote report"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitControl(ctx, fw.ID, task.Confirmed{TaskID: "task_remote", ContextID: "ctx_remote", Epoch: epoch, Version: 1, Detail: raw}, nil); err != nil {
		t.Fatal(err)
	}
	if remote, err := store.RemoteTasks(ctx, "orig", "task_remote"); err != nil || len(remote) != 1 || remote[0].TaskID != "task_remote" {
		t.Fatalf("remote fixture: %+v %v", remote, err)
	}
	if d, err := svc.Task(ctx, Agent, "task_remote", TaskQuery{ExecutorIncarnation: "inc_reader"}); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "your originator can add it to referenceTaskIds or forward it") || !strings.Contains(err.Error(), "A task on a paired Mac cannot be a reference") || d.ID != "" {
		t.Fatalf("remote read: %+v %v", d, err)
	}
	// As that answer says, a remote task cannot be made a reference.
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "refers", Profile: "fake", Brief: "x", Cwd: reader.Cwd, Workspace: reader.Workspace.ID, ReferenceTaskIDs: []string{"task_remote"}}); err == nil {
		t.Fatal("a remote task was taken as a reference")
	}
}

// Legacy contexts can have no recorded workspace. Two missing IDs do not
// establish a shared workspace, even for the same originator.
func TestExecutorTaskWithoutWorkspace(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	first, _, err := store.Delegate(ctx, task.Delegate{Originator: "orig", Key: "legacy-reader", Profile: "fake", Brief: "legacy", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := store.Delegate(ctx, task.Delegate{Originator: "orig", Key: "legacy-worker", Profile: "fake", Brief: "legacy", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Context(ctx, first.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_legacy"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		if _, err := svc.Task(ctx, Agent, id, TaskQuery{ExecutorIncarnation: "inc_legacy"}); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "your originator can add it to referenceTaskIds or forward it") {
			t.Fatalf("legacy read: %v", err)
		}
	}
}

// Open two connections before the snapshot starts. The writer must finish
// each claim inside the read hook; there are no timers or concurrent polls.
func executorSnapshotFixture(t *testing.T) (*Service, *task.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	reader, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	writer, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	return New(reader, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), nil), writer
}

func TestExecutorMixedClaimScope(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"different-holder", "same-holder", "disjoint-holders"} {
		t.Run(mode, func(t *testing.T) {
			svc, writer := executorSnapshotFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			reader := delegate(t, svc, "A", "reader")
			c, err := writer.Context(ctx, reader.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := writer.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
				t.Fatal(err)
			}
			target, err := svc.Delegate(ctx, Owner, DelegateRequest{Originator: "B", Key: "target", Profile: "fake", Brief: "private target", Cwd: reader.Cwd, Workspace: reader.Workspace.ID})
			if err != nil {
				t.Fatal(err)
			}
			ses := started(t, writer, target)
			ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "B private report"}}, task.Observation{Kind: task.ObsTurnEnd})
			claim := func(who, id string) {
				t.Helper()
				if _, err := writer.Claim(ctx, who, []string{id}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "same-holder" {
				claim("A", target.ID)
			}
			hookCalls := 0
			if mode == "disjoint-holders" {
				svc.afterExecutorScope = func() {
					hookCalls++
					// The reviewer's schedule: A/B -> C/B -> C/A. No committed
					// state ever has equal holders. The second connection commits
					// both claims before the snapshot reads the target.
					claim("C", reader.ID)
					middleReader, err := writer.Context(ctx, reader.ContextID)
					if err != nil {
						t.Fatal(err)
					}
					middleTarget, err := writer.Get(ctx, target.ID)
					if err != nil || middleReader.Originator != "C" || middleTarget.Originator != "B" {
						t.Fatalf("middle holders: %+v %+v %v", middleReader, middleTarget, err)
					}
					claim("A", target.ID)
				}
			}
			d, err := svc.Task(ctx, Agent, target.ID, TaskQuery{ExecutorIncarnation: "inc_reader"})
			if mode == "same-holder" {
				if err != nil || d.Report == nil || d.Report.Summary != "B private report" {
					t.Fatalf("same-holder control: %+v %v", d, err)
				}
				return
			}
			if CodeOf(err) != PermissionDenied || d.ID != "" || d.Report != nil {
				t.Fatalf("scope leaked: %+v %v", d, err)
			}
			if mode == "disjoint-holders" {
				actualReader, readerErr := writer.Context(ctx, reader.ContextID)
				actualTarget, targetErr := writer.Get(ctx, target.ID)
				if hookCalls != 1 || readerErr != nil || targetErr != nil || actualReader.Originator != "C" || actualTarget.Originator != "A" {
					t.Fatalf("interleaving did not finish: calls=%d reader=%+v target=%+v errors=%v/%v", hookCalls, actualReader, actualTarget, readerErr, targetErr)
				}
			}
		})
	}
}

// The scope can be valid when the snapshot starts. A later holder's data
// must still stay outside that response, including subsidiary reads.
func TestExecutorTaskDataSnapshot(t *testing.T) {
	t.Parallel()
	svc, writer := executorSnapshotFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reader := delegate(t, svc, "A", "reader")
	c, err := writer.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
		t.Fatal(err)
	}
	target, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "A", Key: "target", Profile: "fake", Brief: "target", Cwd: reader.Cwd, Workspace: reader.Workspace.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := writer.Message(ctx, task.MessageIn{Originator: "A", TaskID: target.ID, Key: "before", Text: "A input", WhenBusy: task.FollowUp}); err != nil {
		t.Fatal(err)
	}
	ses := started(t, writer, target)
	ses.lines("A activity", 1)
	before, err := svc.Task(ctx, Agent, target.ID, TaskQuery{Originator: "A"})
	if err != nil || before.Usage == nil {
		t.Fatal(before.Usage, err)
	}
	// The originator's view has the task's usage and ages; an executor's has
	// none.
	if before.LastActivityAgo == "" {
		t.Fatal("the originator's view has no lastActivityAgo")
	}
	before.Usage, before.LastActivityAgo = nil, ""
	calls := 0
	svc.afterExecutorScope = func() {
		calls++
		if _, err := writer.Claim(ctx, "B", []string{target.ID}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := writer.Message(ctx, task.MessageIn{Originator: "B", TaskID: target.ID, Key: "private", Text: "B private input", WhenBusy: task.FollowUp}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Adjust(ctx, "B", target.ContextID, task.Adjustment{Model: "private-model"}); err != nil {
			t.Fatal(err)
		}
		ses.add(task.Observation{Kind: task.ObsActivity, Line: "B private activity"}, task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "B private report"}}, task.Observation{Kind: task.ObsTurnEnd})
	}
	got, err := svc.Task(ctx, Agent, target.ID, TaskQuery{ExecutorIncarnation: "inc_reader"})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !reflect.DeepEqual(got, before) {
		t.Fatalf("mixed snapshot: calls=%d\nbefore=%+v\ngot=%+v", calls, before, got)
	}
	after, err := svc.Task(ctx, Owner, target.ID, TaskQuery{})
	if err != nil || after.Report == nil || after.Report.Summary != "B private report" || len(after.Messages) != 2 || after.Adjustment == nil || after.Originator != "B" || !strings.Contains(strings.Join(after.Activity, " "), "B private activity") {
		t.Fatalf("writer did not commit new data: %+v %v", after, err)
	}
}

// The executor-scoped read's snapshot holds the ledger's one connection,
// so the workspace head, which runs git, is read after the snapshot ends.
func TestExecutorTaskHeadOutsideSnapshot(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	svc, writer := executorSnapshotFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	reader := delegate(t, svc, "A", "reader")
	c, err := writer.Context(ctx, reader.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.SetIncarnation(ctx, c.SessionID, "inc_reader"); err != nil {
		t.Fatal(err)
	}
	if reader.Workspace == nil {
		t.Fatal("no workspace")
	}
	// A git that waits until released.
	bin, gate := t.TempDir(), t.TempDir()
	started, release := filepath.Join(gate, "started"), filepath.Join(gate, "release")
	script := "#!/bin/sh\ntouch '" + started + "'\nwhile [ ! -f '" + release + "' ]; do sleep 0.02; done\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer os.WriteFile(release, nil, 0o600)
	done := make(chan error, 1)
	go func() {
		_, err := svc.Task(ctx, Agent, reader.ID, TaskQuery{ExecutorIncarnation: "inc_reader", Head: true})
		done <- err
	}()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the read ended before git ran: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
	defer rcancel()
	if _, err := svc.store.Get(rctx, reader.ID); err != nil {
		t.Fatalf("a ledger read while git runs: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
