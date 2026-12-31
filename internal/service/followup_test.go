package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/task"
)

// finish ends a task's next turn: with a report of outcome, or, for "",
// without one (the task then waits for a message).
func finish(t *testing.T, s *task.Store, tk Task, outcome string) {
	t.Helper()
	finishWith(t, s, tk, outcome, "done")
}

// finishWith is finish with the report's summary.
func finishWith(t *testing.T, s *task.Store, tk Task, outcome, summary string) {
	t.Helper()
	ctx := context.Background()
	c, _ := s.Context(ctx, tk.ContextID)
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal("next attempt", a, err)
	}
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}
	if outcome != "" {
		obs = append(obs, task.Observation{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: outcome, Summary: summary}})
	}
	obs = append(obs, task.Observation{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"})
	if outcome == "" {
		obs = append(obs, task.Observation{Kind: task.ObsIdle, AttemptID: a.ID})
	}
	if err := s.Import(ctx, c.SessionID, 0, int64(len(obs)), obs); err != nil {
		t.Fatal(err)
	}
}

func acceptedAt(t *testing.T, s *task.Store, id string) string {
	t.Helper()
	tk, err := s.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Result == nil {
		return ""
	}
	return tk.Result.AcceptedAt
}

func TestFollowUpAcceptsWhatItConsumes(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	worker := delegate(t, svc, "me", "worker")
	finish(t, s, worker, "succeeded")
	review := delegate(t, svc, "me", "review")
	finish(t, s, review, "succeeded")
	if acceptedAt(t, s, worker.ID) != "" {
		t.Fatal("a delegation without references accepted the worker")
	}
	fix, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "fix", Brief: "fix", ContextID: worker.ContextID,
		ReferenceTaskIDs: []string{review.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fix.Accepted, []string{worker.ID, review.ID}) {
		t.Fatalf("accepted = %v", fix.Accepted)
	}
	for _, id := range []string{worker.ID, review.ID} {
		if acceptedAt(t, s, id) == "" {
			t.Fatal("not accepted:", id)
		}
		events, _ := s.Events(ctx, id, 0)
		if e := events[len(events)-1]; e.Kind != "result.accepted" || e.Detail != "follow-up task "+fix.ID {
			t.Fatalf("event = %+v", e)
		}
	}
	got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{worker.ID}})
	if err != nil || got.Tasks[0].Outcome != AlreadyAccepted {
		t.Fatal(got, err)
	}
	// A retry answers with the task, and accepts nothing again.
	again, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "fix", Brief: "fix", ContextID: worker.ContextID,
		ReferenceTaskIDs: []string{review.ID}})
	if err != nil || again.ID != fix.ID || again.Accepted != nil {
		t.Fatal(again, err)
	}
}

func TestFollowUpLeavesOtherTasks(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	running := delegate(t, svc, "me", "running")
	c, _ := s.Context(ctx, running.ContextID)
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	if a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" }); err != nil || a == nil {
		t.Fatal(a, err)
	}
	unreported := delegate(t, svc, "me", "unreported")
	finish(t, s, unreported, "")
	failed := delegate(t, svc, "me", "failed")
	finish(t, s, failed, "failed")
	canceled := delegate(t, svc, "me", "canceled")
	if _, err := svc.Cancel(ctx, Agent, canceled.ID, CancelRequest{Originator: "me", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	refs := []string{running.ID, unreported.ID, failed.ID, canceled.ID}
	want := map[string]string{}
	for _, id := range refs {
		tk, _ := s.Get(ctx, id)
		want[id] = tk.State
	}
	if want[unreported.ID] != task.InputRequired || want[failed.ID] == task.Completed || want[canceled.ID] != task.Canceled {
		t.Fatal("fixture states:", want)
	}
	out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "next", Brief: "next", ContextID: unreported.ContextID,
		ReferenceTaskIDs: refs})
	if err != nil || out.Accepted != nil {
		t.Fatal(out.Accepted, err)
	}
	for _, id := range refs {
		if tk, _ := s.Get(ctx, id); tk.State != want[id] || (tk.Result != nil && tk.Result.AcceptedAt != "") {
			t.Fatalf("%s changed: %s %+v", id, tk.State, tk.Result)
		}
	}
}

func TestFollowUpNeverAcceptsAnotherOriginatorsTask(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	mine := delegate(t, svc, "me", "mine")
	finish(t, s, mine, "succeeded")
	theirs := delegate(t, svc, "you", "theirs")
	finish(t, s, theirs, "succeeded")
	_, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "next", Brief: "next", ContextID: mine.ContextID,
		ReferenceTaskIDs: []string{theirs.ID}})
	if CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if acceptedAt(t, s, mine.ID) != "" || acceptedAt(t, s, theirs.ID) != "" {
		t.Fatal("a refused delegation accepted a report")
	}
	// The other originator's own follow-up accepts its task.
	out, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "you", Key: "next", Brief: "next", ContextID: theirs.ContextID})
	if err != nil || !slices.Equal(out.Accepted, []string{theirs.ID}) || acceptedAt(t, s, mine.ID) != "" {
		t.Fatal(out.Accepted, err)
	}
}

