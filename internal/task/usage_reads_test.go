package task

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func (f *fixture) readUsage(sel UsageSelection) ([]UsageRecord, UsageRead) {
	f.t.Helper()
	var turns []UsageRecord
	read, err := f.s.ReadUsage(f.ctx, sel, func(t UsageRecord) error {
		turns = append(turns, t)
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return turns, read
}

// A claimed task, and a turn without an attempt.
func TestUsageReadSelection(t *testing.T) {
	f := newFixture(t)
	mine := f.delegate("k1", "brief")
	ses := f.session(mine)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))})
	theirs := f.delegate("k2", "brief", func(d *Delegate) { d.Originator = "other" })
	other := f.session(theirs)
	b := f.start(other)
	f.observe(other, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(b), StopReason: "end_turn", Usage: reportedUsage(tokens(1, 2))})
	// A turn the ledger holds no attempt for (a restored ledger).
	f.observe(other, Observation{Kind: ObsTurnEnd, Turn: 9, StopReason: "end_turn", Usage: &ObservedUsage{State: UsageAbsent}})

	all, read := f.readUsage(UsageSelection{})
	if len(all) != 3 || read.CapturedSince == "" || read.CapturedSince > min(all[0].At, all[1].At, all[2].At) {
		t.Fatalf("owner read = %+v, %+v", all, read)
	}
	if got, _ := f.readUsage(UsageSelection{Holder: "orig"}); len(got) != 1 || got[0].TaskID != mine.ID || got[0].AttemptID != a.ID ||
		len(got[0].Models) != 1 || *got[0].Models[0].Input.Tokens != 10 || got[0].Models[0].CacheRead.Tokens != nil {
		t.Fatalf("holder read = %+v", got)
	}
	if got, _ := f.readUsage(UsageSelection{TaskID: theirs.ID}); len(got) != 1 || got[0].SessionID != other || got[0].State != UsageReported {
		t.Fatalf("task read = %+v", got)
	}
	// A claim moves the task to its new holder.
	if _, err := f.s.Claim(f.ctx, "new", []string{mine.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.readUsage(UsageSelection{Holder: "orig"}); len(got) != 0 {
		t.Fatalf("the old holder still reads %+v", got)
	}
	if got, _ := f.readUsage(UsageSelection{Holder: "new"}); len(got) != 1 || got[0].TaskID != mine.ID {
		t.Fatalf("the new holder reads %+v", got)
	}
	// Until is exclusive; since is inclusive.
	first := all[0].At
	for _, u := range all {
		first = min(first, u.At)
	}
	if got, _ := f.readUsage(UsageSelection{Until: first}); len(got) != 0 {
		t.Fatalf("until the first turn = %+v", got)
	}
	if got, _ := f.readUsage(UsageSelection{Since: all[2].At}); len(got) == 0 {
		t.Fatalf("since the last turn = %+v", got)
	}
}

// A recovered turn beside a running turn and a turn with a row.
func TestRecoveredTurnsAreRead(t *testing.T) {
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))},
		Observation{Kind: ObsIdle, AttemptID: a.ID})
	lost := f.delegate("k2", "brief")
	ls := f.session(lost)
	r := f.start(ls)
	f.observe(ls, Observation{Kind: ObsRecovery, AttemptID: r.ID, Verdict: PhaseInterrupted})
	f.start(f.session(f.delegate("k3", "brief"))) // running
	got, _ := f.readUsage(UsageSelection{})
	if len(got) != 2 || got[1].State != UsageRecovered || got[1].AttemptID != r.ID || got[1].TaskID != lost.ID || got[1].SessionID != ls || len(got[1].Models) != 0 {
		t.Fatalf("turns = %+v", got)
	}
	if got, _ := f.readUsage(UsageSelection{TaskID: tk.ID}); len(got) != 1 || got[0].State != UsageReported {
		t.Fatalf("a turn with a row read as recovered: %+v", got)
	}
}

func TestUsageReadCountsRemoteDelegations(t *testing.T) {
	i := newImportFixture(t)
	if _, read := i.readUsage(UsageSelection{Holder: "o"}); read.RemoteDelegations != 1 {
		t.Fatalf("holder: %+v", read)
	}
	_, read := i.readUsage(UsageSelection{})
	if read.RemoteDelegations != 1 {
		t.Fatalf("owner: %+v", read)
	}
	// By the machine and the history of it that took them.
	if len(read.Remote) != 1 || read.Remote[0].Count != 1 || !strings.HasPrefix(read.Remote[0].MachineID, "mch_") || !strings.HasPrefix(read.Remote[0].Epoch, "hep_") {
		t.Fatalf("by machine and history: %+v", read.Remote)
	}
	for _, sel := range []UsageSelection{{Holder: "x"}, {Holder: "o", TaskID: "tsk_x"}, {Holder: "o", Until: "2000-01-01T00:00:00.000000000Z"}} {
		if _, read := i.readUsage(sel); read.RemoteDelegations != 0 {
			t.Fatalf("%+v: %+v", sel, read)
		}
	}
}

