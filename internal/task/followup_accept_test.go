package task

import (
	"encoding/json"
	"slices"
	"testing"
)

// A report, then recovery that makes the attempt uncertain. Synthetic
// journal, no real host or harness.
func TestFollowUpSkipsUncertainWork(t *testing.T) {
	t.Parallel()
	for _, continuation := range []bool{false, true} {
		for _, phase := range []string{PhaseEnded, PhaseUncertain} {
			name := phase + "/reference"
			if continuation {
				name = phase + "/context"
			}
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				worker := f.delegate("worker", "work")
				ses := f.session(worker)
				a := f.start(ses)
				f.report(ses, a, "succeeded", false)
				if phase == PhaseEnded {
					f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
				} else {
					f.observe(ses, Observation{Kind: ObsRecovery, Turn: f.turnOf(a), Verdict: PhaseUncertain})
				}
				before := f.get(worker.ID)
				attempt, err := attemptByID(f.ctx, f.s.db, a.ID)
				if err != nil || before.State != Completed || before.Result == nil || before.Result.AcceptedAt != "" || attempt.Phase != phase {
					t.Fatalf("bad fixture state=%s attempt=%+v result=%+v err=%v", before.State, attempt, before.Result, err)
				}
				next := f.delegate("followup", "next", func(d *Delegate) {
					if continuation {
						d.ContextID = worker.ContextID
					} else {
						d.ReferenceTaskIDs = []string{worker.ID}
					}
				})
				after := f.get(worker.ID)
				events, err := f.s.Events(f.ctx, worker.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, e := range events {
					if e.Kind == "result.accepted" {
						n++
					}
				}
				if phase == PhaseUncertain {
					if after.Result.AcceptedAt != "" || len(next.Accepted) != 0 || n != 0 {
						t.Fatalf("uncertain report accepted: task=%s phase=%s accepted=%v acceptedAt=%q events=%d", after.State, attempt.Phase, next.Accepted, after.Result.AcceptedAt, n)
					}
				} else if after.Result.AcceptedAt == "" || !slices.Equal(next.Accepted, []string{worker.ID}) || n != 1 {
					t.Fatalf("ended report not accepted: %+v %+v events=%d", next.Accepted, after.Result, n)
				}
			})
		}
	}
}

func TestFollowUpAcceptsOnlyHeldTasks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := f.delegate("a", "first")
	second := f.delegate("b", "second", func(d *Delegate) { d.ContextID = first.ContextID })
	ses := f.session(first)
	for range 2 {
		a := f.start(ses)
		f.report(ses, a, "succeeded", false)
		f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	}
	if _, err := f.s.Claim(f.ctx, "claimer", []string{second.ID}); err != nil {
		t.Fatal(err)
	}
	next := f.delegate("next", "next", func(d *Delegate) { d.Originator = "claimer"; d.ContextID = second.ContextID })
	if !slices.Equal(next.Accepted, []string{second.ID}) || f.get(first.ID).Result.AcceptedAt != "" {
		t.Fatal(next.Accepted)
	}
}

func TestFollowUpMachineRequestAcceptsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant, epoch := f.pairMachine("other", Scopes{Projects: []string{"/work"}, View: true})
	worker := f.delegate("first", "first", linkDelegate(grant, "first", epoch, digest("first")))
	ses := f.session(worker)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
	next := f.delegate("next", "next", linkDelegate(grant, "next", epoch, digest("next")), func(d *Delegate) { d.ContextID = worker.ContextID; d.ReferenceTaskIDs = []string{worker.ID} })
	if len(next.Accepted) != 0 || f.get(worker.ID).Result.AcceptedAt != "" {
		t.Fatal(next.Accepted)
	}
}

// Questions can outlive their turn; an approval can wait while a reported
// turn still runs.
func TestFollowUpSkipsOwnerWaits(t *testing.T) {
	t.Parallel()
	question := func(escalate, complete bool) func(f *fixture, ses string, a *Attempt) {
		return func(f *fixture, ses string, a *Attempt) {
			f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?", OutsideTurn: true})
			if escalate {
				qs, _, err := f.s.Questions(f.ctx, "orig", 0, false)
				if err != nil || len(qs) != 1 {
					f.t.Fatal(qs, err)
				}
				if _, err := f.s.AnswerQuestion(f.ctx, Answer{Originator: "orig", ID: qs[0].ID, Escalate: true, Reason: "owner decides"}); err != nil {
					f.t.Fatal(err)
				}
			}
			f.report(ses, a, "succeeded", false)
			f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn"})
			if complete {
				f.ask(ses, a, ObsQuestionCompleted, ObservedQuestion{HostID: "q"})
			}
		}
	}
	approval := func(kind string, escalate, decide bool) func(f *fixture, ses string, a *Attempt) {
		return func(f *fixture, ses string, a *Attempt) {
			f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "ap",
				Options: json.RawMessage(`[{"optionId":"o","kind":"` + kind + `"},{"optionId":"no","kind":"reject_once"}]`)}})
			aps, _, err := f.s.Approvals(f.ctx, "orig", 0, false)
			if err != nil || len(aps) != 1 {
				f.t.Fatal(aps, err)
			}
			if escalate {
				if _, err := f.s.Decide(f.ctx, Decision{Originator: "orig", ID: aps[0].ID, Escalate: true, Reason: "owner decides"}); err != nil {
					f.t.Fatal(err)
				}
			}
			if decide {
				if _, err := f.s.Decide(f.ctx, Decision{Owner: true, ID: aps[0].ID, Option: "no", Reason: "not needed"}); err != nil {
					f.t.Fatal(err)
				}
			}
			// The report lands while the approval waits; the turn runs on.
			f.report(ses, a, "succeeded", false)
		}
	}
	for _, c := range []struct {
		name   string
		setup  func(f *fixture, ses string, a *Attempt)
		accept bool
	}{
		{"question-escalated", question(true, false), false},
		{"question-pending", question(false, false), false},
		{"question-completed", question(true, true), true},
		{"approval-escalated", approval("allow_once", true, false), false},
		{"approval-owner-option", approval("allow_always", false, false), false},
		{"approval-one-time", approval("allow_once", false, false), true},
		{"approval-decided", approval("allow_always", true, true), true},
	} {
		for _, continuation := range []bool{false, true} {
			name := c.name + "/reference"
			if continuation {
				name = c.name + "/context"
			}
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				worker := f.delegate("worker", "work")
				ses := f.session(worker)
				a := f.start(ses)
				c.setup(f, ses, a)
				if got := f.get(worker.ID); got.State != Completed || got.Result == nil || got.Result.AcceptedAt != "" {
					t.Fatalf("bad fixture: %s %+v", got.State, got.Result)
				}
				next := f.delegate("followup", "next", func(d *Delegate) {
					if continuation {
						d.ContextID = worker.ContextID
					} else {
						d.ReferenceTaskIDs = []string{worker.ID}
					}
				})
				accepted := f.get(worker.ID).Result.AcceptedAt != ""
				if accepted != c.accept || slices.Equal(next.Accepted, []string{worker.ID}) != c.accept {
					t.Fatalf("accepted=%v (%v), want %v", accepted, next.Accepted, c.accept)
				}
			})
		}
	}
}
