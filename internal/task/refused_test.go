package task

import (
	"testing"
	"time"
)

// The refusal is the prompt turn's. A refused prompt leaves a wake; then a
// cycle the session started on its own runs. Whether the host clears the
// wakes during the cycle (cycleClear) or the cycle goes idle while its
// question waits and the question closes later (cycleQuestion), the end of
// the wait is the cycle's own, never the refusal. With no cycle, the end
// of the wait keeps the refusal (promptOnly).
func TestRefusedWaitEndIsTheLastTurns(t *testing.T) {
	t.Parallel()
	const refusal = "The provider refused the turn, and the turn ended without a report. Provider message: Flagged."
	const cycle = "The turn it started on its own ended without a report."
	for _, c := range []struct {
		name, want string
		then       func(f *fixture, ses string, a *Attempt)
	}{
		{"promptOnly", refusal + " Its background work cannot wake it: the adapter exited.", func(f *fixture, ses string, a *Attempt) {
			f.observe(ses, wakesObs(ObservedWakes{Reason: "the adapter exited"}))
		}},
		{"cycleClear", cycle + " Its background work cannot wake it: the adapter exited.", func(f *fixture, ses string, a *Attempt) {
			f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(time.Second))}))
			f.observe(ses, wakesObs(ObservedWakes{Reason: "the adapter exited"}))
		}},
		{"cycleQuestion", cycle + " Its background work ended.", func(f *fixture, ses string, a *Attempt) {
			f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(time.Now().Add(time.Second))}))
			f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "url", Message: "Sign in", URL: "https://example.com/login"})
			f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleIdle, CycleAt: rfc(time.Now().Add(2 * time.Second))}))
			f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "cancel", By: "cancel"})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			tk := f.delegate("k", "brief")
			ses := f.session(tk)
			a := f.start(ses)
			at := time.Now().UTC()
			f.observe(ses, wakesObs(ObservedWakes{Cycle: CycleRunning, CycleAt: rfc(at)}),
				wakesObs(ObservedWakes{Wakes: []Wake{shellWake(at, 0, false)}, Cycle: CycleRunning, CycleAt: rfc(at)}),
				Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "refusal"},
				Observation{Kind: ObsIdle, AttemptID: a.ID, Refused: true, HarnessError: "Flagged."})
			f.state(tk.ID, Working)
			c.then(f, ses, a)
			f.state(tk.ID, InputRequired+"/"+ReasonNoReport)
			if d := f.idleDetails(tk.ID); len(d) != 1 || d[0] != c.want+" "+IdleMessage {
				t.Fatalf("idle notices = %q", d)
			}
		})
	}
}
