package executor_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A watcher keeps watch with ScheduleWakeup: its cycles run inside its one
// attempt, its findings are sends to its originator, and task_done ends it.
// The fake adapter's fake:watch runs the cycles (acptest/wakes.go).

// watchLead registers a Claude Code originator with a roster handle, the
// target of a watcher's sends, and makes it the env's originator.
func (e *env) watchLead() (func(*service.DelegateRequest), string) {
	e.t.Helper()
	const orig = "claude:lead"
	e.orig = orig
	if _, err := e.store.RegisterWaiter(e.ctx, orig, "wtr_lead",
		&task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "lead", Cwd: e.work, Repository: e.work}); err != nil {
		e.t.Fatal(err)
	}
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, x := range list {
		if x.Kind != task.KindExecutor && x.Originator == orig {
			return func(d *service.DelegateRequest) { d.Originator = orig }, x.Handle
		}
	}
	e.t.Fatal("no handle for the originator")
	return nil, ""
}

// refusedSend waits for the sibling notice that refuses a send of tk with
// the given text.
func (e *env) refusedSend(tk service.Task, text string) service.Notice {
	e.t.Helper()
	var refused service.Notice
	e.wait(tk, "the refused send", func(service.TaskDetail) bool {
		for _, n := range e.noticesOf(tk, task.NoticeSibling) {
			if strings.Contains(n.Detail, "Its text: "+text) {
				refused = n
				return true
			}
		}
		return false
	})
	return refused
}

// Three cycles, two sends, one task_done, then a send after task_done.
func TestWatcherSendsListedUnderTheTask(t *testing.T) {
	e := newProviderEnv(t, "claude")
	lead, to := e.watchLead()
	tk := e.delegate("fake:wakeup=600 fake:watch=3 fake:watch-to="+to, lead)
	first := e.wait(tk, "the wait", waiting)
	for i := 1; i <= 2; i++ {
		e.cycle()
		e.wait(tk, "the next send", func(d service.TaskDetail) bool { return len(d.Sends) == i && waiting(d) })
	}
	e.cycle()
	e.wait(tk, "the report", state(task.Completed))
	// The send after task_done: the host refuses it before it journals
	// anything, so the ledger never sees it.
	var log string
	e.wait(tk, "the refused send", func(service.TaskDetail) bool {
		b, _ := os.ReadFile(filepath.Join(e.agent, "sends.log"))
		log = string(b)
		return strings.Count(log, "\n") == 3
	})
	if last := strings.Split(strings.TrimSpace(log), "\n")[2]; !strings.Contains(last, "its last turn is not idle") {
		t.Fatalf("the send after task_done = %q", last)
	}
	d := e.task(tk.ID)
	if len(d.Attempts) != 1 || d.SendCount != 2 || len(d.Sends) != 2 {
		t.Fatalf("attempts %d, sends %d of %d: %+v", len(d.Attempts), len(d.Sends), d.SendCount, d.Sends)
	}
	for i, v := range d.Sends {
		if v.Text != []string{"finding 1", "finding 2"}[i] || v.AttemptID != first.AttemptID || v.To != to || v.Sibling ||
			v.MessageID == "" || v.At == "" || v.State == "" {
			t.Fatalf("send %d = %+v", i, v)
		}
	}
	// The peer messages are the ones the originator was told of.
	var told []string
	for _, n := range e.notices() {
		if n.Kind == task.NoticeMessage && n.Message != nil {
			told = append(told, n.Message.MessageID)
		}
	}
	if strings.Join(told, " ") != d.Sends[0].MessageID+" "+d.Sends[1].MessageID {
		t.Fatalf("message notices %v, sends %+v", told, d.Sends)
	}
	page, err := e.svc.Watch(e.ctx, service.Agent, service.WatchRequest{Originator: e.orig, TaskID: tk.ID})
	if err != nil || page.Snapshot == nil || len(page.Snapshot.Tasks) != 1 {
		t.Fatalf("watch = %+v %v", page, err)
	}
	if w := page.Snapshot.Tasks[0]; w.SendCount != 2 || len(w.Sends) != 2 || w.Sends[1].MessageID != d.Sends[1].MessageID || w.Sends[1].Text != "finding 2" {
		t.Fatalf("watch sends = %d %+v", w.SendCount, w.Sends)
	}
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	shown := -1
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, ag := range w.Agents {
				for _, x := range ag.Tasks {
					if x.TaskID == tk.ID {
						shown = x.Sends
					}
				}
			}
		}
	}
	if shown != 2 {
		t.Fatalf("snapshot sends = %d", shown)
	}
}

// Today's behavior, documented. A cancel of a watcher that waits for its
// wakeup ends the task in the ledger at once; it does not stop the wakeup.
// The next cycle runs outside every cancel control: it checks, its send is
// refused, and it schedules the next wakeup, which the session still holds.
func TestCancelOfAWaitingWatcherLeavesItsWakeup(t *testing.T) {
	e := newProviderEnv(t, "claude")
	lead, to := e.watchLead()
	tk := e.delegate("fake:wakeup=600 fake:watch=2 fake:watch-to="+to, lead)
	e.wait(tk, "the wait", waiting)
	c, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: e.orig, Reason: "stop the watch"})
	if err != nil || c.State != task.Canceled {
		t.Fatalf("cancel = %+v %v", c, err)
	}
	e.cycle()
	refused := e.refusedSend(tk, "finding 1")
	if !strings.Contains(refused.Detail, "the sending task is canceled") {
		t.Fatalf("refusal = %q", refused.Detail)
	}
	db, err := testenv.OpenLedgerReadOnly(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var wakes string
	e.wait(tk, "the next wakeup", func(service.TaskDetail) bool {
		var raw sql.NullString
		if err := db.QueryRow(`SELECT wakes FROM sessions WHERE context_id=?`, tk.ContextID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		wakes = raw.String
		return strings.Contains(wakes, "fake watch")
	})
	d := e.task(tk.ID)
	if d.State != task.Canceled || len(d.Sends) != 0 || len(d.Attempts) != 1 || !strings.Contains(strings.Join(d.Activity, "\n"), "check 1") {
		t.Fatalf("task = %s, sends %+v, attempts %d, activity %q", d.State, d.Sends, len(d.Attempts), d.Activity)
	}
	if n := e.noticesOf(tk, task.NoticeMessage); len(n) != 0 {
		t.Fatalf("message notices = %+v", n)
	}
}
