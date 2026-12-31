package rc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

// The existing native channel writes the same versioned Owner entries
// as PATCH; a stale revision is 409. Start fields show stored and running.
func TestSettingsFromDevice(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	ctx := context.Background()
	read := func() service.SettingsView {
		t.Helper()
		body := p.expect("settings", "settings.get", `{}`, 200)
		var v service.SettingsView
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	view := read()
	if view.Fields["activityRetentionDays"].Class != "Owner" || view.Fields["originators"].Class != "This Mac" || view.Fields["profiles"].Class != "Owner" {
		t.Fatal("classes", view)
	}
	patch := service.SettingsPatch{Revision: &view.Revision, ActivityRetentionDays: new(7), NestedDelegation: new(true), RelayURL: new("wss://phone.example"), Orbit: new(false)}
	body, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	p.expect("write", "settings.update", string(body), 200)
	p.expect("stale", "settings.update", string(body), 409)
	view = read()
	if f := view.Fields["activityRetentionDays"]; f.Class != "Owner" || string(f.Stored) != `7` || f.Running != nil {
		t.Fatal(f)
	}
	if _, ok := view.Fields["notificationMode"]; ok {
		t.Fatal("the removed notification mode is shown", view.Fields)
	}
	relay := view.Fields["relayURL"]
	if string(relay.Stored) != `"wss://phone.example"` || relay.AppliesAfterRestart || view.Fields["orbit"].Class != "This Mac" {
		t.Fatal("start fields", view)
	}
	doc, err := r.st.OwnerDocument(ctx)
	if err != nil || len(doc.Entries) != 3 {
		t.Fatalf("Owner writes: %+v %v", doc, err)
	}
	for _, e := range doc.Entries {
		if e.Wall == 0 {
			t.Fatal("device write has no clock", e)
		}
	}
	// settings reads are not part of the freely streamed status view.
	status := p.expect("status", "status.read", ``, 200)
	var fields map[string]json.RawMessage
	json.Unmarshal([]byte(status), &fields)
	if _, ok := fields["machines"]; ok {
		t.Fatal("removed page hints remain")
	}
}
