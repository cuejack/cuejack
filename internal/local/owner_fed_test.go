package local

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// ownerWait bounds an owner pull: a view worker reads health at least
// every 20 s (the view wait) or 10 s (without view).
const ownerWait = 45 * time.Second

// ownerPair starts a and b, both listening, and pairs them both ways: b
// invites without view, so a reads b's health only (owner sync without
// view), while b views a through its back grant. Restarts keep the
// ports.
func ownerPair(t *testing.T) (a, b *fedDaemon) {
	t.Helper()
	a, b = newFedDaemon(t), newFedDaemon(t)
	// a reads b's health only, every viewPoll; b's status read of a waits
	// viewWait for a new revision before its next owner pull. Short bounds
	// keep the tests' waits short; no claim here depends on their length.
	for _, d := range []*fedDaemon{a, b} {
		d.opts.Waits.ViewPoll, d.opts.Waits.ViewWait = 500*time.Millisecond, 2*time.Second
	}
	a.start()
	b.start()
	inv, err := b.owner().InviteMachine(context.Background(), service.InviteRequest{Name: "mini", Projects: []string{b.dir}, NoView: true})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := a.owner().AddMachine(context.Background(), service.AddMachineRequest{Code: inv.Code, Name: "b"}); err != nil || m.State != "active" {
		t.Fatalf("pairing: %+v %v", m, err)
	}
	twoWay(t, a, b)
	return a, b
}

// ownerSync is d's owner sync state with its pairing name.
func (d *fedDaemon) ownerSync(name string) service.OwnerSync {
	d.t.Helper()
	m, ok := d.pairing(name)
	if !ok || m.OwnerSync == nil {
		d.t.Fatalf("no owner sync for %s: %+v", name, m)
	}
	return *m.OwnerSync
}

func (d *fedDaemon) waitOwner(name, text string) service.OwnerSync {
	d.t.Helper()
	var s service.OwnerSync
	testenv.Eventually(d.t, name+": "+text, ownerWait, func() bool {
		s = d.ownerSync(name)
		return strings.Contains(s.Text, text)
	})
	return s
}

func (d *fedDaemon) displayName(machineID string) string {
	d.t.Helper()
	st, err := d.owner().Settings(context.Background())
	if err != nil {
		d.t.Fatal(err)
	}
	return st.MachineNames[machineID]
}

func (d *fedDaemon) setName(machineID, name string) {
	d.t.Helper()
	if _, err := d.owner().SetMachineName(context.Background(), service.MachineNameRequest{Machine: machineID, Name: name}); err != nil {
		d.t.Fatal(err)
	}
}

func (d *fedDaemon) waitName(machineID, name string) {
	d.t.Helper()
	testenv.Eventually(d.t, "name "+name, ownerWait, func() bool { return d.displayName(machineID) == name })
}

// Every pairing syncs, with no step of the owner: a rename on one
// machine shows on the other after its next pull, also without view; a
// settings change at the revision before a merge conflicts. After a peer
// catches up, its next edit wins on both, and the machine whose value was
// replaced lists it; Use mine there wins on both and moves the record to
// the other machine, which dismisses it. A machine that was off catches
// up when it returns.
func TestOwnerSyncAcrossMachines(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := ownerPair(t)
	ida, idb := a.list().Identity.MachineID, b.list().Identity.MachineID
	a.waitOwner("b", "synced")
	b.waitOwner("mini", "synced")
	// a reads b's health only; b views a.
	a.setName(ida, "Mini")
	b.waitName(ida, "Mini")
	before, err := a.owner().Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b.setName(idb, "MBP")
	a.waitName(idb, "MBP")
	if _, err := a.owner().UpdateSettings(ctx, service.SettingsPatch{Revision: &before.Revision, Orbit: new(false)}); service.CodeOf(err) != service.Conflict {
		t.Fatalf("a change at the revision before the merge: %v", err)
	}
	// b catches up after being off, then edits the value it received.
	// The observed owner version makes b's edit newer without a sleep.
	b.halt()
	a.setName(idb, "From mini")
	b.start()
	b.waitName(idb, "From mini")
	b.setName(idb, "From MBP")
	a.waitName(idb, "From MBP")
	b.waitName(idb, "From MBP")
	var c []service.OwnerConflict
	testenv.Eventually(t, "a lists the replaced value", ownerWait, func() bool { c = a.list().OwnerConflicts; return len(c) == 1 })
	if c[0].Key != task.OwnerMachineNames+idb || string(c[0].Mine) != `"From mini"` || string(c[0].Theirs) != `"From MBP"` || c[0].MachineID != idb ||
		c[0].Setting != "Name of From MBP" || c[0].From != "From MBP" {
		t.Fatalf("a's record: %+v", c[0])
	}
	if got := b.list().OwnerConflicts; len(got) != 0 {
		t.Fatalf("b's record: %+v", got)
	}
	// Use mine on a: its value again, on both; the record moves to b.
	out, err := a.owner().ResolveOwnerConflict(ctx, service.OwnerConflictRequest{Key: c[0].Key, UseMine: true})
	if err != nil || len(out.OwnerConflicts) != 0 || a.displayName(idb) != "From mini" {
		t.Fatalf("use mine: %+v %v", out.OwnerConflicts, err)
	}
	b.waitName(idb, "From mini")
	if got := b.list().OwnerConflicts; len(got) != 1 || string(got[0].Mine) != `"From MBP"` || got[0].MachineID != ida {
		t.Fatalf("b's record after use mine: %+v", got)
	}
	if out, err := b.owner().ResolveOwnerConflict(ctx, service.OwnerConflictRequest{Key: c[0].Key}); err != nil || len(out.OwnerConflicts) != 0 || b.displayName(idb) != "From mini" {
		t.Fatalf("dismiss: %+v %v", out, err)
	}
	if _, err := b.owner().ResolveOwnerConflict(ctx, service.OwnerConflictRequest{Key: c[0].Key}); service.CodeOf(err) != service.NotFound {
		t.Fatalf("no record: %v", err)
	}
	// b is off while a renames; b catches up when it returns.
	b.halt()
	a.setName(ida, "Mini again")
	b.start()
	b.waitName(ida, "Mini again")
}

