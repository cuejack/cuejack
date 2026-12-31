package service

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

const goneWhy = "Its process is gone, but its transcript does not show how the conversation ended."

// newGoneFixture is endEvidenceFixture after the child ended and s1's
// transcript was deleted.
func newGoneFixture(t *testing.T) *endEvidenceFixture {
	f := newEndEvidenceFixture(t)
	f.kill()
	if err := os.Remove(f.transcript); err != nil {
		t.Fatal(err)
	}
	return f
}

// row is s1 in the status.
func (f *endEvidenceFixture) row() StatusAgent {
	f.t.Helper()
	st, err := f.svc.Status(f.ctx, Owner, StatusRequest{})
	if err != nil {
		f.t.Fatal(err)
	}
	rows, _ := statusAgents(st)
	n, ok := rows[f.handle]
	if !ok {
		f.t.Fatal("not in the status")
	}
	return n
}

// facts checks s1's row; waiting is -1 for work that is not known.
func (f *endEvidenceFixture) facts(gone, open bool, waiting int, why string) {
	f.t.Helper()
	n := f.row()
	got := n.WaitingMessages
	if n.WorkUnknown {
		got = -1
	}
	if n.ProcessGone != gone || n.OpenTasks > 0 != open || got != waiting || n.Status != task.StatusUnverifiable || n.Why != why {
		f.t.Fatalf("gone %v open %v waiting %d status %q why %q; want %v %v %d %q", n.ProcessGone, n.OpenTasks > 0, got, n.Status, n.Why, gone, open, waiting, why)
	}
}

