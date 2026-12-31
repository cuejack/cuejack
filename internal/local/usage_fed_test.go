package local

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// pairNamed pairs a with b under name on a (b calls a "mini"), with a's
// own directory as the root that b may delegate in, and waits until the
// pairing works both ways.
func pairNamed(t *testing.T, a, b *fedDaemon, name string) service.PairedMachine {
	t.Helper()
	inv := b.invite("mini")
	root, err := filepath.EvalSymlinks(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.owner().AddMachine(context.Background(), service.AddMachineRequest{Code: inv.Code, Name: name, Projects: []string{root}})
	if err != nil || m.State != "active" {
		t.Fatalf("pairing %s: %+v %v", name, m, err)
	}
	a.waitWhy(t, name, "both", "")
	b.waitWhy(t, "mini", "both", "")
	return m
}

// give delegates one task from d's originator to machine, which runs it
// in to's project directory, and waits for its result on d.
func (d *fedDaemon) give(originator, key, machine string, to *fedDaemon) service.Task {
	d.t.Helper()
	root, err := filepath.EvalSymlinks(to.dir)
	if err != nil {
		d.t.Fatal(err)
	}
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		d.t.Fatal(err)
	}
	tk, err := d.agent().Delegate(context.Background(), service.DelegateRequest{Originator: originator, Key: key, Machine: machine,
		Profile: "fake", Cwd: proj, Brief: "fake:report done", Worktree: &off})
	if err != nil {
		d.t.Fatal(err)
	}
	eventually(d.t, "the result of "+key, func() bool {
		for _, n := range d.pending(originator) {
			if n.Kind == task.NoticeResult && n.TaskID == tk.ID {
				return true
			}
		}
		return false
	})
	return tk
}

