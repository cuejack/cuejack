package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func ownerPatchJSON(t *testing.T, m *ownerMac, raw string) Settings {
	t.Helper()
	var p SettingsPatch
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	cur, err := m.s.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.Revision = &cur.Revision
	out, err := m.s.UpdateSettings(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Every moved field uses the same write, conflict, Use mine and tombstone
// path. A merge invalidates the PATCH revision; a repeated merge is inert.
func TestOwnerSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ key, first, second string }{
		{"profiles/worker", `{"profiles":{"worker":false}}`, `{"profiles":{"worker":true}}`},
		{"nestedDelegation", `{"nestedDelegation":false}`, `{"nestedDelegation":true}`},
		{"keepExecutorSessions", `{"keepExecutorSessions":false}`, `{"keepExecutorSessions":true}`},
		{"executorSleepAfter", `{"executorSleepAfter":0}`, `{"executorSleepAfter":17}`},
		{"activityRetentionDays", `{"activityRetentionDays":0}`, `{"activityRetentionDays":7}`},
		{"defaultModes/codex", `{"defaultModes":{"codex":"agent"}}`, `{"defaultModes":{"codex":"plan"}}`},
		{"relayURL", `{"relayURL":"wss://first.example"}`, `{"relayURL":"wss://second.example"}`},
		// The leave-out list is an owner entry per provider.
		{"hostedLeaveOut/claude", `{"hostedLeaveOut":{"claude":{"mcpServers":["a"]}}}`, `{"hostedLeaveOut":{"claude":{"plugins":["p@m"]}}}`},
	} {
		t.Run(c.key, func(t *testing.T) {
			ms := ownerMacs(t, idMini, idMBP)
			a, b := ms[0], ms[1]
			ctx := context.Background()
			before := ownerPatchJSON(t, a, c.first)
			b.mustPull(a)
			if b.entry(c.key).OwnerVersion != a.entry(c.key).OwnerVersion {
				t.Fatal("version did not travel")
			}
			ownerPatchJSON(t, b, c.second)
			a.mustPull(b)
			if got := a.conflicts(); len(got) != 1 || got[0].Key != c.key {
				t.Fatalf("conflict: %+v", got)
			}
			cur, err := a.s.Settings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			other, err := b.s.Settings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			cur.Revision, other.Revision = 0, 0
			if !reflect.DeepEqual(cur, other) {
				t.Fatalf("merged settings differ: %+v %+v", cur, other)
			}
			if _, err := a.s.UpdateSettings(ctx, SettingsPatch{Revision: &before.Revision, Orbit: new(bool)}); !errors.Is(err, ErrConflict) {
				t.Fatal("stale patch", err)
			}
			if out := a.mustPull(b); out.Changed != 0 || out.RetentionChanged {
				t.Fatal("repeated merge", out)
			}
			if err := a.s.ResolveOwnerConflict(ctx, c.key, true); err != nil {
				t.Fatal(err)
			}
			b.mustPull(a)
			restored, err := a.s.Settings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			before.Revision, restored.Revision = 0, 0
			if !reflect.DeepEqual(before, restored) {
				t.Fatalf("Use mine settings: %+v want %+v", restored, before)
			}
			if string(a.entry(c.key).Value) != string(b.entry(c.key).Value) {
				t.Fatal("Use mine did not travel")
			}
			// A newer tombstone restores the default and fences a stale entry.
			stale := a.entry(c.key)
			tombstone := stale
			tombstone.Value = nil
			tombstone.Wall++
			tombstone.Machine = idMBP
			if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{tombstone}); err != nil {
				t.Fatal(err)
			}
			if _, err := a.s.MergeOwner(ctx, a.pairings[idMBP], idMBP, []OwnerEntry{stale}); err != nil || a.entry(c.key).Value != nil {
				t.Fatal("stale revived value", err)
			}
			var body string
			if err := a.s.db.QueryRow(`SELECT body FROM settings`).Scan(&body); err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			json.Unmarshal([]byte(body), &fields)
			for key := range ownerFields {
				if _, ok := fields[key]; ok {
					t.Fatal("Owner value in local row", key)
				}
			}
		})
	}
}

