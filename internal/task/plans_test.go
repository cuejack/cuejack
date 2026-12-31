package task

import (
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/plan"
)

func testPlan() plan.Snapshot {
	return plan.Bound([]plan.Item{{Content: "Check the change", Status: "in_progress", Priority: "medium"}})
}

func TestLatestPlanProjection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("plan", "work")
	session := f.session(task)
	a := f.start(session)
	p := testPlan()
	before, _ := f.s.StatusMark(f.ctx)
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Line: "plan updated", Plan: &p})
	got := f.get(task.ID)
	first := *got.LatestPlan
	after, _ := f.s.StatusMark(f.ctx)
	if before == after || first.AttemptID != a.ID || first.SessionID != session || first.HostTurn != 1 || first.Revision != 1 || first.SourceSeq == 0 || got.State != Working {
		t.Fatal(got)
	}
	status, _, err := f.s.StatusTasks(f.ctx, false)
	if err != nil || status[0].Plan == nil || status[0].Plan.Revision != 1 || len(status[0].Plan.Statuses) != 1 {
		t.Fatal(status, err)
	}
	notices, _ := f.s.Notices(f.ctx, "orig", nil)
	// Identical observations advance the source cursor, not the semantic mark.
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Line: "plan updated", Plan: &p})
	repeated := f.get(task.ID).LatestPlan
	mark, _ := f.s.StatusMark(f.ctx)
	if mark != after || repeated.Revision != 1 || repeated.SourceSeq <= first.SourceSeq {
		t.Fatal(repeated, mark, after)
	}
	// A stale page cannot apply, and a stale source in a new page cannot replace it.
	if err := f.s.Import(f.ctx, session, 0, 1, []Observation{{Kind: ObsNote, Turn: 1, Seq: 1, Plan: &p}}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	empty := plan.Bound(nil)
	if err := f.s.Import(f.ctx, session, f.seq[session], f.seq[session]+1, []Observation{{Kind: ObsNote, Turn: 1, Seq: first.SourceSeq, Plan: &empty}}); err != nil {
		t.Fatal(err)
	}
	f.seq[session]++
	if got := f.get(task.ID).LatestPlan; got.Total != 1 {
		t.Fatal(got)
	}
	// Bad updates keep the prior checklist explicitly unavailable.
	invalid := plan.Invalid()
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &invalid})
	stale := f.get(task.ID).LatestPlan
	if !stale.Unavailable || stale.Total != 1 || stale.Revision != 2 || stale.Entries[0].Content != p.Entries[0].Content {
		t.Fatal(stale)
	}
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &invalid})
	if f.get(task.ID).LatestPlan.Revision != 2 {
		t.Fatal("repeated invalid moved revision")
	}
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &empty})
	if p := f.get(task.ID).LatestPlan; p.Unavailable || p.Total != 0 || p.Entries == nil || len(p.Entries) != 0 || p.Revision != 3 {
		t.Fatal(p)
	}
	// Latest plan is independent of the 200-line ring.
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &p})
	for i := 0; i < 205; i++ {
		f.observe(session, Observation{Kind: ObsActivity, Turn: 1, Line: "output"})
	}
	if f.get(task.ID).LatestPlan.Total != 1 {
		t.Fatal("plan evicted")
	}
	nowNotices, _ := f.s.Notices(f.ctx, "orig", nil)
	if len(nowNotices) != len(notices) {
		t.Fatal("plan produced notices", nowNotices)
	}
	f.report(session, a, "succeeded", false)
	f.observe(session, Observation{Kind: ObsTurnEnd, Turn: 1})
	if p := f.get(task.ID).LatestPlan; p.Entries[0].Status != "in_progress" {
		t.Fatal("report changed plan", p)
	}
	// A different task in this context has no inherited plan, including after restart.
	next := f.delegate("next", "new work", func(d *Delegate) { d.ContextID = task.ContextID })
	if f.get(next.ID).LatestPlan != nil {
		t.Fatal("new task inherited plan")
	}
	f.start(session)
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &empty})
	if f.get(task.ID).LatestPlan.Total != 0 || f.get(next.ID).LatestPlan != nil {
		t.Fatal("late plan crossed tasks")
	}
}

