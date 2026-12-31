package delivery

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// peerTask delegates a task from thread-2 to this test's push session.
func (e *env) peerTask(key string) task.Task {
	e.t.Helper()
	me, _ := e.peers()
	tk, _, err := e.store.Delegate(e.ctx, task.Delegate{Originator: "fake:thread-2", Key: key, Brief: "do " + key, To: me, Assignee: me})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

func (e *env) task(id string) task.Task {
	e.t.Helper()
	t, err := e.store.Get(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

// A peer task pushed with an unknown send outcome is never sent again; the
// receipt check that finds nothing makes it wait for the owner.
func TestPeerUnknownDeliveryWaitsForTheOwner(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.sendErr, p.record = errors.New("connection lost"), false })
	tk := e.peerTask("k")
	e.until("owner resolution", func() bool { return e.task(tk.ID).Reason == task.ReasonOwnerResolution })
	time.Sleep(50 * time.Millisecond)
	if n := len(e.p.sends()); n != 1 {
		t.Fatalf("sent %d times", n)
	}
	if !strings.Contains(e.p.sends()[0].Text, "Task "+tk.ID+" (attempt "+tk.AttemptID+") from agent") {
		t.Fatal(e.p.sends()[0].Text)
	}
}

// A confirmed receipt binds the attempt to the turn that holds it, and the
// task works; when the session reads that turn as no longer in progress,
// the task waits with no-report.
func TestPeerReceiptBindsTheTurn(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.receiptTurn = "turn-1"; p.turn = "turn-1" })
	tk := e.peerTask("k")
	e.until("working", func() bool { return e.task(tk.ID).State == task.Working })
	atts, _ := e.store.Attempts(e.ctx, tk.ID)
	if len(atts) != 1 || atts[0].TurnID != "turn-1" || atts[0].Delivery != task.PeerDelivered {
		t.Fatal(atts)
	}
	e.p.set(func(p *fakePlugin) { p.turn, p.statuses = "", map[string]string{"turn-1": "completed"} })
	e.until("no-report", func() bool { return e.task(tk.ID).Reason == task.ReasonNoReport })
}

// Many peer tasks bound to one running turn and a slow session: the turn
// watch reads the session once per pass, after the delivery and on a
// budget of its own, so a new task still goes out.
func TestPeerTurnWatchNeverStarvesDelivery(t *testing.T) {
	t.Parallel()
	e := start(t, true)
	e.p.set(func(p *fakePlugin) { p.receiptTurn, p.turn = "turn-1", "turn-1" })
	var tasks []task.Task
	for i := range 65 {
		tasks = append(tasks, e.peerTask("k"+string(rune('a'+i/26))+string(rune('a'+i%26))))
	}
	e.until("all 65 bound and working", func() bool {
		for _, tk := range tasks {
			if e.task(tk.ID).State != task.Working {
				return false
			}
		}
		return true
	})
	e.p.set(func(p *fakePlugin) { p.recentDelay, p.recentCalls = 300*time.Millisecond, 0 })
	before := len(e.p.sends())
	fresh := e.peerTask("new")
	e.until("the new task goes out", func() bool { return len(e.p.sends()) > before })
	if !strings.Contains(e.p.sends()[before].Text, fresh.ID) {
		t.Fatal(e.p.sends()[before].Text)
	}
	e.p.mu.Lock()
	calls := e.p.recentCalls
	e.p.mu.Unlock()
	if calls > 5 {
		t.Fatalf("%d session reads for one delivery: the watch is not shared", calls)
	}
	for _, tk := range tasks {
		if e.task(tk.ID).State != task.Working {
			t.Fatal("a running turn was read as ended", tk.ID)
		}
	}
	// The turn ends: every attempt bound to it, at once.
	e.p.set(func(p *fakePlugin) {
		p.recentDelay, p.turn, p.statuses = 0, "", map[string]string{"turn-1": "completed"}
	})
	e.until("all no-report", func() bool {
		for _, tk := range tasks {
			if e.task(tk.ID).Reason != task.ReasonNoReport {
				return false
			}
		}
		return true
	})
}