func TestOwnerSettingsShapeAndLocalFields(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	a, b := ms[0], ms[1]
	ownerPatchJSON(t, a, `{"originators":{"codex":false},"keepAwake":"off","orbit":false,"menuBarMotion":"strip","remoteMCPPort":7420,"ownerWebPort":7421,"ownerWebHosts":["mini.example"],"cloudIngress":true}`)
	if len(a.doc().Entries) != 0 {
		t.Fatal("This Mac fields entered owner document", a.doc())
	}
	if mine, err := a.s.Settings(ctx); err != nil || mine.ShowsOrbit() || mine.MenuBarMotionMode() != MenuBarMotionStrip {
		t.Fatalf("the orbit switch or the menu bar motion was not kept on this Mac: %+v %v", mine, err)
	}
	b.mustPull(a)
	got, err := b.s.Settings(ctx)
	if err != nil || !got.KeepsAwake() || !got.ShowsOrbit() || got.MenuBarMotionMode() != MenuBarMotionIsland || got.RemoteMCPPort != 0 || got.OwnerWebPort != 0 || len(got.OwnerWebHosts) > 0 || got.CloudIngress || len(got.Originators) > 0 {
		t.Fatalf("This Mac fields travelled: %+v %v", got, err)
	}
	// A value out of this build's range is skipped the same way.
	ownerPatchJSON(t, b, `{"activityRetentionDays":30}`)
	before := b.doc()
	wall := ownerClockNow() + 1000
	for _, bad := range []OwnerEntry{
		{Key: "activityRetentionDays", Value: json.RawMessage(`5000`)},
		{Key: "profiles/worker", Value: json.RawMessage(`{}`)},
		{Key: "nestedDelegation", Value: json.RawMessage(`{}`)},
		{Key: "keepExecutorSessions", Value: json.RawMessage(`{}`)},
		{Key: "executorSleepAfter", Value: json.RawMessage(`{}`)},
		{Key: "defaultModes/codex", Value: json.RawMessage(`{}`)},
		{Key: "relayURL", Value: json.RawMessage(`{}`)},
	} {
		wall++
		bad.OwnerVersion = OwnerVersion{Wall: wall, Machine: idMini}
		rename := OwnerEntry{Key: OwnerMachineNames + idX, Value: json.RawMessage(`"Renamed ` + bad.Key + `"`), OwnerVersion: bad.OwnerVersion}
		out, err := b.s.MergeOwner(ctx, b.pairings[idMini], idMini, []OwnerEntry{bad, rename})
		if err != nil || out.Changed != 1 || len(out.Skipped) != 1 || out.Skipped[0] != bad.Key || !reflect.DeepEqual(entryOf(b.doc(), bad.Key), entryOf(before, bad.Key)) || b.names()[idX] != "Renamed "+bad.Key {
			t.Fatalf("bad %s: %+v %v %v", bad.Key, out, err, b.names())
		}
	}
	// A peer may supply more than the local 64-name bound. It must not
	// prevent an unrelated Owner setting write on this Mac.
	var names []OwnerEntry
	for i := range 65 {
		names = append(names, OwnerEntry{Key: OwnerMachineNames + fmt.Sprintf("mch_%032x", i+1), Value: json.RawMessage(`"Peer name"`), OwnerVersion: OwnerVersion{Wall: 5, Machine: idMini}})
	}
	if _, err := b.s.MergeOwner(ctx, b.pairings[idMini], idMini, names); err != nil {
		t.Fatal(err)
	}
	ownerPatchJSON(t, b, `{"activityRetentionDays":7}`)
	// Local catalog absence does not reject a policy from another Mac.
	ownerPatchJSON(t, a, `{"profiles":{"not-installed":false},"defaultModes":{"other":"other-mode"}}`)
	b.mustPull(a)
	got, err = b.s.Settings(ctx)
	if err != nil || got.Profiles["not-installed"] || got.DefaultModes["other"] != "other-mode" {
		t.Fatalf("catalog-dependent merge: %+v %v", got, err)
	}
}