// usage is d's owner's read across machines, as `cuejack usage` asks it.
func (d *fedDaemon) usage(q service.UsageQuery) service.UsageAnswer {
	d.t.Helper()
	q.Machines = true
	out, err := d.owner().Usage(context.Background(), q)
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

func (d *fedDaemon) machineID() string { return d.list().Identity.MachineID }

// remoteNotCounted is an answer's remote delegations that are in no
// total, by the machine that took them.
func remoteNotCounted(a service.UsageAnswer) map[string]int {
	out := map[string]int{}
	for _, n := range a.NotCounted {
		if n.Source == service.NotCountedRemoteDelegations {
			out[n.Machine] += *n.Count
		}
	}
	return out
}

func machineStates(a service.UsageAnswer) map[string]string {
	out := map[string]string{}
	for _, m := range a.Machines {
		out[m.ID] = m.State
	}
	return out
}

// Three machines, A paired both ways with B and with C: every record is
// counted once, and with C away A's delegation to C is not counted.
func TestFederationUsageCountsOnce(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b, c := newFedDaemon(t), newFedDaemon(t), newFedDaemon(t)
	for _, d := range []*fedDaemon{a, b, c} {
		d.execute()
		d.start()
	}
	mb := pairNamed(t, a, b, "b")
	pairNamed(t, a, c, "c")
	ida, idb, idc := a.machineID(), b.machineID(), c.machineID()

	onB := a.give("o1", "k1", "b", b)    // A to B
	onA := b.give("o2", "k2", "mini", a) // B back to A
	onC := a.give("o1", "k3", "c", c)    // A to C
	ran := map[string]string{onB.ID: idb, onA.ID: ida, onC.ID: idc}

	own := map[string]service.UsageAnswer{}
	for id, d := range map[string]*fedDaemon{ida: a, idb: b, idc: c} {
		// A result is reported before its turn ends: the turn's record
		// follows it.
		eventually(t, "the turn's record on "+id, func() bool {
			own[id] = d.usage(service.UsageQuery{Machine: "this", By: service.UsageByTask})
			return own[id].Total.Records >= 1
		})
		if got := own[id]; got.Machine != id || len(got.Machines) != 1 {
			t.Fatalf("%s's own read = %+v", id, got)
		}
		for _, g := range own[id].Groups {
			if g.Machine != id || ran[g.Key] != id {
				t.Fatalf("%s's ledger holds a record of task %s, which ran on %s", id, g.Key, ran[g.Key])
			}
		}
	}
	// What each machine gave away, as its own read says it.
	if got := remoteNotCounted(own[ida]); got[idb] != 1 || got[idc] != 1 || len(got) != 2 {
		t.Fatalf("a alone: not counted %+v", got)
	}
	if got := remoteNotCounted(own[idb]); got[ida] != 1 || len(got) != 1 {
		t.Fatalf("b alone: not counted %+v", got)
	}

	// The owner's read on A: three answers, every record once.
	all := a.usage(service.UsageQuery{By: service.UsageByTask})
	if st := machineStates(all); len(all.Machines) != 3 || st[ida] != service.UsageAnswered || st[idb] != service.UsageAnswered || st[idc] != service.UsageAnswered {
		t.Fatalf("machines = %+v", all.Machines)
	}
	if want := own[ida].Total.Records + own[idb].Total.Records + own[idc].Total.Records; all.Total.Records != want {
		t.Fatalf("the merged read has %d records, the three ledgers %d", all.Total.Records, want)
	}
	seen := map[string]int{}
	for _, g := range all.Groups {
		seen[g.Key]++
		if g.Machine != ran[g.Key] {
			t.Fatalf("task %s is of machine %s, it ran on %s", g.Key, g.Machine, ran[g.Key])
		}
	}
	for id := range ran {
		if seen[id] != 1 {
			t.Fatalf("task %s is in %d groups: %+v", id, seen[id], all.Groups)
		}
	}
	if got := remoteNotCounted(all); len(got) != 0 {
		t.Fatalf("every machine answered, yet not counted: %+v", got)
	}
	byMachine := a.usage(service.UsageQuery{By: service.UsageByMachine})
	if len(byMachine.Groups) != 3 {
		t.Fatalf("machine groups = %+v", byMachine.Groups)
	}
	for _, g := range byMachine.Groups {
		if g.Records != own[g.Key].Total.Records {
			t.Fatalf("machine %s has %d records in the merge, %d in its own read", g.Key, g.Records, own[g.Key].Total.Records)
		}
	}
	if one := a.usage(service.UsageQuery{Machine: "b"}); one.Machine != idb || len(one.Machines) != 1 || one.Total.Records != own[idb].Total.Records {
		t.Fatalf("--machine b = %+v", one)
	}

	// The owner's read on B covers B and A: the same two ledgers once.
	// A's delegation to C is in no answer of that read.
	fromB := b.usage(service.UsageQuery{})
	if fromB.Total.Records != own[ida].Total.Records+own[idb].Total.Records || len(fromB.Machines) != 2 {
		t.Fatalf("b's merged read = %+v", fromB)
	}
	if got := remoteNotCounted(fromB); got[idc] != 1 || len(got) != 1 {
		t.Fatalf("b's merged read: not counted %+v", got)
	}

	// B's answer on the wire is B's ledger alone, though B is paired
	// with A and reads A in its own owner's read.
	client := linkClient(t, a, b, mb)
	h, err := client.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := client.Usage(ctx, h.RuntimeID, federation.UsageQuery{})
	if err != nil || len(raw) > federation.MaxUsage {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	var doc struct {
		Shape  int
		Answer service.UsageAnswer
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Shape != federation.UsageShape || len(doc.Answer.Machines) != 1 ||
		doc.Answer.Machines[0].ID != idb || doc.Answer.Total.Records != own[idb].Total.Records || doc.Answer.Coverage != "" {
		t.Fatalf("b's wire answer = %s %v", raw, err)
	}

	// A repeat of the read gives the same records.
	if again := a.usage(service.UsageQuery{By: service.UsageByTask}); again.Total.Records != all.Total.Records {
		t.Fatalf("repeat records=%d first=%d", again.Total.Records, all.Total.Records)
	}
	// C away: a state, no number, partial coverage, and what A gave to C
	// is not counted.
	c.halt()
	var without service.UsageAnswer
	eventually(t, "c without an answer", func() bool {
		without = a.usage(service.UsageQuery{})
		return machineStates(without)[idc] != service.UsageAnswered
	})
	if without.Coverage != service.UsageCoveragePartial || without.Total.Records != own[ida].Total.Records+own[idb].Total.Records {
		t.Fatalf("without c = %+v", without)
	}
	if got := remoteNotCounted(without); got[idc] != 1 || len(got) != 1 {
		t.Fatalf("without c: not counted %+v", got)
	}
	for _, m := range without.Machines {
		if m.ID == idc && (m.State != service.UsageUnreachable || m.Reason == "" || m.Coverage != "" || m.AsOf != "" || len(m.Ranges) != 0) {
			t.Fatalf("c's entry = %+v", m)
		}
	}
}

// The owner's read answers at its bound whatever a paired machine does;
// an agent's read asks no machine.
func TestFederationUsageBoundedWait(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b, c := newFedDaemon(t), newFedDaemon(t), newFedDaemon(t)
	// A's bound on the peers' answers is 2 s, not 8 s: the claim is that
	// the read ends at the bound, whatever its length.
	a.opts.Waits.Remote = 2 * time.Second
	for _, d := range []*fedDaemon{a, b, c} {
		d.start()
	}
	pairNamed(t, a, b, "b")
	pairNamed(t, a, c, "c")
	ida, idb, idc := a.machineID(), b.machineID(), c.machineID()

	// The agent's read is of this machine: no request to a paired one.
	a.faults.setOn("", federation.UsagePath)
	got, err := a.agent().Usage(ctx, service.UsageQuery{Originator: "o1"})
	if err != nil || len(got.Machines) != 1 || got.Machines[0].ID != ida || got.Coverage != "" || a.faults.count() != 0 {
		t.Fatalf("agent read = %+v %v, %d requests", got, err, a.faults.count())
	}
	for _, q := range []service.UsageQuery{{Originator: "o1", Machine: "b"}, {Originator: "o1", By: service.UsageByMachine}, {Originator: "o1", Machines: true}} {
		if _, err := a.agent().Usage(ctx, q); service.CodeOf(err) != service.InvalidArgument {
			t.Fatalf("agent %+v = %v", q, err)
		}
	}
	if all := a.usage(service.UsageQuery{}); len(all.Machines) != 3 || a.faults.count() != 2 || all.Coverage == "" {
		t.Fatalf("owner read = %+v, %d requests", all.Machines, a.faults.count())
	}

	// The request of an earlier client (v0.1.0-rc1-2816 sends since, until,
	// by and limit, never machines) gets this machine's answer in the shape
	// that client reads, and no paired machine is asked.
	a.faults.setOn("", federation.UsagePath)
	for _, request := range []string{"/v1/usage", "/v1/usage?by=task&since=2026-11-01T00%3A00%3A00%2B08%3A00", "/v1/usage?by=provider&limit=3"} {
		var old map[string]any
		if err := a.owner().Call(ctx, http.MethodGet, request, nil, &old); err != nil {
			t.Fatal(err)
		}
		machines := old["machines"].([]any)
		if len(machines) != 1 || old["coverage"] != nil || old["machine"] != nil || machines[0].(map[string]any)["name"] != nil ||
			machines[0].(map[string]any)["history"] != nil || machines[0].(map[string]any)["id"] != ida || a.faults.count() != 0 {
			t.Fatalf("%s = %v, %d requests", request, old, a.faults.count())
		}
	}
	if _, err := a.owner().Usage(ctx, service.UsageQuery{Machine: "b"}); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("a machine filter without machines = %v", err)
	}

	// C's call hangs: B is not held, and the read ends at its bound.
	a.faults.setFor("hold-before", federation.UsagePath, idc)
	start := time.Now()
	held := a.usage(service.UsageQuery{})
	took := time.Since(start)
	st := machineStates(held)
	if st[ida] != service.UsageAnswered || st[idb] != service.UsageAnswered || st[idc] != service.UsageSlow || held.Coverage != service.UsageCoveragePartial {
		t.Fatalf("machines = %+v", held.Machines)
	}
	if took < 1500*time.Millisecond || took > 2*time.Second+testenv.Scale(4*time.Second) {
		t.Fatalf("the read took %s", took)
	}
	// A refused call is known at once, and holds nobody.
	a.faults.setFor("refuse", federation.UsagePath, idc)
	start = time.Now()
	refused := a.usage(service.UsageQuery{})
	if st := machineStates(refused); st[idb] != service.UsageAnswered || st[idc] != service.UsageUnreachable || time.Since(start) > testenv.Scale(4*time.Second) {
		t.Fatalf("machines = %+v after %s", refused.Machines, time.Since(start))
	}
	// An answer over the bound, and one that is not this build's shape.
	a.faults.setFor("", federation.UsagePath, idc)
	a.faults.mu.Lock()
	a.faults.rewrite = func(body []byte) []byte { return append(body, make([]byte, federation.MaxUsage)...) }
	a.faults.mu.Unlock()
	if st := machineStates(a.usage(service.UsageQuery{})); st[idb] != service.UsageAnswered || st[idc] != service.UsageTooLarge {
		t.Fatalf("an answer over the bound: %+v", st)
	}
	a.faults.mu.Lock()
	a.faults.rewrite = func(body []byte) []byte { return []byte(strings.Replace(string(body), `"shape":1`, `"shape":7`, 1)) }
	a.faults.mu.Unlock()
	if st := machineStates(a.usage(service.UsageQuery{})); st[idb] != service.UsageAnswered || st[idc] != service.UsageUnreadable {
		t.Fatalf("another shape: %+v", st)
	}
}

func TestFederationUsageNeedsView(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b, c := newFedDaemon(t), newFedDaemon(t), newFedDaemon(t)
	for _, d := range []*fedDaemon{a, b, c} {
		d.start()
	}
	// B gives A no view.
	inv, err := b.owner().InviteMachine(ctx, service.InviteRequest{Name: "mini", Projects: []string{b.dir}, NoView: true})
	if err != nil {
		t.Fatal(err)
	}
	mb, err := a.owner().AddMachine(ctx, service.AddMachineRequest{Code: inv.Code, Name: "b"})
	if err != nil || mb.State != "active" {
		t.Fatalf("pairing: %+v %v", mb, err)
	}
	a.waitWhy(t, "b", "both", "")
	mc := pairNamed(t, a, c, "c")
	idb, idc := b.machineID(), c.machineID()

	a.faults.setFor("", federation.UsagePath, idb)
	all := a.usage(service.UsageQuery{})
	if st := machineStates(all); st[idb] != service.UsageRefused || st[idc] != service.UsageAnswered || all.Coverage != service.UsageCoveragePartial || a.faults.count() != 0 {
		t.Fatalf("machines = %+v, %d requests to b", all.Machines, a.faults.count())
	}
	a.faults.set("")
	// One channel for each machine: a key holds few at once.
	clients := map[string]*federation.Client{"b": linkClient(t, a, b, mb), "c": linkClient(t, a, c, mc)}
	call := func(machine, query string) *federation.StatusError {
		t.Helper()
		client := clients[machine]
		h, err := client.Health(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out json.RawMessage
		err = client.Call(ctx, http.MethodGet, federation.UsagePath+query, h.RuntimeID, "", nil, &out)
		var se *federation.StatusError
		if !errors.As(err, &se) {
			t.Fatalf("usage%s = %s %v", query, out, err)
		}
		return se
	}
	if se := call("b", "?shape=1"); se.Status != http.StatusForbidden || se.Code != string(service.PermissionDenied) {
		t.Fatalf("without view = %+v", se)
	}
	for _, query := range []string{"", "?shape=3", "?shape=1&planet=earth", "?shape=1&machine=this"} {
		if se := call("c", query); se.Status != http.StatusBadRequest || se.Reason != federation.UsageReasonShape {
			t.Fatalf("usage%s = %+v", query, se)
		}
	}
	for _, query := range []string{"?shape=1&since=7d", "?shape=1&limit=0", "?shape=1&limit=5", "?shape=1&by=planet", "?shape=1&by=session"} {
		if se := call("c", query); se.Status != http.StatusBadRequest || se.Reason != "" {
			t.Fatalf("usage%s = %+v", query, se)
		}
	}
}
