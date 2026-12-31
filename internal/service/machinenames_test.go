package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

func TestSetMachineName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openFresh(t)
	svc := New(st, host.Config{}, nil)
	b := pairedB(t, st, false)
	self, err := st.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set := func(machine, name string) MachineName {
		t.Helper()
		out, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{Machine: machine, Name: name})
		if err != nil {
			t.Fatalf("%q %q: %v", machine, name, err)
		}
		return out
	}
	if got := set("", "Basement Mac mini"); got.MachineID != self.MachineID || got.DisplayName != "Basement Mac mini" || !got.Set {
		t.Fatalf("this machine = %+v", got)
	}
	for _, ref := range []string{"b", b.PairingID, b.MachineID} {
		if got := set(ref, "Studio "+ref[:1]); got.MachineID != b.MachineID || got.DisplayName != "Studio "+ref[:1] {
			t.Fatalf("%s = %+v", ref, got)
		}
	}
	list, err := svc.Machines(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if list.Identity.DisplayName != "Basement Mac mini" || list.Paired[0].DisplayName != "Studio m" || list.Paired[0].Name != "b" {
		t.Fatalf("list = %+v %+v", list.Identity, list.Paired)
	}
	if got := set(self.MachineID, ""); got.DisplayName != HostName() || got.Set {
		t.Fatalf("cleared this machine = %+v", got)
	}
	if got := set("b", ""); got.DisplayName != "b" || got.Set {
		t.Fatalf("cleared b = %+v", got)
	}
	for _, bad := range []struct {
		machine, name string
		code          Code
	}{
		{"", " lead", InvalidArgument},
		{"", "two\nlines", InvalidArgument},
		{"", strings.Repeat("x", 41), InvalidArgument},
		{"nobody", "Name", NotFound},
		{"mch_" + strings.Repeat("f", 32), "", NotFound},
	} {
		if _, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{Machine: bad.machine, Name: bad.name}); CodeOf(err) != bad.code {
			t.Fatalf("%q %q: %v", bad.machine, bad.name, err)
		}
	}
	if _, err := svc.SetMachineName(ctx, Agent, MachineNameRequest{Name: "Agent"}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent set: %v", err)
	}
	set("", strings.Repeat("é", 40))
	if s, err := svc.Settings(ctx, Agent); err != nil || s.MachineNames != nil {
		t.Fatalf("agent read = %+v %v", s.MachineNames, err)
	}
	if s, err := svc.Settings(ctx, Owner); err != nil || s.MachineNames[self.MachineID] != strings.Repeat("é", 40) {
		t.Fatalf("owner read = %+v %v", s.MachineNames, err)
	}
	// A removed pairing's name is cleared by its machine id.
	set("b", "Old b")
	if _, err := svc.RemoveMachine(ctx, Owner, "b"); err != nil {
		t.Fatal(err)
	}
	if got := set(b.MachineID, ""); got.Set {
		t.Fatalf("cleared removed = %+v", got)
	}
	if s, _ := st.Settings(ctx); len(s.MachineNames) != 1 {
		t.Fatalf("names = %+v", s.MachineNames)
	}
	// At the cap the error names a clear command that parses (cli
	// TestMachineCommands runs it).
	for i := 0; len(machineNames(t, st)) < 64; i++ {
		cur, _ := st.Settings(ctx)
		if _, err := st.UpdateSettings(ctx, task.SettingsPatch{Revision: &cur.Revision, MachineNames: map[string]string{fmt.Sprintf("mch_%032x", i+1): "n"}}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = svc.SetMachineName(ctx, Owner, MachineNameRequest{Machine: b.MachineID, Name: "One more"})
	if CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "cuejack machine display-name --clear --machine MACHINE.") {
		t.Fatalf("cap: %v", err)
	}
}

func machineNames(t *testing.T, st *task.Store) map[string]string {
	t.Helper()
	s, err := st.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s.MachineNames
}

// A rename has no caller revision. A merge after the old snapshot read
// must neither make it conflict nor turn it into a stale no-op.
func TestSetMachineNameDuringOwnerMerge(t *testing.T) {
	t.Parallel()
	for _, initial := range []string{"Before", "After"} {
		t.Run(initial, func(t *testing.T) {
			ctx := context.Background()
			st := openFresh(t)
			svc := New(st, host.Config{}, nil)
			peer := pairedB(t, st, true)
			self, err := st.Identity(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{Name: initial}); err != nil {
				t.Fatal(err)
			}
			before, err := st.Settings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := st.OwnerDocument(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var wall int64
			for _, e := range doc.Entries {
				wall = max(wall, e.Wall)
			}
			v := task.OwnerVersion{Wall: wall + 1, Machine: peer.MachineID}
			key := task.OwnerMachineNames + self.MachineID
			merged := false
			svc.beforeMachineNameWrite = func() {
				out, err := st.MergeOwner(ctx, peer.PairingID, peer.MachineID, []task.OwnerEntry{
					{Key: key, Value: json.RawMessage(`"Merged"`), OwnerVersion: v},
					{Key: task.OwnerMachineNames + peer.MachineID, Value: json.RawMessage(`"Peer"`), OwnerVersion: v},
				})
				if err != nil || out.Changed != 2 {
					t.Fatal("merge between resolution and write:", out, err)
				}
				merged = true
				svc.beforeMachineNameWrite = nil
			}
			got, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{Name: "After"})
			if err != nil || !merged || got.DisplayName != "After" || !got.Set {
				t.Fatal("rename after merge:", got, err, merged)
			}
			cur, err := st.Settings(ctx)
			if err != nil || cur.Revision != before.Revision+2 || cur.MachineNames[self.MachineID] != "After" || cur.MachineNames[peer.MachineID] != "Peer" {
				t.Fatal("rename lost a key or revision:", cur, err)
			}
			after, err := st.OwnerDocument(ctx)
			if err != nil || after.Revision != doc.Revision+2 {
				t.Fatal(after, err)
			}
			var name task.OwnerEntry
			for _, e := range after.Entries {
				if e.Key == key {
					name = e
				}
			}
			if name.Machine != self.MachineID || !name.OwnerVersion.After(v) || string(name.Value) != `"After"` {
				t.Fatal("rename did not write a newer local owner version:", name)
			}
			if conflicts, err := st.OwnerConflicts(ctx); err != nil || len(conflicts) != 0 {
				t.Fatal("local write did not end its conflict:", conflicts, err)
			}
			if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &before.Revision, Orbit: new(false)}); CodeOf(err) != Conflict {
				t.Fatal("a caller's stale revision did not conflict:", err)
			}
			if _, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{Name: "After"}); err != nil {
				t.Fatal(err)
			}
			if same, err := st.Settings(ctx); err != nil || same.Revision != cur.Revision || !same.ShowsOrbit() {
				t.Fatal("a no-op or stale patch changed settings:", same, err)
			}
			if _, err := svc.SetMachineName(ctx, Owner, MachineNameRequest{}); err != nil {
				t.Fatal(err)
			}
			cleared, err := st.OwnerDocument(ctx)
			if err != nil || cleared.Revision != after.Revision+1 {
				t.Fatal(cleared, err)
			}
			for _, e := range cleared.Entries {
				if e.Key == key && (e.Value != nil || !e.OwnerVersion.After(name.OwnerVersion)) {
					t.Fatal("clear did not write a newer tombstone:", e)
				}
			}
		})
	}
}
