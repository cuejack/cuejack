package appkit

import (
	"testing"
	"time"
)

func TestIconRefreshSkipsIdleIterations(t *testing.T) {
	var refresh iconRefresh
	now := time.Unix(100, 0)
	if !refresh.due(now, "idle") {
		t.Fatal("startup image was skipped")
	}
	for i := 1; i < 100; i++ {
		if refresh.due(now.Add(time.Duration(i)*time.Millisecond), "idle") {
			t.Fatal("unchanged iteration reached native appearance/image work")
		}
	}
	if !refresh.due(now.Add(100*time.Millisecond), "needs-you") {
		t.Fatal("data change did not immediately refresh image")
	}
	if refresh.due(now.Add(time.Second), "needs-you") {
		t.Fatal("appearance checked less than a second after data change")
	}
	if !refresh.due(now.Add(1100*time.Millisecond), "needs-you") {
		t.Fatal("appearance change without new data cannot be observed")
	}
}

func TestStatusImageAppearance(t *testing.T) {
	for _, tc := range []struct {
		state    string
		dark     bool
		name     string
		template bool
	}{
		{"idle", false, "menubar-idle", true},
		{"idle", true, "menubar-idle", true},
		{"working", false, "menubar-working", true},
		{"working", true, "menubar-working", true},
		{"needs-you", false, "menubar-needs-you", false},
		{"needs-you", true, "menubar-needs-you-dark", false},
		// Appearance changes back without a task-state change.
		{"needs-you", false, "menubar-needs-you", false},
	} {
		name, template := statusImage(tc.state, tc.dark)
		if name != tc.name || template != tc.template {
			t.Errorf("state=%s dark=%t: got (%s, %t), want (%s, %t)", tc.state, tc.dark, name, template, tc.name, tc.template)
		}
	}
}
