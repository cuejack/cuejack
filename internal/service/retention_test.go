package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"

	"github.com/cuejack/cuejack/internal/task"
)

func TestActivityRetentionRunAndViews(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.lines("step", 3)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
	handle := executorHandle(t, s, tk.ContextID)
	if _, err := s.CloseContext(ctx, "o", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	stated(t, activityReaders(t, svc, tk, handle), "", false)
	conv := readConv(t, svc, ConversationRequest{Handle: handle})
	// Closed less than 7 days before (the default): kept.
	if run, err := svc.DeleteOldActivity(ctx, time.Now().AddDate(0, 0, 6)); run.Period.Lines != 0 || run.Budget.Lines != 0 || run.Kept.Lines == 0 || err != nil {
		t.Fatalf("6 days later = %+v %v", run, err)
	}
	// 0 keeps it forever.
	settings, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if settings, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, ActivityRetentionDays: &zero}); err != nil {
		t.Fatal(err)
	}
	if run, err := svc.DeleteOldActivity(ctx, time.Now().AddDate(10, 0, 0)); run.Period.Lines != 0 || err != nil {
		t.Fatalf("forever = %+v %v", run, err)
	}
	for _, bad := range []int{-1, MaxActivityRetentionDays + 1} {
		if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, ActivityRetentionDays: &bad}); CodeOf(err) != InvalidArgument {
			t.Fatalf("%d days: %v", bad, err)
		}
	}
	seven := 7
	if _, err := svc.UpdateSettings(ctx, Agent, SettingsPatch{Revision: &settings.Revision, ActivityRetentionDays: &seven}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent sets retention: %v", err)
	}
	if settings, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, ActivityRetentionDays: &seven}); err != nil || settings.ActivityRetention() != 7 {
		t.Fatalf("7 days: %+v %v", settings, err)
	}
	if run, err := svc.DeleteOldActivity(ctx, time.Now().AddDate(0, 0, 8)); run.Period.Lines == 0 || run.Period.Bytes == 0 || run.Kept.Lines != 0 || err != nil {
		t.Fatalf("8 days later = %+v %v", run, err)
	}
	cut, err := s.ActivityDeletedAt(ctx, task.Scope{TaskID: tk.ID})
	if err != nil || len(cut.At) < 10 || cut.By != task.DeletedByPeriod || cut.Remains {
		t.Fatalf("cut %+v %v", cut, err)
	}
	want := "The activity of this closed work was deleted on " + cut.At[:10] + "."
	stated(t, activityReaders(t, svc, tk, handle), want, false)
	// The executor's conversation on a live read with the cursor from
	// before the cut: a fresh tail with the item, in
	// place of the items the reader holds, then nothing more.
	live := readConv(t, svc, ConversationRequest{Handle: handle, After: conv.After})
	if !live.Tail || !live.Reset || len(live.Items) != 1 || live.Items[0].Kind != KindActivityDeleted || live.Items[0].Text != want {
		t.Fatalf("conversation live read after: %+v", live)
	}
	if again := readConv(t, svc, ConversationRequest{Handle: handle, After: live.After}); again.Tail || len(again.Items) != 0 {
		t.Fatalf("the cut is given a second time: %+v", again)
	}
}

func TestActivityRetentionRunsAfterSettingChange(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx, cancel := context.WithCancel(context.Background())
	runs := make(chan error, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.RunActivityRetention(ctx, func(_ RetentionRun, err error) { runs <- err })
	}()
	defer func() { cancel(); <-done }()
	wait := func(what string) {
		t.Helper()
		select {
		case err := <-runs:
			if err != nil {
				t.Fatal(what, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no run", what)
		}
	}
	wait("at the start")
	settings, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	seven := 7
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, ActivityRetentionDays: &seven}); err != nil {
		t.Fatal(err)
	}
	wait("after the change")
}

// Compact is the owner's only, gives back the space of deleted lines, and
// leaves the ledger readable. (With nothing deleted, a rebuild can take a
// page more.)
func TestCompactIsOwnerOnly(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	ses.lines("step", 1000)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
	if _, err := s.CloseContext(ctx, "o", tk.ContextID); err != nil {
		t.Fatal(err)
	}
	if n, _, err := s.DeleteOldActivity(ctx, task.Stamp(time.Now().Add(time.Hour)), 1000); err != nil || n == 0 {
		t.Fatal(n, err)
	}
	if _, err := svc.Compact(ctx, Agent); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent compact: %v", err)
	}
	out, err := svc.Compact(ctx, Owner)
	if err != nil || out.Before <= 0 || out.After <= 0 || out.After >= out.Before {
		t.Fatalf("compact = %+v %v", out, err)
	}
	if _, err := svc.Settings(ctx, Owner); err != nil {
		t.Fatal(err)
	}
}