// A creation that fails after the task row (here an invalid routine).
func TestFollowUpAcceptIsAtomicWithTheTask(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	worker := delegate(t, svc, "me", "worker")
	finish(t, s, worker, "succeeded")
	_, _, err := s.Delegate(ctx, task.Delegate{Originator: "me", Key: "bad", Brief: "next", ContextID: worker.ContextID,
		ReferenceTaskIDs: []string{worker.ID}, Routine: &task.RoutineIn{MaxRuns: -1}})
	if err == nil {
		t.Fatal("an invalid routine was admitted")
	}
	if acceptedAt(t, s, worker.ID) != "" {
		t.Fatal("a failed delegation accepted the report")
	}
	if tasks, _, _ := s.List(ctx, task.TaskFilter{Originator: "me"}); len(tasks) != 1 {
		t.Fatal("tasks:", len(tasks))
	}
}

func TestDelegateNamesCutReferences(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	small := delegate(t, svc, "me", "small")
	finish(t, s, small, "succeeded")
	whole, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "whole", Brief: "b", ContextID: small.ContextID,
		ReferenceTaskIDs: []string{small.ID}})
	if err != nil || whole.ReferenceCuts != nil {
		t.Fatal(whole.ReferenceCuts, err)
	}
	review := delegate(t, svc, "me", "review")
	summary := strings.Repeat("x", 20000)
	finishWith(t, s, review, "succeeded", summary)
	in := DelegateRequest{Originator: "me", Key: "fix", Brief: "fix", ContextID: small.ContextID, ReferenceTaskIDs: []string{small.ID, review.ID}}
	fix, err := svc.Delegate(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := s.References(ctx, fix.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := executor.ReferenceCuts(refs)
	if len(fix.ReferenceCuts) != 1 || len(want) != 1 {
		t.Fatalf("cuts = %+v, brief's = %+v", fix.ReferenceCuts, want)
	}
	c := fix.ReferenceCuts[0]
	if c.TaskID != review.ID || c.Bytes != len(summary) || c.Sent != want[0].Sent || c.Sent <= 0 || c.Sent >= executor.MaxReferenceText {
		t.Fatalf("cut = %+v, brief's = %+v", c, want[0])
	}
	if fix.ReferencesWaiting != nil || fix.ReferenceCutsNotRepeated {
		t.Fatalf("first answer = %+v", fix)
	}
}

// A referenced task without a report that may still report, then an
// exact repeat after that report came.
func TestDelegateRepeatDoesNotRecomputeCuts(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	other := delegate(t, svc, "me", "other")
	finish(t, s, other, "succeeded")
	worker := delegate(t, svc, "me", "worker")
	in := DelegateRequest{Originator: "me", Key: "review", Brief: "review", ContextID: other.ContextID, ReferenceTaskIDs: []string{worker.ID}}
	first, err := svc.Delegate(ctx, Agent, in)
	if err != nil || first.ReferenceCuts != nil || !slices.Equal(first.ReferencesWaiting, []string{worker.ID}) || first.ReferenceCutsNotRepeated {
		t.Fatalf("first = %+v, %v", first, err)
	}
	finishWith(t, s, worker, "succeeded", strings.Repeat("x", 20000))
	again, err := svc.Delegate(ctx, Agent, in)
	if err != nil || again.ID != first.ID || again.ReferenceCuts != nil || again.ReferencesWaiting != nil || !again.ReferenceCutsNotRepeated {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	// A failed reference without a report will not report: not waiting.
	failed := delegate(t, svc, "me", "failed")
	finish(t, s, failed, "")
	if _, err := svc.Cancel(ctx, Agent, failed.ID, CancelRequest{Originator: "me", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	ended, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "ended", Brief: "b", ContextID: other.ContextID, ReferenceTaskIDs: []string{failed.ID}})
	if err != nil || ended.ReferencesWaiting != nil {
		t.Fatalf("ended = %+v, %v", ended, err)
	}
}

// A re-review delegated with the previous round's reference while the
// worker's fix task is open in the workspace: the answer names the fix
// task. One that references the fix task, a repeat, and one that starts
// now have no notice; nor does the reviewer's own open task.
func TestDelegateNamesNewerOpenTask(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	work := delegate(t, svc, "me", "work")
	finish(t, s, work, "succeeded")
	review, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "review", Profile: "fake", Brief: "review", Cwd: work.Workspace.Path,
		Workspace: work.Workspace.ID, Name: "reviewer", Start: task.StartWorkspaceIdle, ReferenceTaskIDs: []string{work.ID}})
	if err != nil || review.NewerTask != nil {
		t.Fatalf("first review = %+v, %v", review.NewerTask, err)
	}
	finish(t, s, review, "succeeded")
	fix, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "fix", Brief: "fix", ContextID: work.ContextID, ReferenceTaskIDs: []string{review.ID}})
	if err != nil || fix.NewerTask != nil {
		t.Fatalf("fix = %+v, %v", fix.NewerTask, err)
	}
	stale := DelegateRequest{Originator: "me", Key: "stale", Brief: "re-review", ContextID: review.ContextID, Start: task.StartWorkspaceIdle,
		ReferenceTaskIDs: []string{work.ID, review.ID}}
	got, err := svc.Delegate(ctx, Agent, stale)
	if err != nil || got.NewerTask == nil || *got.NewerTask != (NewerTask{TaskID: fix.ID, State: task.Submitted}) {
		t.Fatalf("stale = %+v, %v", got.NewerTask, err)
	}
	want := "To review " + fix.ID + " (submitted in this workspace, newer than every task you reference), cancel " +
		got.ID + " and delegate again with " + fix.ID + " in referenceTaskIds"
	if l := NewerTaskLine(got, "with %s in referenceTaskIds"); l != want {
		t.Fatalf("line = %q", l)
	}
	if again, err := svc.Delegate(ctx, Agent, stale); err != nil || again.ID != got.ID || again.NewerTask != nil {
		t.Fatalf("repeat = %+v, %v", again, err)
	}
	if _, err := svc.Cancel(ctx, Agent, got.ID, CancelRequest{Originator: "me", Reason: "stale"}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []DelegateRequest{
		{Originator: "me", Key: "current", Brief: "re-review", ContextID: review.ContextID, Start: task.StartWorkspaceIdle, ReferenceTaskIDs: []string{fix.ID}},
		{Originator: "me", Key: "now", Brief: "look", ContextID: review.ContextID, ReferenceTaskIDs: []string{review.ID}},
	} {
		if out, err := svc.Delegate(ctx, Agent, in); err != nil || out.NewerTask != nil {
			t.Fatalf("%s = %+v, %v", in.Key, out.NewerTask, err)
		}
	}
}