func entryOf(doc OwnerDocument, key string) OwnerEntry {
	for _, e := range doc.Entries {
		if e.Key == key {
			return e
		}
	}
	return OwnerEntry{}
}

// An unknown key of a peer's document is left out: no skip, no change.
func TestOwnerUnknownKeyIsLeftOut(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	b := ms[0]
	before, err := b.s.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unknown := OwnerEntry{Key: "noSuchSetting", Value: json.RawMessage(`"all"`), OwnerVersion: OwnerVersion{Wall: ownerClockNow() + 1000, Machine: idMBP}}
	out, err := b.s.MergeOwner(ctx, b.pairings[idMBP], idMBP, []OwnerEntry{unknown})
	if err != nil || out.Changed != 0 || len(out.Skipped) != 0 {
		t.Fatalf("merge: %+v %v", out, err)
	}
	if e := entryOf(b.doc(), "noSuchSetting"); e.Key != "" {
		t.Fatalf("stored: %+v", e)
	}
	after, err := b.s.Settings(ctx)
	if err != nil || after.Revision != before.Revision {
		t.Fatalf("settings changed: %+v %+v %v", before, after, err)
	}
}

func TestLeaveOutShape(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]bool{`{"mcpServers":["a"]}`: true, `{"later":1}`: true, `[]`: false, `"x"`: false, `null`: false,
		`{"a":"` + string(make([]byte, MaxLeaveOutBytes)) + `"}`: false} {
		if known, ok := ownerKnown("hostedLeaveOut/claude", json.RawMessage(value)); !known || ok != want {
			t.Fatalf("%.40s: known %v ok %v", value, known, ok)
		}
	}
	ms := ownerMacs(t, idMini)
	ownerPatchJSON(t, ms[0], `{"hostedLeaveOut":{"claude":{"mcpServers":["a"]}}}`)
	out := ownerPatchJSON(t, ms[0], `{"hostedLeaveOut":{"claude":""}}`)
	if _, ok := out.HostedLeaveOut["claude"]; ok {
		t.Fatalf("not removed: %s", out.HostedLeaveOut["claude"])
	}
	cur, _ := ms[0].s.Settings(context.Background())
	if _, err := ms[0].s.UpdateSettings(context.Background(), SettingsPatch{Revision: &cur.Revision, HostedLeaveOut: map[string]json.RawMessage{"claude": json.RawMessage(`["a"]`)}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a list that is no object: %v", err)
	}
}