func TestActivityBudgetRunAndViews(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	handles := map[string]string{}
	closed := func(key string, lines int) Task {
		tk := delegate(t, svc, "o", key)
		ses := started(t, s, tk)
		ses.lines("step", lines)
		ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}})
		handles[tk.ID] = executorHandle(t, s, tk.ContextID)
		if _, err := s.CloseContext(ctx, "o", tk.ContextID); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	first, second := closed("first", 4), closed("second", 4)
	if h, err := svc.Runtime(ctx, Owner); err != nil || !h.Ledger.Measured.IsZero() || !h.Ledger.LastCut.IsZero() || h.Ledger.RetentionDays != 7 ||
		h.Ledger.BudgetBytes != task.ActivityBudget || h.Ledger.FileBytes == 0 {
		t.Fatalf("ledger health before a run = %+v %v", h.Ledger, err)
	}
	// Within the budget and the period: a run deletes nothing.
	run, err := svc.DeleteOldActivity(ctx, time.Now())
	if err != nil || run.Period.Lines != 0 || run.Budget.Lines != 0 || run.OverBudget || run.Kept.Bytes == 0 || RetentionLine(run) != "" {
		t.Fatalf("run within the budget = %+v %v", run, err)
	}
	// One byte over: the first closed context goes, the second stays.
	svc.SetActivityBudgetForTest(run.Kept.Bytes - 1)
	before := run.Kept
	if run, err = svc.DeleteOldActivity(ctx, time.Now()); err != nil || run.Period.Lines != 0 || run.Budget.Lines == 0 || run.OverBudget ||
		run.Kept.Bytes != before.Bytes-run.Budget.Bytes || run.Kept.Lines != before.Lines-int64(run.Budget.Lines) || RetentionLine(run) == "" {
		t.Fatalf("run over the budget = %+v %v", run, err)
	}
	cut, err := s.ActivityDeletedAt(ctx, task.Scope{TaskID: first.ID})
	if err != nil || cut.By != task.DeletedByBudget {
		t.Fatalf("cut = %+v %v", cut, err)
	}
	want := "The activity of this closed work was deleted on " + cut.At[:10] + ": the ledger was over its limit for kept activity."
	stated(t, activityReaders(t, svc, first, handles[first.ID]), want, false)
	stated(t, activityReaders(t, svc, second, handles[second.ID]), "", false)
	if d, err := svc.Task(ctx, Owner, first.ID, TaskQuery{Activity: 20}); err != nil || d.Report == nil || d.DeletedActivity == nil || d.DeletedActivity.By != task.DeletedByBudget {
		t.Fatalf("task of the cut context = %+v %v", d, err)
	}
	h, err := svc.Runtime(ctx, Owner)
	if err != nil || h.Ledger.KeptBytes != run.Kept.Bytes || h.Ledger.KeptLines != run.Kept.Lines || h.Ledger.Measured.IsZero() ||
		task.Stamp(h.Ledger.LastCut) != cut.At || h.Ledger.BudgetBytes != before.Bytes-1 || h.Ledger.OverBudget {
		t.Fatalf("ledger health after the run = %+v %v", h.Ledger, err)
	}
	// A deletion that stopped after its first batch: the oldest lines are
	// gone, the newest are shown, and the view says so.
	if n, more, err := s.DeleteOldActivity(ctx, task.ActivityCutoff(7, time.Now().AddDate(0, 0, 8)), 2); n != 2 || !more || err != nil {
		t.Fatalf("first batch = %d %t %v", n, more, err)
	}
	part, err := s.ActivityDeletedAt(ctx, task.Scope{TaskID: second.ID})
	if err != nil || !part.Remains {
		t.Fatalf("partial cut = %+v %v", part, err)
	}
	earlier := "Earlier activity of this closed work was deleted on " + part.At[:10] + "."
	stated(t, activityReaders(t, svc, second, handles[second.ID]), earlier, true)
	// Open work alone over the budget: nothing of it goes, and the run says so.
	open := delegate(t, svc, "o", "open")
	started(t, s, open).lines("step", 3)
	svc.SetActivityBudgetForTest(0)
	if run, err = svc.DeleteOldActivity(ctx, time.Now()); err != nil || !run.OverBudget || run.Kept.Lines == 0 {
		t.Fatalf("run with open work over the budget = %+v %v", run, err)
	}
	if d, err := svc.Task(ctx, Owner, open.ID, TaskQuery{Activity: 20}); err != nil || len(d.Activity) == 0 || d.DeletedActivity != nil {
		t.Fatalf("open task = %+v %v", d, err)
	}
	if h, err := svc.Runtime(ctx, Owner); err != nil || !h.Ledger.OverBudget {
		t.Fatalf("ledger health over the budget = %+v %v", h.Ledger, err)
	}
}

