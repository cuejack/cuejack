package task

import (
	"strings"
	"testing"
	"time"
)

// One read gives the swarms of many tasks: a parent's members in order
// with their newest tasks, its publication, and Ending while the
// finalizer's report waits for the other members to stop; a task that is
// no parent has no entry.
func TestSwarmViewsReadManyParents(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	plain := f.delegate("plain", "a plain task")
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	q := f.swarm(swarmIn("s2"))
	views, err := f.s.SwarmViews(f.ctx, []string{plain.ID, p.ID, q.ID})
	if err != nil || len(views) != 2 || views[plain.ID] != nil {
		t.Fatalf("views = %v %v", views, err)
	}
	v := views[p.ID]
	if len(v.Members) != len(p.Swarm.Members) || v.Ending || v.Publication != nil {
		t.Fatalf("running swarm = %+v", v)
	}
	for i, m := range v.Members {
		want := p.Swarm.Members[i]
		if m.Name != want.Name || m.Position != i || m.TaskID != want.TaskID || m.State != Working || m.UpdatedAt == "" || m.Handle == "" {
			t.Fatalf("member %d = %+v, want %+v", i, m, want)
		}
	}
	if !v.Members[0].Finalizer {
		t.Fatalf("finalizer = %+v", v.Members)
	}
	f.report(ses[0], att[0], "succeeded", false)
	f.turnEnded(ses[0], att[0])
	if views, err = f.s.SwarmViews(f.ctx, []string{p.ID}); err != nil || !views[p.ID].Ending {
		t.Fatalf("after the finalizer's report: %+v %v", views[p.ID], err)
	}
	f.stopped(ses[1], att[1])
	f.stopped(ses[2], att[2])
	f.state(p.ID, Completed)
	if views, err = f.s.SwarmViews(f.ctx, []string{p.ID}); err != nil || views[p.ID].Ending || views[p.ID].Publication == nil ||
		views[p.ID].Publication.AttemptID != att[0].ID {
		t.Fatalf("published: %+v %v", views[p.ID], err)
	}
}

// Done since a time: a task whose report was accepted since then, and a
// swarm once, by its parent, when its publication succeeded or was
// accepted since then; a member's own report never counts.
func TestDoneSinceCountsTheSwarmOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	start := time.Now().Add(-time.Second)
	done := func() int {
		t.Helper()
		n, err := f.s.DoneSince(f.ctx, start)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	p, ses, att := f.runningSwarm(swarmIn("s1"))
	f.report(ses[1], att[1], "succeeded", false)
	f.turnEnded(ses[1], att[1])
	if _, _, err := f.s.AcceptTask(f.ctx, AcceptIn{TaskID: att[1].TaskID}); err != nil {
		t.Fatal(err)
	}
	if n := done(); n != 0 {
		t.Fatalf("a member's accepted report counts %d", n)
	}
	f.report(ses[0], att[0], "succeeded", false)
	f.turnEnded(ses[0], att[0])
	f.stopped(ses[2], att[2])
	f.state(p.ID, Completed)
	if n := done(); n != 1 {
		t.Fatalf("a published swarm counts %d", n)
	}
	if _, _, err := f.s.AcceptTask(f.ctx, AcceptIn{Originator: "orig", TaskID: p.ID}); err != nil {
		t.Fatal(err)
	}
	if n := done(); n != 1 {
		t.Fatalf("an accepted published swarm counts %d", n)
	}
	plain := f.delegate("plain", "a plain task")
	ps := f.session(plain)
	a := f.start(ps)
	f.report(ps, a, "succeeded", false)
	f.turnEnded(ps, a)
	if n := done(); n != 1 {
		t.Fatalf("a report not accepted counts: %d", n)
	}
	if _, _, err := f.s.AcceptTask(f.ctx, AcceptIn{Originator: "orig", TaskID: plain.ID}); err != nil {
		t.Fatal(err)
	}
	if n := done(); n != 2 {
		t.Fatalf("done = %d, want 2", n)
	}
	if n, err := f.s.DoneSince(f.ctx, time.Now().Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("done since later = %d %v", n, err)
	}
}

// Done since a time reads only the reports accepted since then, by
// the index results_accepted, and each one's task by its id: never every
// task of the ledger.
func TestDoneSinceReadsAcceptedReports(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rows, err := f.s.db.Query(`EXPLAIN QUERY PLAN `+doneSinceQuery, Stamp(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "\n")
	if !strings.Contains(all, "SEARCH r USING INDEX results_accepted") || !strings.Contains(all, "SEARCH t USING INDEX sqlite_autoindex_tasks_1 (id=?)") ||
		strings.Contains(all, "SCAN t") {
		t.Fatalf("plan:\n%s", all)
	}
}