func TestLatestPlanAttemptResetAndRestart(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	f := fixtureAt(t, path)
	task := f.delegate("plan", "work")
	session := f.session(task)
	a := f.start(session)
	invalid := plan.Invalid()
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &invalid})
	if p := f.get(task.ID).LatestPlan; p == nil || !p.Unavailable {
		t.Fatal(p)
	}
	p := testPlan()
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &p})
	f.idle(session, a)
	f.observe(session, Observation{Kind: ObsActivity, Turn: 1, Plan: &p})
	if got := f.get(task.ID); got.State != InputRequired || got.Idle.AfterIdle != 0 {
		t.Fatal(got)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.s.Close()
	if p := f.get(task.ID).LatestPlan; p == nil || p.Total != 1 {
		t.Fatal(p)
	}
	if _, _, err := f.s.Message(f.ctx, MessageIn{TaskID: task.ID, WhenBusy: FollowUp, Originator: "orig", Key: "continue", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	next := f.start(session)
	if next == nil || next.ID == a.ID || f.get(task.ID).LatestPlan != nil {
		t.Fatal(next)
	}
	empty := plan.Bound(nil)
	f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &empty})
	if f.get(task.ID).LatestPlan != nil {
		t.Fatal("late old attempt changed plan")
	}
	f.observe(session, Observation{Kind: ObsNote, Turn: 2, Plan: &p})
	if p := f.get(task.ID).LatestPlan; p == nil || p.AttemptID != next.ID {
		t.Fatal(p)
	}
}

func TestLatestPlanRetention(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"plan updated", ""} {
		t.Run("line="+line, func(t *testing.T) {
			f := newFixture(t)
			tk := f.delegate("oldplan", "work")
			session := f.session(tk)
			a := f.start(session)
			p := testPlan()
			f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &p, Line: line})
			f.report(session, a, "succeeded", false)
			if _, err := f.s.CloseContext(f.ctx, "orig", tk.ContextID); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.write(`UPDATE contexts SET closed_at=? WHERE id=?`, Stamp(time.Now().AddDate(0, 0, -40)), tk.ContextID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := f.s.DeleteOldActivity(f.ctx, ActivityCutoff(30, time.Now()), 1); err != nil {
				t.Fatal(err)
			}
			if f.get(tk.ID).LatestPlan != nil {
				t.Fatal("retention kept plan labels")
			}
			// Re-import of a late journal page after retention must not resurrect display data.
			f.observe(session, Observation{Kind: ObsNote, Turn: 1, Plan: &p, Line: line})
			if f.get(tk.ID).LatestPlan != nil {
				t.Fatal("late import resurrected plan")
			}
		})
	}
}

func TestLatestPlanAtomicImport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("atomicplan", "work")
	session := f.session(tk)
	f.start(session)
	from := f.seq[session]
	p := testPlan()
	page := []Observation{{Seq: from + 1, Kind: ObsNote, Turn: 1, Plan: &p, Line: "plan updated"}, {Seq: from + 2, Kind: ObsReport, Turn: 1}}
	if err := f.s.Import(f.ctx, session, from, from+2, page); err == nil {
		t.Fatal("invalid page committed")
	}
	if f.get(tk.ID).LatestPlan != nil {
		t.Fatal("failed page kept plan")
	}
	page = page[:1]
	if err := f.s.Import(f.ctx, session, from, from+1, page); err != nil {
		t.Fatal("failed page advanced cursor", err)
	}
	if f.get(tk.ID).LatestPlan == nil {
		t.Fatal("valid page lost plan")
	}
}