// A cursor of work that was never cut stays good.
func TestWatchCursorStatesARetentionCut(t *testing.T) {
	t.Parallel()
	for _, batch := range []int{2, 1000} {
		t.Run(fmt.Sprint(batch), func(t *testing.T) {
			t.Parallel()
			svc, store := open(t)
			ctx := context.Background()
			tk := delegate(t, svc, "o", "watch-cut")
			ses := started(t, store, tk)
			ses.lines("keep", 5)
			ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "kept report"}})
			if _, err := store.CloseContext(ctx, "o", tk.ContextID); err != nil {
				t.Fatal(err)
			}
			watch := func(cursor string) WatchPage {
				t.Helper()
				page, err := svc.Watch(ctx, Agent, WatchRequest{Originator: "o", TaskID: tk.ID, Cursor: cursor})
				if err != nil {
					t.Fatal(err)
				}
				return page
			}
			before := watch("")
			if same := watch(before.Cursor); same.Snapshot != nil || same.Cursor != before.Cursor || len(same.Lines) != 0 {
				t.Fatalf("a cursor of work that was not cut = %+v", same)
			}
			if _, _, err := store.DeleteOldActivity(ctx, task.ActivityCutoff(7, time.Now().AddDate(0, 0, 8)), batch); err != nil {
				t.Fatal(err)
			}
			fresh, after := watch(""), watch(before.Cursor)
			if fresh.Snapshot == nil || len(fresh.Snapshot.Lines) == 0 || fresh.Snapshot.Lines[0].Deleted == nil {
				t.Fatalf("no cut: %+v", fresh)
			}
			if (batch == 2) != (len(fresh.Snapshot.Lines) > 1) {
				t.Fatalf("batch %d left %d lines", batch, len(fresh.Snapshot.Lines)-1)
			}
			if after.Snapshot == nil || after.Reset || after.Cursor != fresh.Cursor || after.Cursor == before.Cursor ||
				after.Snapshot.Lines[0].Deleted == nil || fmt.Sprint(texts(after.Snapshot.Lines)) != fmt.Sprint(texts(fresh.Snapshot.Lines)) {
				t.Fatalf("the continued watch = %+v, a new watch = %+v", after, fresh)
			}
			if again := watch(after.Cursor); again.Snapshot != nil || again.Cursor != after.Cursor || len(again.Lines) != 0 {
				t.Fatalf("the cut is stated a second time: %+v", again)
			}
		})
	}
}

