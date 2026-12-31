package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// duringObserve runs during once inside the next observation pass.
type duringObserve struct {
	pullFake
	during *func()
}

func (p duringObserve) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	if f := *p.during; f != nil {
		*p.during = nil
		f()
	}
	return p.pullFake.Observe(ctx, pass, targets, activity)
}

func holdersFixture(t *testing.T) (*Service, *task.Store, *sql.DB, duringObserve) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	p := duringObserve{pullFake: pullFake{names: &sync.Map{}}, during: new(func())}
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	db, err := testenv.OpenLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(store, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), reg), store, db, p
}

// release ends a pull session's waiter and sets its release stamp.
func release(t *testing.T, store *task.Store, db *sql.DB, native, stamp string) {
	t.Helper()
	if ok, err := store.ReleaseWaiter(t.Context(), "pull:"+native, "w"+native); err != nil || !ok {
		t.Fatal(native, ok, err)
	}
	if _, err := db.Exec(`UPDATE originators SET released_at=? WHERE id=?`, stamp, "pull:"+native); err != nil {
		t.Fatal(err)
	}
}

// A stopped session past its 24 hours stays shown, stopped, while it holds
// a live peer task; one with only accepted tasks is not shown
// and its tasks add no notCovered; a live task of a forgotten
// session is still counted.
func TestStatusKeepsStoppedHolderOfLiveTask(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, store, db, p := holdersFixture(t)
	names := p.names
	h := peers(t, svc, names, map[string]string{"lead": "lead", "holder": "holder", "done": "done", "forgot": "forgot"})
	delegate := func(to string) Task {
		t.Helper()
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: to, Brief: "work for " + to})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	live := delegate("holder")
	ended := delegate("done")
	if _, err := svc.Report(ctx, Agent, PeerReportRequest{Originator: "pull:done", TaskID: ended.ID, AttemptID: ended.AttemptID, Outcome: "succeeded", Summary: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Accept(ctx, Agent, ended.ID, OriginatorRequest{Originator: "pull:lead"}); err != nil {
		t.Fatal(err)
	}
	forgotten := delegate("forgot")
	old := time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339Nano)
	for _, native := range []string{"holder", "done", "forgot"} {
		release(t, store, db, native, old)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: h["forgot"], Reason: "owner forgot it"}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows, places := statusAgents(st)
	holder, ok := rows[h["holder"]]
	if !ok || holder.Status != task.StatusStopped || holder.Why != StoppedReason || places[h["holder"]].Path != "/" ||
		len(holder.Tasks) != 1 || holder.Tasks[0].TaskID != live.ID {
		t.Fatal("a stopped holder of a live task must stay shown", holder, ok)
	}
	if !holder.Holding || rows[h["lead"]].Holding {
		t.Fatal("only the row kept for its live task is holding", holder, rows[h["lead"]])
	}
	if _, ok := rows[h["done"]]; ok {
		t.Fatal("a stopped session with only accepted tasks is shown past 24 hours")
	}
	if _, ok := rows[h["forgot"]]; ok {
		t.Fatal("a forgotten session is shown")
	}
	if got := strings.Join(st.NotCovered, " "); !strings.Contains(got, "1 tasks are not shown because their agent is not in this snapshot.") {
		t.Fatal("only the forgotten session's live task "+forgotten.ID+" is counted", st.NotCovered)
	}
	if st.TasksLeftOut != 1 || st.Complete {
		t.Fatal("the typed count of tasks left out, and not complete", st.TasksLeftOut, st.Complete)
	}
	// After its last live task ends, the 24 hours apply again.
	if _, err := svc.Cancel(ctx, Agent, live.ID, CancelRequest{Originator: "pull:lead", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if st, err = svc.Status(ctx, Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := statusAgents(st); rows[h["holder"]].Handle != "" {
		t.Fatal("a stopped session with no live task is shown past 24 hours", rows)
	}
	if got := strings.Join(st.NotCovered, " "); !strings.Contains(got, "1 tasks are not shown") {
		t.Fatal(st.NotCovered)
	}
}

// The holders are read apart from the task window: a stopped holder whose
// only live task is past the window stays shown, and the task is counted
// in the window's cut text.
func TestStatusKeepsHolderPastTheTaskWindow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, store, db, p := holdersFixture(t)
	h := peers(t, svc, p.names, map[string]string{"lead": "lead", "holder": "holder", "other": "other"})
	held, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["holder"], Brief: "held"})
	if err != nil {
		t.Fatal(err)
	}
	newer, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["other"], Brief: "newer"})
	if err != nil {
		t.Fatal(err)
	}
	release(t, store, db, "holder", time.Now().Add(-25*time.Hour).UTC().Format(time.RFC3339Nano))
	// Within the window nothing is left out: the snapshot is complete.
	if st, err := svc.Status(ctx, Owner, StatusRequest{}); err != nil || !st.Complete || st.TasksLeftOut != 0 {
		t.Fatal("a snapshot with nothing left out is complete", st.Complete, st.TasksLeftOut, err)
	}
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
SELECT 'task_fill_'||i,?,'pull:lead','fill-'||i,'','fake','/','fill','working','2000','2000' FROM n`, task.MaxStatusTasks-1, newer.ContextID); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := statusAgents(st)
	if a, ok := rows[h["holder"]]; !ok || a.Status != task.StatusStopped || len(a.Tasks) != 0 {
		t.Fatal("the holder of a task past the window must stay shown", a, ok)
	}
	if got := fmt.Sprint(st.NotCovered); !strings.Contains(got, "1 more tasks are left out") || strings.Contains(got, "not shown because") {
		t.Fatal("task "+held.ID+" is counted by the cut only", st.NotCovered)
	}
	if st.TasksLeftOut != 1 || st.Complete {
		t.Fatal("the typed count of tasks left out, and not complete", st.TasksLeftOut, st.Complete)
	}
}

// A report committed during observation is in one snapshot whole: the task
// page is read after observation, as the attention counts are.
func TestStatusReadsTasksAfterObservation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, _, p := holdersFixture(t)
	h := peers(t, svc, p.names, map[string]string{"lead": "lead", "holder": "holder"})
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["holder"], Brief: "work"})
	if err != nil {
		t.Fatal(err)
	}
	var reportErr error
	*p.during = func() {
		_, reportErr = svc.Report(ctx, Agent, PeerReportRequest{Originator: "pull:holder", TaskID: tk.ID, AttemptID: tk.AttemptID, Outcome: "succeeded", Summary: "done"})
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || reportErr != nil || *p.during != nil {
		t.Fatal(err, reportErr)
	}
	rows, _ := statusAgents(st)
	if st.Attention.Delivered != 1 || len(rows[h["holder"]].Tasks) != 1 || rows[h["holder"]].Tasks[0].State != task.Completed {
		t.Fatal("the snapshot disagrees with itself", st.Attention, rows[h["holder"]])
	}
}

// The live-holder exception needs end evidence that parses, as the 24 hours
// do; an empty or malformed release stamp is no end evidence.
func TestStatusHolderNeedsReleaseEvidence(t *testing.T) {
	t.Parallel()
	for _, stamp := range []string{"", "2000-malformed", time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339Nano)} {
		ctx := t.Context()
		svc, store, db, p := holdersFixture(t)
		h := peers(t, svc, p.names, map[string]string{"lead": "lead", "holder": "holder"})
		if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: h["holder"], Brief: "work"}); err != nil {
			t.Fatal(err)
		}
		release(t, store, db, "holder", stamp)
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := statusAgents(st)
		if _, shown := rows[h["holder"]]; shown != (stamp != "" && stamp != "2000-malformed") {
			t.Fatal(stamp, shown)
		}
	}
}

// A session that discovery adds while a status is built can push the
// roster past its cap: the cap of the final read decides, so the first
// snapshot that leaves the oldest session out already says so (not
// complete, the cap's notice) with no task cut.
func TestStatusRosterCapCrossedByDiscovery(t *testing.T) {
	t.Parallel()
	push := pushFake{hosted: map[string][]string{}, seen: map[string]harness.Observation{}}
	svc, store := openRoster(t, push)
	ctx := t.Context()
	const addr = `{"home":"h"}`
	for i := range task.MaxRoster {
		name := fmt.Sprintf("p%03d", i)
		push.seen[name] = harness.Observation{Status: task.StatusIdle}
		if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "push:" + name, Address: json.RawMessage(addr)}); err != nil {
			t.Fatal(i, err)
		}
	}
	oldest, err := store.AgentsOf(ctx, "push:p000")
	if err != nil || len(oldest) != 1 {
		t.Fatal(oldest, err)
	}
	notice := func(st Status) bool {
		return strings.Contains(strings.Join(st.NotCovered, " "), "more than 500 agents")
	}
	for _, phase := range []string{"at the cap", "discovered", "next"} {
		if phase == "discovered" {
			push.hosted[addr] = []string{"p500"}
			push.seen["p500"] = harness.Observation{Status: task.StatusIdle}
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := statusAgents(st)
		_, shown := rows[oldest[0].Handle]
		cut := phase != "at the cap"
		if st.TasksLeftOut != 0 || shown == cut || st.Complete == cut || notice(st) != cut {
			t.Fatalf("%s: oldest shown %v, tasks left out %d, complete %v, notice %v", phase, shown, st.TasksLeftOut, st.Complete, notice(st))
		}
	}
}
