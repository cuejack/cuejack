package task

import (
	"fmt"
	"strings"
	"testing"
)

// The uncertain turn still holds the workspace.
func TestReportThenUncertainIsNotEnding(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ outcome, state string }{{"succeeded", Completed}, {"failed", Failed}} {
		t.Run(c.outcome, func(t *testing.T) {
			f := newFixture(t)
			worker := f.delegate("w", "work", withWorktree)
			if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
				t.Fatal(err)
			}
			ws := f.session(worker)
			a := f.start(ws)
			waiter := f.delegate("r", "review", func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle })
			f.report(ws, a, c.outcome, false)
			check := func(note, wait string) {
				t.Helper()
				if got := f.state(worker.ID, c.state); got.Turn != note {
					t.Fatalf("task turn = %q", got.Turn)
				}
				if got := f.get(waiter.ID).Waiting; !strings.Contains(got, "Task "+worker.ID+" "+wait+".") {
					t.Fatalf("waiting = %q", got)
				}
				st, _, err := f.s.StatusTasks(f.ctx, true)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range st {
					if s.ID == worker.ID && s.Turn != note {
						t.Fatalf("status turn = %q", s.Turn)
					}
				}
				sc, _, err := f.s.ScopeStatuses(f.ctx, Scope{TaskID: worker.ID}, 5)
				if err != nil || len(sc) != 1 || sc[0].Turn != note {
					t.Fatalf("scope statuses = %+v %v", sc, err)
				}
				ctx, err := f.s.Context(f.ctx, worker.ContextID)
				if err != nil || ctx.Workspace.TurnOf != worker.ID || ctx.Workspace.TurnNote != note {
					t.Fatalf("workspace = %+v %v", ctx.Workspace, err)
				}
			}
			check(TurnEnding, TurnEnding)
			f.observe(ws, Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
			check("", "has a turn that has not ended")
			if n := f.start(f.session(waiter)); n != nil {
				t.Fatal("the uncertain turn did not hold the workspace")
			}
		})
	}
}

// TurnNote names only a live turn (running or cancelling) of a completed
// or failed task.
func TestTurnNoteMatrix(t *testing.T) {
	t.Parallel()
	for _, state := range []string{Submitted, Working, InputRequired, Completed, Failed, Canceled, Rejected} {
		for _, phase := range []string{"", PhasePending, PhaseRunning, PhaseCancelling, PhaseDraining, PhaseEnded, PhaseCancelled,
			PhaseInterrupted, PhaseUncertain, PhaseResolved, PhaseUnsent} {
			want := ""
			if (state == Completed || state == Failed) && (phase == PhaseRunning || phase == PhaseCancelling) {
				want = TurnEnding
			}
			if got := TurnNote(state, phase); got != want {
				t.Fatalf("TurnNote(%s, %s) = %q", state, phase, got)
			}
		}
	}
}

// In either journal order.
func TestReportDuringCancel(t *testing.T) {
	t.Parallel()
	for _, outcome := range []struct{ name, state string }{{"succeeded", Completed}, {"failed", Failed}} {
		for _, cancelFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/cancel first %v", outcome.name, cancelFirst), func(t *testing.T) {
				f := newFixture(t)
				worker := f.delegate("w", "work", withWorktree)
				if err := f.s.WorkspaceReady(f.ctx, worker.ContextID, "/work/.git/worktrees/fix-login", 2, "", "", Setup{}); err != nil {
					t.Fatal(err)
				}
				ws := f.session(worker)
				a := f.start(ws)
				waiter := f.delegate("r", "review", func(d *Delegate) { joining(worker.Workspace)(d); d.Start = StartWorkspaceIdle })
				if _, err := f.s.Cancel(f.ctx, CancelRequest{TaskID: worker.ID, Reason: "stop"}); err != nil {
					t.Fatal(err)
				}
				check := func(note, wait string) {
					t.Helper()
					got, err := f.s.Get(f.ctx, worker.ID)
					if err != nil || got.State != outcome.state || got.Turn != note {
						t.Fatalf("task = %s %q %v", got.State, got.Turn, err)
					}
					if w := f.get(waiter.ID).Waiting; !strings.Contains(w, "Task "+worker.ID+" "+wait+".") {
						t.Fatalf("waiting = %q", w)
					}
					st, _, err := f.s.StatusTasks(f.ctx, true)
					if err != nil {
						t.Fatal(err)
					}
					for _, s := range st {
						if s.ID == worker.ID && s.Turn != note {
							t.Fatalf("status turn = %q", s.Turn)
						}
					}
					sc, _, err := f.s.ScopeStatuses(f.ctx, Scope{TaskID: worker.ID}, 5)
					if err != nil || len(sc) != 1 || sc[0].Turn != note {
						t.Fatalf("scope statuses = %+v %v", sc, err)
					}
				}
				cancel := func() { f.observe(ws, Observation{Kind: ObsCancel, Turn: f.turnOf(a)}) }
				if cancelFirst {
					cancel()
					f.report(ws, a, outcome.name, false)
				} else {
					f.report(ws, a, outcome.name, false)
					check(TurnEnding, TurnEnding)
					cancel()
				}
				if got, err := attemptByID(f.ctx, f.s.db, a.ID); err != nil || got.Phase != PhaseCancelling || got.EndedAt != "" {
					t.Fatalf("attempt = %+v %v", got, err)
				}
				check(TurnEnding, TurnEnding)
				f.observe(ws, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "cancelled"})
				check("", "has a turn that has not ended")
			})
		}
	}
}