// activityReaders reads the activity of closed task tk in every read form of
// the service and returns each form's stream as texts. It checks the type of
// the retention cut's item where the form has one.
func activityReaders(t *testing.T, svc *Service, tk Task, handle string) map[string][]string {
	t.Helper()
	ctx := context.Background()
	out := map[string][]string{}
	detail := func(name string, role Role, q TaskQuery) TaskDetail {
		t.Helper()
		d, err := svc.Task(ctx, role, tk.ID, q)
		if err != nil {
			t.Fatal(name, err)
		}
		out[name] = d.Activity
		if stated := len(d.Activity) > 0 && strings.Contains(d.Activity[0], "was deleted on "); stated != (d.DeletedActivity != nil) {
			t.Fatalf("%s: activity %q, deletedActivity %+v", name, d.Activity, d.DeletedActivity)
		}
		return d
	}
	owner := detail("task read, owner", Owner, TaskQuery{Activity: 20})
	detail("task read, originator", Agent, TaskQuery{Originator: "o", Activity: 20})
	// What a paired machine gets of the task and shows of it.
	wire, err := fitTask(federation.Task{TaskID: tk.ID, ContextID: tk.ContextID, Version: 1}, owner)
	if err != nil {
		t.Fatal(err)
	}
	remote := remoteDetail(task.RemoteTask{Detail: wire.Detail}, "synthetic peer", new(bool))
	out["task read, paired machine"] = remote.Activity
	if (remote.DeletedActivity == nil) != (owner.DeletedActivity == nil) {
		t.Fatalf("paired machine: deletedActivity %+v, here %+v", remote.DeletedActivity, owner.DeletedActivity)
	}
	lines := func(name string, list []WatchLine, full bool) {
		t.Helper()
		out[name] = texts(list)
		for i, l := range list {
			if (l.Deleted != nil) != (i == 0 && strings.Contains(l.Text, "was deleted on ")) {
				t.Fatalf("%s: line %d = %+v", name, i, l)
			}
			if full && (l.Entry == nil || (l.Entry.Kind == KindActivityDeleted) != (l.Deleted != nil) || (l.Deleted != nil && l.Entry.Text != l.Text)) {
				t.Fatalf("%s: full line %d = %+v", name, i, l)
			}
		}
	}
	for name, in := range map[string]WatchRequest{
		"watch, task":          {Originator: "o", TaskID: tk.ID},
		"watch, context":       {Originator: "o", ContextID: tk.ContextID},
		"watch, task, full":    {Originator: "o", TaskID: tk.ID, Full: true},
		"watch, context, full": {Originator: "o", ContextID: tk.ContextID, Full: true},
	} {
		w, err := svc.Watch(ctx, Agent, in)
		if err != nil || w.Snapshot == nil {
			t.Fatal(name, err)
		}
		lines(name, w.Snapshot.Lines, in.Full)
	}
	a, err := svc.Agent(ctx, Owner, AgentRequest{Agent: handle})
	if err != nil || a.Activity == nil {
		t.Fatalf("agent view: %+v %v", a, err)
	}
	lines("agent view", a.Activity.Lines, false)
	conv := readConv(t, svc, ConversationRequest{Handle: handle})
	out["conversation"] = []string{}
	for i, it := range conv.Items {
		// A user item is Cuejack's prompt, not activity the retention keeps.
		if it.Kind == "user" {
			continue
		}
		out["conversation"] = append(out["conversation"], it.Text)
		if cut := it.Kind == KindActivityDeleted; cut != (it.Deleted != nil) || (cut && (i != 0 || it.ID == "")) {
			t.Fatalf("conversation item %d = %+v", i, it)
		}
	}
	return out
}

// stated checks that every read form's stream starts with the cut's
// statement, alone or (rest) before the lines that remain; with "" that no
// form has a statement and each has lines.
func stated(t *testing.T, streams map[string][]string, want string, rest bool) {
	t.Helper()
	for name, s := range streams {
		switch {
		case want == "":
			if len(s) == 0 || strings.Contains(strings.Join(s, "\n"), "was deleted on ") {
				t.Errorf("%s, no cut: %q", name, s)
			}
		case len(s) == 0 || s[0] != want || (len(s) > 1) != rest || strings.Count(strings.Join(s, "\n"), "was deleted on ") != 1:
			t.Errorf("%s: %q, want %q first (lines after it: %v)", name, s, want, rest)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

func TestBoundedTaskAnswerKeepsTheRetentionCut(t *testing.T) {
	t.Parallel()
	for name, brief := range map[string]string{"a brief that fits": "brief", "a brief over the bound": strings.Repeat("\x01", 256<<10)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, s := open(t)
			ctx := context.Background()
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Key: "cut", Profile: "fake", Cwd: t.TempDir(), Brief: brief, Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			ses := started(t, s, tk)
			ses.lines("keep", 3)
			ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "kept result"}})
			if _, err := s.CloseContext(ctx, "o", tk.ContextID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.DeleteOldActivity(ctx, task.ActivityCutoff(7, time.Now().AddDate(0, 0, 8)), 1000); err != nil {
				t.Fatal(err)
			}
			d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o", Activity: 20})
			if err != nil || d.DeletedActivity == nil || len(d.Activity) != 1 {
				t.Fatalf("the task here = %q %+v %v", d.Activity, d.DeletedActivity, err)
			}
			wire, err := fitTask(federation.Task{TaskID: tk.ID, ContextID: tk.ContextID, Version: 1}, d)
			if err != nil || len(wire.Detail) > detailBytes {
				t.Fatalf("the answer's detail is %d bytes, bound %d: %v", len(wire.Detail), detailBytes, err)
			}
			remote := remoteDetail(task.RemoteTask{Detail: wire.Detail}, "synthetic peer", new(bool))
			if remote.Cut != (len(brief) > 1000) {
				t.Fatalf("cut = %v for a brief of %d bytes", remote.Cut, len(brief))
			}
			if remote.DeletedActivity == nil || *remote.DeletedActivity != *d.DeletedActivity || len(remote.Activity) != 1 || remote.Activity[0] != d.Activity[0] ||
				remote.Report == nil || remote.Report.Summary != "kept result" {
				t.Fatalf("the paired machine's view = activity %q, deletedActivity %+v, report %+v", remote.Activity, remote.DeletedActivity, remote.Report)
			}
		})
	}
}
