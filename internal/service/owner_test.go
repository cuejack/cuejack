package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

func TestLinkOwner(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	h, err := f.svc.FederationHealth(f.ctx)
	if err != nil {
		t.Fatalf("health: %+v %v", h, err)
	}
	if out, err := f.svc.LinkHealth(f.ctx, h); err != nil || out.OwnerRevision != 1 {
		t.Fatalf("health: %+v %v", out, err)
	}
	if _, err := f.svc.SetMachineName(f.ctx, Owner, MachineNameRequest{Name: "Mini"}); err != nil {
		t.Fatal(err)
	}
	read := func(since int64) (federation.OwnerDocument, error) {
		body, err := f.svc.LinkOwner(f.ctx, since)
		var doc federation.OwnerDocument
		if err == nil {
			err = json.Unmarshal(body, &doc)
		}
		return doc, err
	}
	doc, err := read(0)
	if err != nil || doc.Revision != 2 || len(doc.Entries) != 1 || string(doc.Entries[0].Value) != `"Mini"` || doc.Entries[0].Wall == 0 || doc.Entries[0].Count != 0 {
		t.Fatalf("document: %+v %v", doc, err)
	}
	if same, err := read(doc.Revision); err != nil || !same.Unchanged || same.Entries != nil || same.Revision != doc.Revision {
		t.Fatalf("unchanged: %+v %v", same, err)
	}
	// A document over the bound: a paired machine's many names, merged.
	peer := f.g.MachineID
	m := task.Machine{PairingID: "pai_owner1", Name: "mini", MachineID: peer, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64),
		Fingerprint: strings.Repeat("2", 64)}
	if _, _, err := f.s.AddMachine(f.ctx, m, strings.Repeat("3", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.MachinePaired(f.ctx, m.PairingID, "grant_x", "hep_"+strings.Repeat("c", 32), task.Scopes{}); err != nil {
		t.Fatal(err)
	}
	var big []task.OwnerEntry
	for i := 0; len(big)*100 < federation.MaxOwner; i++ {
		big = append(big, task.OwnerEntry{Key: task.OwnerMachineNames + fmt.Sprintf("mch_%032x", i+1), Value: json.RawMessage(`"` + strings.Repeat("n", 40) + `"`),
			OwnerVersion: task.OwnerVersion{Wall: 1, Machine: peer}})
	}
	if _, err := f.s.MergeOwner(f.ctx, m.PairingID, peer, big); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.LinkOwner(f.ctx, 0); !errors.Is(err, ErrOwnerTooLarge) || CodeOf(err) != Unavailable {
		t.Fatalf("over the bound: %v", err)
	}
	// Quarantine refuses the route and leaves the revision out of health.
	if _, err := f.s.DeclareRestored(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.LinkOwner(f.ctx, 0); CodeOf(err) != Unavailable {
		t.Fatalf("owner in quarantine: %v", err)
	}
	h, _ = f.svc.FederationHealth(f.ctx)
	if out, err := f.svc.LinkHealth(f.ctx, h); err != nil || out.OwnerRevision != 0 || !out.Restored {
		t.Fatalf("health in quarantine: %+v %v", out, err)
	}
}

func TestOwnerSyncText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	at := now.Add(-3 * time.Minute)
	for _, c := range []struct {
		restored  bool
		seen      ownerSeen
		reachable bool
		want      string
	}{
		{true, ownerSeen{read: true}, true, "not synced: this machine is in quarantine"},
		{false, ownerSeen{}, false, "not synced: mbp was not read yet"},
		{false, ownerSeen{read: true, revision: 4, at: at}, false, "not synced: mbp is offline; last synced 3m ago"},
		{false, ownerSeen{read: true, reason: OwnerPeerRestored}, true, "not synced: mbp is in quarantine"},
		{false, ownerSeen{read: true, reason: OwnerTooLarge}, true, "not synced: its owner settings are larger than 256 KiB"},
		{false, ownerSeen{read: true, reason: OwnerCannotApply, revision: 4, at: at}, true, "not synced: mbp sent owner settings this machine cannot apply; last synced 3m ago"},
		{false, ownerSeen{read: true}, true, "not synced: mbp was not read yet"},
		{false, ownerSeen{read: true, revision: 4, at: at}, true, "synced 3m ago"},
	} {
		if got := ownerSync("mbp", c.restored, c.seen, c.reachable, now); got.Text != c.want || got.Synced != (c.want == "synced 3m ago") {
			t.Errorf("%+v: got %+v, want %q", c, got, c.want)
		}
	}
}
