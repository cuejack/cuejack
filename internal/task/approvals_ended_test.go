package task

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The ended approvals are the approvals that no longer wait, by the event at which
// each stopped waiting, the newest first: not by the order they were asked in,
// not by another one's end in the same attempt, and not again when the host
// takes the decision later. One that waits is not in it. An agent's decision
// names the agent. The bound cuts the oldest ends.
func TestEndedApprovals(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	options := raw([]map[string]string{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}})
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	ids, hosts := map[string]string{}, map[string]string{}
	ask := func(host string) {
		f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: host, Options: options}})
		var id string
		if err := f.s.db.QueryRow(`SELECT id FROM approvals WHERE host_id=?`, host).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[host], hosts[id] = id, host
	}
	end := func(host, kind string, o ObservedApproval) {
		o.HostID = host
		f.observe(ses, Observation{Kind: kind, Turn: f.turnOf(a), Approval: &o})
	}
	decide := func(host string, owner bool) {
		d := Decision{ID: ids[host], Option: "yes", Reason: "ok", Owner: owner}
		if !owner {
			d.Originator = "orig"
		}
		if _, err := f.s.Decide(f.ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	ended := func() (out []string, list []Approval) {
		_, _, list, err := f.s.StatusApprovals(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			out = append(out, hosts[e.ID])
		}
		return out, list
	}
	for _, h := range []string{"first", "waits", "agent", "owner", "lost"} {
		ask(h)
	}
	decide("agent", false)
	decide("owner", true)
	end("lost", ObsApprovalLost, ObservedApproval{})
	decide("first", false)
	end("agent", ObsApprovalDecided, ObservedApproval{Outcome: "selected", OptionID: "yes", By: "link"})
	order, list := ended()
	if want := []string{"first", "lost", "owner", "agent"}; !slices.Equal(order, want) {
		t.Fatalf("%q, want %q", order, want)
	}
	if first, owner, agent := list[0], list[2], list[3]; first.DecidedRole != "orig" || owner.DecidedRole != "" || agent.DecidedRole != "orig" || agent.State != "resolved" {
		t.Errorf("%+v %+v %+v", first, owner, agent)
	}

	// One request waits while many are asked and answered in the same attempt:
	// its end is the newest.
	for i := range MaxEndedApprovals {
		host := fmt.Sprint("o", i)
		ask(host)
		end(host, ObsApprovalDecided, ObservedApproval{Outcome: "selected", OptionID: "yes"})
	}
	decide("waits", false)
	if order, _ = ended(); len(order) != MaxEndedApprovals || order[0] != "waits" || order[1] != fmt.Sprint("o", MaxEndedApprovals-1) || slices.Contains(order, "o0") {
		t.Errorf("%d: %q", len(order), order)
	}
}

// A host's word on an approval that was decided before the ledger kept the end
// is not its end.
func TestLateReceiptIsNoEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "work"))
	a := f.start(ses)
	f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "h", Options: raw([]map[string]string{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}})}})
	list, _, _, err := f.s.StatusApprovals(f.ctx)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if _, err := f.s.Decide(f.ctx, Decision{ID: list[0].ID, Option: "yes", Reason: "ok", Owner: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.write(`UPDATE approvals SET ended=NULL`); err != nil {
		t.Fatal(err)
	}
	f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "h", Outcome: "selected", OptionID: "yes", By: "link"}})
	if waiting, _, ended, err := f.s.StatusApprovals(f.ctx); err != nil || len(waiting)+len(ended) != 0 {
		t.Errorf("waiting %+v, ended %+v, %v", waiting, ended, err)
	}
}

// The two lists are one snapshot: while approvals are decided, each is in one
// of them, never in both and never in none.
func TestStatusApprovalsAreOneSnapshot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ses := f.session(f.delegate("k1", "work"))
	a := f.start(ses)
	const n = MaxEndedApprovals
	for i := range n {
		f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: fmt.Sprint(i), Options: raw([]map[string]string{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}})}})
	}
	list, _, _, err := f.s.StatusApprovals(f.ctx)
	if err != nil || len(list) != n {
		t.Fatal(len(list), err)
	}
	done := make(chan error, 1)
	go func() {
		for _, x := range list {
			if _, err := f.s.Decide(f.ctx, Decision{ID: x.ID, Option: "yes", Reason: "ok", Owner: true}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for over := false; !over; {
		select {
		case err := <-done:
			if over = true; err != nil {
				t.Fatal(err)
			}
		default:
		}
		waiting, _, ended, err := f.s.StatusApprovals(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		in := map[string]int{}
		for _, x := range append(waiting, ended...) {
			in[x.ID]++
		}
		if len(in) != n || len(waiting)+len(ended) != n {
			t.Fatalf("%d wait and %d ended, of %d", len(waiting), len(ended), n)
		}
	}
}

// The bound of the ended approvals goes by the index of ends before anything is
// joined, on a ledger with many ends, all of one attempt.
func TestEndedApprovalsReadIsBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	a := f.start(f.session(tk))
	const many = 100_000
	if _, err := f.s.write(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
INSERT INTO approvals(id,session_id,host_id,task_id,attempt_id,tool_call,options,request,state,created_at,ended)
SELECT 'appr_'||i,(SELECT session_id FROM attempts WHERE id=?),'h'||i,?,?,'{}','[]','{}','withdrawn','2026-12-22T00:00:00Z',i FROM n`, many, a.ID, tk.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := f.s.db.Query(`EXPLAIN QUERY PLAN `+endedApprovalsQuery, MaxEndedApprovals)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, x int
		var detail string
		if err := rows.Scan(&id, &parent, &x, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, "INDEX approvals_ended") || !strings.Contains(text, "SEARCH a USING INTEGER PRIMARY KEY") || strings.Contains(text, "SCAN a\n") {
		t.Errorf("plan:\n%s", text)
	}
	began := time.Now()
	_, _, list, err := f.s.StatusApprovals(f.ctx)
	if err != nil || len(list) != MaxEndedApprovals || list[0].ID != fmt.Sprint("appr_", many) {
		t.Fatalf("%d, %v", len(list), err)
	}
	t.Logf("%d ends in the ledger: read in %v\n%s", many, time.Since(began), text)
}

// A ledger at the floor gets the end and the decider of its approvals.
func TestApprovalEndsStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var ended, role sql.NullString
	if err := s.db.QueryRow(`SELECT max(name='ended'), max(name='decided_role') FROM pragma_table_info('approvals')`).Scan(&ended, &role); err != nil || ended.String != "1" || role.String != "1" {
		t.Fatalf("columns %v %v %v", ended, role, err)
	}
	if _, _, list, err := s.StatusApprovals(context.Background()); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
}
