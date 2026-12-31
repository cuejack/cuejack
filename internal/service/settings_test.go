package service

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func TestOwnerSettingLabels(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		"nestedDelegation": "Nested delegation", "keepExecutorSessions": "Keep executor sessions",
		"executorSleepAfter": "Put idle executors to sleep", "activityRetentionDays": "Keep activity of closed work",
		"relayURL": "Relay URL", "profiles/worker": "Enable profile worker", "defaultModes/codex": "Default mode for codex",
		"hostedLeaveOut/claude": "Left out of hosted claude sessions", "machineNames/mch_x": "Name of mch_x",
	} {
		if got := task.OwnerSettingLabel(key); got != want {
			t.Fatalf("%s: %s", key, got)
		}
	}
}

func TestOwnerSettingsView(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	if _, err := svc.OwnerSettings(ctx, Agent); CodeOf(err) != PermissionDenied {
		t.Fatal("agent reads owner metadata", err)
	}
	settings, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	svc.SetRunningSettings(settings)
	settings, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &settings.Revision, RelayURL: new("wss://changed.example"), OwnerWebPort: new(7654), NestedDelegation: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	view, err := svc.OwnerSettings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if view.Revision != settings.Revision || view.Fields["relayURL"].Class != "Owner" || view.Fields["relayURL"].AppliesAfterRestart || view.Fields["relayURL"].Running != nil || view.Fields["ownerWebPort"].Class != "This Mac" || string(view.Fields["ownerWebPort"].Running) != "0" || !view.Fields["ownerWebPort"].AppliesAfterRestart || view.Fields["nestedDelegation"].Running != nil {
		t.Fatalf("view: %+v", view)
	}
	// The rooms move to a new relay at once; a running ingress waits for the
	// daemon's next start.
	atStart := settings
	atStart.RelayURL, atStart.CloudIngress = "", true
	svc.SetRunningSettings(atStart)
	if view, err := svc.OwnerSettings(ctx, Owner); err != nil || !view.Fields["relayURL"].AppliesAfterRestart {
		t.Fatalf("with the ingress: %+v %v", view, err)
	}
	svc.SetRunningSettings(settings)
	view, err = svc.OwnerSettings(ctx, Owner)
	if err != nil || view.Fields["relayURL"].AppliesAfterRestart || view.Fields["ownerWebPort"].AppliesAfterRestart {
		t.Fatalf("after start: %+v %v", view, err)
	}
}