func (f *endEvidenceFixture) exec(q string, args ...any) {
	f.t.Helper()
	db, err := testenv.OpenLedger(f.ledger)
	if err != nil {
		f.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

// sendTo sends s1 a message from another session.
func (f *endEvidenceFixture) sendTo() {
	f.t.Helper()
	if _, err := f.svc.RegisterWaiter(f.ctx, Agent, WaiterRequest{Originator: "claude:s9", Waiter: "w9", Cwd: "/", Address: f.address}); err != nil {
		f.t.Fatal(err)
	}
	if out, err := f.svc.Send(f.ctx, Agent, SendRequest{Originator: "claude:s9", To: f.handle, Text: "hi"}); err != nil || out.Status != "queued" {
		f.t.Fatal(out, err)
	}
}

// lives starts a process whose record holds s1.
func (f *endEvidenceFixture) lives() {
	f.t.Helper()
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	pid := cmd.Process.Pid
	start, err := harness.ProcessStart(f.ctx, pid)
	if err != nil {
		f.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"pid": pid, "procStart": start, "sessionId": "s1", "version": "2.1.302", "pidDomain": "darwin", "status": "idle"})
	if err := os.WriteFile(filepath.Join(filepath.Dir(f.record), strconv.Itoa(pid)+".json"), b, 0600); err != nil {
		f.t.Fatal(err)
	}
}

// The status says that the process is gone and what waits; the ledger entry
// stays active, and the agent list keeps the session.
func TestStatusSaysTheProcessIsGone(t *testing.T) {
	t.Parallel()
	f := newGoneFixture(t)
	f.facts(true, false, 0, goneWhy)
	f.exec(`UPDATE originators SET seen_at=? WHERE id='claude:s1'`, task.Stamp(time.Now().Add(-72*time.Hour)))
	list, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Why != goneWhy {
		t.Fatal(list, err)
	}
	if a, err := f.store.AgentByHandle(f.ctx, f.handle); err != nil || a.State != task.AgentActive || a.ReleasedAt != "" {
		t.Fatal("a read ended the session", a, err)
	}
	f.sendTo()
	f.facts(true, false, 1, goneWhy+" 1 message waits for it.")
	if _, _, err := f.store.Delegate(f.ctx, task.Delegate{Originator: "claude:s1", Key: "k1", Profile: "fake", Brief: "work", Cwd: "/work"}); err != nil {
		t.Fatal(err)
	}
	f.facts(true, true, 1, goneWhy+" It has 1 open task. 1 message waits for it.")
	// A prompt is the session's own report: the row waits on its user.
	if _, err := f.svc.OpenPrompt(f.ctx, Agent, PromptOpenRequest{Originator: "claude:s1", Prompt: permissionPrompt("p1")}); err != nil {
		t.Fatal(err)
	}
	if n := f.row(); n.Status != task.StatusWaitingOnUser || strings.Contains(n.Why, "message") {
		t.Fatal(n)
	}
}

func TestStatusCountsWorkOnAPairedMachine(t *testing.T) {
	t.Parallel()
	const attempt = `"attemptId":"att_2","attempts":[{"attemptId":"att_1","phase":"uncertain"},{"attemptId":"att_2","phase":`
	for name, c := range map[string]struct {
		detail string
		open   bool
	}{
		"working":              {`{"state":"working"}`, true},
		"no state":             {`{}`, true},
		"unknown state":        {`{"state":"later"}`, true},
		"ended":                {`{"state":"completed",` + attempt + `"ended"}]}`, false},
		"never started":        {`{"state":"canceled","attempts":[]}`, false},
		"completed, uncertain": {`{"state":"completed",` + attempt + `"uncertain"}]}`, true},
		"failed, uncertain":    {`{"state":"failed",` + attempt + `"uncertain"}]}`, true},
		"owner resolution":     {`{"state":"failed","reason":"owner-resolution"}`, true},
		"attempt not shown":    {`{"state":"completed","attemptId":"att_2","attempts":[]}`, true},
		"phase not shown":      {`{"state":"completed","attemptId":"att_2","attempts":[{"attemptId":"att_2"}]}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGoneFixture(t)
			m := pairedB(t, f.store, true)
			fw, _, err := f.store.CreateForward(f.ctx, m.PairingID, "claude:s1", "r1", "delegate", strings.Repeat("d", 64), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			f.facts(true, true, 0, goneWhy+" It has 1 open task.")
			if _, err := f.store.CommitControl(f.ctx, fw.ID, task.Confirmed{TaskID: "task_1", ContextID: "ctx_1", Epoch: fw.Epoch, Version: 1, Detail: json.RawMessage(c.detail)}, nil); err != nil {
				t.Fatal(err)
			}
			why := goneWhy
			if c.open {
				why += " It has 1 open task."
			}
			f.facts(true, c.open, 0, why)
		})
	}
}

// A task with a result whose current attempt is uncertain is still open for
// its caller, here and, by the snapshot that a notice carries, on a paired
// machine.
func TestUncertainAttemptKeepsTheCallerOpen(t *testing.T) {
	t.Parallel()
	const who = "claude:s1"
	for _, uncertain := range []bool{false, true} {
		t.Run(strconv.FormatBool(uncertain), func(t *testing.T) {
			t.Parallel()
			f := newGoneFixture(t)
			tk, _, err := f.store.Delegate(f.ctx, task.Delegate{Originator: who, Key: "k", Profile: "fake", Brief: "work", Cwd: "/work"})
			if err != nil {
				t.Fatal(err)
			}
			c, err := f.store.Context(f.ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.SetIncarnation(f.ctx, c.SessionID, "inc_test"); err != nil {
				t.Fatal(err)
			}
			a, err := f.store.NextAttempt(f.ctx, c.SessionID, func(task.Framing) string { return "work" })
			if err != nil || a == nil {
				t.Fatal(a, err)
			}
			seen := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, {Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}
			if uncertain {
				seen = append(seen, task.Observation{Kind: task.ObsRecovery, Turn: 1, Verdict: task.PhaseUncertain})
			}
			if err := f.store.Import(f.ctx, c.SessionID, 0, int64(len(seen)), seen); err != nil {
				t.Fatal(err)
			}
			ns, err := f.store.Notices(f.ctx, who, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range ns {
				if err := f.store.Ack(f.ctx, who, []task.NoticeRef{{ID: n.ID, RouteVersion: n.RouteVersion}}); err != nil {
					t.Fatal(err)
				}
			}
			d, err := f.svc.Task(f.ctx, Owner, tk.ID, TaskQuery{})
			if err != nil || d.State != task.Completed {
				t.Fatal(d, err)
			}
			detail, err := json.Marshal(snapshot(d))
			if err != nil {
				t.Fatal(err)
			}
			caller := newGoneFixture(t)
			m := pairedB(t, caller.store, true)
			fw, _, err := caller.store.CreateForward(f.ctx, m.PairingID, who, "r1", "delegate", strings.Repeat("d", 64), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := caller.store.CommitControl(f.ctx, fw.ID, task.Confirmed{TaskID: tk.ID, ContextID: tk.ContextID, Epoch: fw.Epoch, Version: 1, Detail: detail}, nil); err != nil {
				t.Fatal(err)
			}
			for where, g := range map[string]*endEvidenceFixture{"here": f, "paired": caller} {
				if n := g.row(); n.OpenTasks > 0 != uncertain || n.WaitingMessages != 0 {
					t.Error(where, n)
				}
			}
		})
	}
}

// The day without a contact is a fact of the revision: it changes at the day's
// end and with a contact, not with each poll.
func TestDaySilentIsInTheRevision(t *testing.T) {
	t.Parallel()
	f := newGoneFixture(t)
	f.svc.mcp = mcpUses{}
	f.exec(`UPDATE agents SET created_at=?`, task.Stamp(time.Now().Add(-72*time.Hour)))
	read := func(ago time.Duration, want bool) string {
		t.Helper()
		if ago > 0 {
			f.exec(`UPDATE originators SET seen_at=? WHERE id='claude:s1'`, task.Stamp(time.Now().Add(-ago)))
		}
		st, err := f.svc.Status(f.ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if n := f.row(); n.DaySilent != want || n.Status != task.StatusUnverifiable {
			t.Fatal(n)
		}
		return st.Revision
	}
	recent := read(time.Hour, false)
	if read(23*time.Hour, false) != recent {
		t.Fatal("a time within the day changed the revision")
	}
	old := read(25*time.Hour, true)
	if old == recent {
		t.Fatal("the day's end did not change the revision")
	}
	if _, err := f.svc.RecordMCP(f.ctx, Agent, MCPRequest{Originator: "claude:s1", Era: EraModern}); err != nil {
		t.Fatal(err)
	}
	if read(0, false) == old {
		t.Fatal("a contact did not change the revision")
	}
}

// A failed read leaves the work unknown; the status and a send are whole.
func TestFailedWaitingCountBreaksNothingElse(t *testing.T) {
	t.Parallel()
	f := newGoneFixture(t)
	f.exec(`ALTER TABLE remote_tasks RENAME COLUMN detail TO unavailable`)
	f.sendTo()
	f.facts(true, false, -1, goneWhy)
}

// Without proof the row does not say that the process is gone, however long
// it is silent, and "It may still run" stays.
func TestNoProcessEvidenceIsNotGone(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*endEvidenceFixture){
		"not sighted under this registration": (*endEvidenceFixture).register,
		"a record cannot be read": func(f *endEvidenceFixture) {
			if err := os.WriteFile(filepath.Join(filepath.Dir(f.record), "77.json"), []byte(`{"pid":77,`), 0600); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newGoneFixture(t)
			set(f)
			f.exec(`UPDATE originators SET seen_at=? WHERE id='claude:s1'`, task.Stamp(time.Now().Add(-48*time.Hour)))
			if n := f.row(); n.ProcessGone || n.Status != task.StatusUnverifiable || !strings.Contains(n.Why, "has not polled since") || !strings.HasSuffix(n.Why, MayStillRun) {
				t.Fatal(n)
			}
		})
	}
	// A live process that moved to another session is not gone.
	f := newEndEvidenceFixture(t)
	if err := os.Remove(f.transcript); err != nil {
		t.Fatal(err)
	}
	f.write("s2")
	f.facts(false, false, 0, "Its Claude Code process moved to another session (/clear or a resume). Its transcript does not show how the conversation ended. "+MayStillRun)
	// A session that a process holds again is live.
	f = newGoneFixture(t)
	f.lives()
	if n := f.row(); n.ProcessGone || n.Status != task.StatusIdle {
		t.Fatal(n)
	}
}