// A document over 256 KiB applies nothing.
func TestOwnerSyncTooLarge(t *testing.T) {
	pairParallel(t)
	a, b := ownerPair(t)
	idb := b.list().Identity.MachineID
	a.waitOwner("b", "synced")
	// Every answer of the owner route is now over the bound.
	a.faults.setRewrite(federation.OwnerPath, func(body []byte) []byte {
		return append(bytes.TrimSuffix(bytes.TrimSpace(body), []byte("}")), []byte(`,"pad":"`+strings.Repeat("x", federation.MaxOwner)+`"}`)...)
	})
	b.setName(idb, "Too large")
	a.waitOwner("b", "not synced: its owner settings are larger than 256 KiB")
	if got := a.displayName(idb); got == "Too large" {
		t.Fatalf("a document over the bound applied")
	}
	// A valid document followed by whitespace past the bound is over it
	// too: the body counts, not the value.
	a.faults.setRewrite(federation.OwnerPath, nil)
	a.waitOwner("b", "synced")
	a.faults.setRewrite(federation.OwnerPath, func(body []byte) []byte {
		return append(body, bytes.Repeat([]byte(" "), federation.MaxOwner)...)
	})
	b.setName(idb, "Trailing space")
	a.waitOwner("b", "larger than 256 KiB")
	if got := a.displayName(idb); got == "Trailing space" {
		t.Fatalf("a body over the bound applied")
	}
}

// Quarantine: a restored machine applies no document and serves none,
// but its own settings still change; its peer keeps its values. After
// the release both pull again: edits from either side, made during the
// quarantine, reach the other.
func TestOwnerSyncQuarantine(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := ownerPair(t)
	ida, idb := a.list().Identity.MachineID, b.list().Identity.MachineID
	a.waitOwner("b", "synced")
	a.halt()
	if _, err := DeclareRestore(ctx, a.dir); err != nil {
		t.Fatal(err)
	}
	a.start()
	a.setName(ida, "Restored mini")
	b.setName(idb, "MBP meanwhile")
	a.waitOwner("b", "not synced: this machine is in quarantine")
	b.waitOwner("mini", "not synced: mini is in quarantine")
	time.Sleep(testenv.Scale(2 * time.Second))
	if a.displayName(idb) != "" || b.displayName(ida) != "" {
		t.Fatalf("applied in quarantine: %q %q", a.displayName(idb), b.displayName(ida))
	}
	if _, err := a.owner().ReleaseRestore(ctx); err != nil {
		t.Fatal(err)
	}
	a.waitName(idb, "MBP meanwhile")
	b.waitName(ida, "Restored mini")
}

// B refuses a document over the bound with the stable reason beside its
// message, so A does not depend on the wording.
func TestOwnerRouteTooLargeReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openStore(t)
	peer := "mch_" + strings.Repeat("a", 32)
	m := task.Machine{PairingID: "pai_owner1", Name: "mini", MachineID: peer, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64), Fingerprint: strings.Repeat("2", 64)}
	if _, _, err := s.AddMachine(ctx, m, strings.Repeat("3", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MachinePaired(ctx, m.PairingID, "grant_x", "hep_"+strings.Repeat("c", 32), task.Scopes{}); err != nil {
		t.Fatal(err)
	}
	var big []task.OwnerEntry
	for i := 0; len(big)*100 < federation.MaxOwner; i++ {
		big = append(big, task.OwnerEntry{Key: task.OwnerMachineNames + fmt.Sprintf("mch_%032x", i+1), Value: json.RawMessage(`"` + strings.Repeat("n", 40) + `"`),
			OwnerVersion: task.OwnerVersion{Wall: 1, Machine: peer}})
	}
	if _, err := s.MergeOwner(ctx, m.PairingID, peer, big); err != nil {
		t.Fatal(err)
	}
	h := newFederationHandler(service.New(s, host.ProfilesConfig(plugins, nil), nil)).(*fedHandler)
	w := serveHTTP(h.routes, "GET", federation.OwnerPath+"?since=0", "")
	var got struct {
		Error  federation.Refusal `json:"error"`
		Reason string             `json:"reason"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 503 || got.Reason != federation.OwnerReasonTooLarge || got.Error.Code != string(service.Unavailable) || got.Error.Message != federation.OwnerTooLarge {
		t.Fatalf("refusal: %d %s %v", w.Code, w.Body, err)
	}
}