// Two identical delegates both miss the early lookup. A git shim on PATH
// holds the late request in workspace resolution, after its early
// lookup, until the first answered.
func TestKeyedRepeatThatLosesCommitRace(t *testing.T) {
	// Serial: it sets the environment (t.Setenv).
	for _, key := range []string{"", "same-key"} {
		t.Run("key="+key, func(t *testing.T) {
			svc, s := open(t)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			worker := delegate(t, svc, "me", "worker")
			gate, bin := t.TempDir(), t.TempDir()
			real, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			// The first git call marks ready and waits (at most 15 s) for
			// release; later calls run git at once.
			script := fmt.Sprintf("#!/bin/sh\nif /bin/mkdir %q 2>/dev/null; then\n : > %q\n i=0\n while [ ! -e %q ] && [ \"$i\" -lt 1500 ]; do i=$((i+1)); /bin/sleep 0.01; done\nfi\nexec %q \"$@\"\n",
				filepath.Join(gate, "once"), filepath.Join(gate, "ready"), filepath.Join(gate, "release"), real)
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			release := func() { os.WriteFile(filepath.Join(gate, "release"), nil, 0o600) }
			defer release()
			in := DelegateRequest{Originator: "me", Key: key, Brief: "review", Profile: "fake", Cwd: t.TempDir(), Worktree: new(bool), ReferenceTaskIDs: []string{worker.ID}}
			type answer struct {
				t   Task
				err error
			}
			late := make(chan answer, 1)
			go func() {
				out, err := svc.Delegate(ctx, Agent, in)
				late <- answer{out, err}
			}()
			for {
				if _, err := os.Stat(filepath.Join(gate, "ready")); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("the late request did not reach workspace resolution")
				case <-time.After(5 * time.Millisecond):
				}
			}
			first, err := svc.Delegate(ctx, Agent, in)
			if err != nil || first.ReferenceCuts != nil || first.ReferenceCutsNotRepeated || !slices.Equal(first.ReferencesWaiting, []string{worker.ID}) {
				t.Fatalf("first = %+v, %v", first, err)
			}
			finishWith(t, s, worker, "succeeded", strings.Repeat("x", 20000))
			release()
			var last answer
			select {
			case last = <-late:
			case <-ctx.Done():
				t.Fatal("the late request did not end")
			}
			if last.err != nil || last.t.ID != first.ID || last.t.ReferenceCuts != nil || last.t.ReferencesWaiting != nil || !last.t.ReferenceCutsNotRepeated ||
				last.t.Deduplicated != (key == "") {
				t.Fatalf("late = %+v, %v", last.t, last.err)
			}
		})
	}
}