// Saving a value a key already has is no edit: A's repeated 7
// keeps its old version, so B's 30, unseen by A, wins on both machines, and
// a conflict record stays. A first write, a removal and Use mine still write.
func TestOwnerEqualSaveIsNoEdit(t *testing.T) {
	ctx := context.Background()
	ms := ownerMacs(t, idMini, idMBP)
	a, b := ms[0], ms[1]
	retention := func(m *ownerMac) int {
		t.Helper()
		st, err := m.s.Settings(ctx)
		if err != nil || st.ActivityRetentionDays == nil {
			t.Fatal(err, st.ActivityRetentionDays)
		}
		return *st.ActivityRetentionDays
	}
	// A first write takes a version, even of a default value.
	clockAt(t, 1000)
	ownerPatchJSON(t, a, `{"activityRetentionDays":7,"nestedDelegation":false,"hostedLeaveOut":{"claude":{"mcpServers":["a"],"plugins":["p@m"]}}}`)
	if a.entry("nestedDelegation").Wall != 1000 {
		t.Fatal("first write of a default value", a.entry("nestedDelegation"))
	}
	first := a.entry("activityRetentionDays").OwnerVersion
	b.mustPull(a)
	clockAt(t, 2000)
	ownerPatchJSON(t, b, `{"activityRetentionDays":30}`)
	clockAt(t, 3000)
	ownerPatchJSON(t, a, `{"activityRetentionDays":7,"hostedLeaveOut":{"claude":{"plugins":["p@m"],"mcpServers":["a"]}}}`)
	if got := a.entry("activityRetentionDays").OwnerVersion; got != first {
		t.Fatalf("an equal save took a new version: %+v", got)
	}
	if got := a.entry("hostedLeaveOut/claude").Wall; got != 1000 {
		t.Fatal("an equal leave-out list in another member order took a new version", got)
	}
	a.mustPull(b)
	b.mustPull(a)
	if retention(a) != 30 || retention(b) != 30 {
		t.Fatal("B's edit lost to an equal save", retention(a), retention(b))
	}
	// An equal save keeps the conflict record; a different value ends it.
	if got := a.conflicts(); len(got) != 1 || got[0].Key != "activityRetentionDays" {
		t.Fatalf("conflict: %+v", got)
	}
	ownerPatchJSON(t, a, `{"activityRetentionDays":30}`)
	if got := a.conflicts(); len(got) != 1 {
		t.Fatalf("an equal save ended the conflict: %+v", got)
	}
	// Use mine writes the recorded value as the newest edit.
	clockAt(t, 4000)
	if err := a.s.ResolveOwnerConflict(ctx, "activityRetentionDays", true); err != nil {
		t.Fatal(err)
	}
	b.mustPull(a)
	if retention(a) != 7 || retention(b) != 7 || a.entry("activityRetentionDays").Wall != 4000 {
		t.Fatal("Use mine", retention(a), retention(b))
	}
	// A removal writes and wins, also a removal of a removed key.
	clockAt(t, 5000)
	ownerPatchJSON(t, a, `{"defaultModes":{"codex":"plan"}}`)
	b.mustPull(a)
	clockAt(t, 6000)
	ownerPatchJSON(t, b, `{"defaultModes":{"codex":""}}`)
	if e := b.entry("defaultModes/codex"); e.Value != nil || e.Wall != 6000 {
		t.Fatal("removal", e)
	}
	a.mustPull(b)
	clockAt(t, 7000)
	ownerPatchJSON(t, a, `{"defaultModes":{"codex":""}}`)
	if e := a.entry("defaultModes/codex"); e.Value != nil || e.Wall != 7000 {
		t.Fatal("a removal of a removed key", e)
	}
}

// The menu bar icon motion takes one of its three words; Island is the
// default, and the removed Panel mode's stored "panel" reads as Island.
func TestMenuBarMotionSettingWords(t *testing.T) {
	ms := ownerMacs(t, idMini)
	ctx := context.Background()
	cur, _ := ms[0].s.Settings(ctx)
	if cur.MenuBarMotionMode() != MenuBarMotionIsland {
		t.Fatalf("default %q", cur.MenuBarMotionMode())
	}
	// A "panel" persisted by an older build reads as "island" on the one
	// shared read, the raw field too (the page's select shows it), also
	// after an unrelated change rewrites the row.
	if _, err := ms[0].s.exec(ctx, `UPDATE settings SET body=json_set(body,'$.menuBarMotion','panel') WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if got, err := ms[0].s.Settings(ctx); err != nil || got.MenuBarMotion != MenuBarMotionIsland {
		t.Fatalf("a stored panel reads %q, %v", got.MenuBarMotion, err)
	}
	if out := ownerPatchJSON(t, ms[0], `{"orbit":false}`); out.MenuBarMotion != MenuBarMotionIsland {
		t.Fatalf("after an unrelated change: %q", out.MenuBarMotion)
	}
	cur, _ = ms[0].s.Settings(ctx)
	for _, bad := range []string{"", "spin", "Panel", "panel"} {
		if _, err := ms[0].s.UpdateSettings(ctx, SettingsPatch{Revision: &cur.Revision, MenuBarMotion: &bad}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if out := ownerPatchJSON(t, ms[0], `{"menuBarMotion":"off"}`); out.MenuBarMotionMode() != MenuBarMotionOff {
		t.Fatalf("off: %+v", out)
	}
	if out := ownerPatchJSON(t, ms[0], `{"menuBarMotion":"island"}`); out.MenuBarMotionMode() != MenuBarMotionIsland {
		t.Fatalf("island: %+v", out)
	}
}