func TestUsageReadTaskAndHolder(t *testing.T) {
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: f.turnOf(a), StopReason: "end_turn", Usage: reportedUsage(tokens(10, 20))})
	if got, _ := f.readUsage(UsageSelection{TaskID: tk.ID, Holder: "orig"}); len(got) != 1 {
		t.Fatalf("holder's task = %+v", got)
	}
	if got, _ := f.readUsage(UsageSelection{TaskID: tk.ID, Holder: "other"}); len(got) != 0 {
		t.Fatalf("another originator read the task: %+v", got)
	}
	if _, err := f.s.Claim(f.ctx, "other", []string{tk.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.readUsage(UsageSelection{TaskID: tk.ID, Holder: "orig"}); len(got) != 0 {
		t.Fatalf("the old holder still reads %+v", got)
	}
}

func TestRecoveredFromTheCaptureStart(t *testing.T) {
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "brief"))
	r := f.start(ses)
	f.observe(ses, Observation{Kind: ObsRecovery, AttemptID: r.ID, Verdict: PhaseInterrupted})
	got, read := f.readUsage(UsageSelection{})
	if len(got) != 1 || got[0].State != UsageRecovered || f.count(`SELECT count(*) FROM usage_turns`) != 0 {
		t.Fatalf("a recovery-only ledger = %+v", got)
	}
	// The same turn with the capture start after it is not known.
	if _, err := f.s.write(`UPDATE usage_capture SET since=?`, Stamp(time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if got, later := f.readUsage(UsageSelection{}); len(got) != 0 || later.CapturedSince <= read.CapturedSince {
		t.Fatalf("before the capture start = %+v, %+v", got, later)
	}
}

// A turn runs until its turn end is imported: a cancelling turn is
// running; the import that writes its row makes it draining, which is not
// running; stop evidence changes neither the records nor the running
// count.
func TestRunningTurnsEndAtTheTurnEnd(t *testing.T) {
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	ses := f.session(tk)
	a := f.start(ses)
	turn := f.turnOf(a)
	check := func(when string, records, running int) {
		t.Helper()
		got, read := f.readUsage(UsageSelection{TaskID: tk.ID})
		if len(got) != records || read.Running[""] != running || len(read.Running) > 1 {
			t.Fatalf("%s: records %+v, running %v", when, got, read.Running)
		}
	}
	check("running", 0, 1)
	f.observe(ses, Observation{Kind: ObsCancel, Turn: turn})
	check("cancelling", 0, 1)
	f.observe(ses, Observation{Kind: ObsTurnEnd, Turn: turn, StopReason: "cancelled", Usage: reportedUsage(tokens(10, 20))})
	check("draining", 1, 0)
	f.observe(ses, Observation{Kind: ObsStopEvidence, Turn: turn})
	check("after stop evidence", 1, 0)
}

// The range check of running turns uses the read's as-of time, never a
// clock read after the fold: a range that ends after it has the turn, one
// that ends at it or before has none. A task snapshot needs the time.
func TestRunningTurnsAsOf(t *testing.T) {
	f := newFixture(t)
	tk := f.delegate("k1", "brief")
	f.start(f.session(tk))
	asOf := "2000-01-01T00:00:00.000000000Z"
	for until, want := range map[string]int{"": 1, "2000-01-01T00:00:00.000000001Z": 1, asOf: 0, "1999-12-31T00:00:00.000000000Z": 0} {
		if _, read := f.readUsage(UsageSelection{TaskID: tk.ID, Until: until, AsOf: asOf}); read.Running[""] != want {
			t.Fatalf("until %q: running %v, want %d", until, read.Running, want)
		}
	}
	err := f.s.ReadTaskSnapshot(f.ctx, func(r TaskReader) error {
		_, err := r.ReadUsage(f.ctx, UsageSelection{TaskID: tk.ID}, func(UsageRecord) error { return nil })
		return err
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("a snapshot read without its time: %v", err)
	}
}
