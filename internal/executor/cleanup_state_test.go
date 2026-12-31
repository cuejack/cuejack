package executor_test

import (
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestCleanupRecordMapsToState(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		typ   string
		rec   host.SessionCleanup
		state string
		try   bool
	}{
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptDeferred}, task.CleanupPending, false},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptInterrupted, Auto: true}, task.CleanupPending, false},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptHarnessError, Error: "exit 1", Auto: true}, task.CleanupPending, true},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptHarnessError, Error: "exit 1"}, task.CleanupKept, false},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptStopped}, task.CleanupKept, false},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptNotAsked}, task.CleanupKept, false},
		{host.RecSessionKept, host.SessionCleanup{Reason: host.KeptNoSession}, task.CleanupKept, false},
		{host.RecSessionDeleted, host.SessionCleanup{SessionID: "h", Auto: true}, task.CleanupDeleted, true},
		{host.RecSessionDeleted, host.SessionCleanup{SessionID: "h", Note: "nothing left"}, task.CleanupDeleted, false},
	} {
		data, _ := json.Marshal(c.rec)
		o, ok, err := executor.Observe(plugins, host.Record{Type: c.typ, Seq: 3, Data: data})
		if err != nil || !ok || o.Kind != task.ObsCleanup || o.Cleanup != c.state || o.AutoTry != c.try {
			t.Errorf("%s %+v: %+v %v %v", c.typ, c.rec, o, ok, err)
		}
	}
}

func TestCleanupReadersAgree(t *testing.T) {
	t.Parallel()
	no, yes := false, true
	for _, state := range []string{"", task.CleanupPending, task.CleanupDeleted, task.CleanupKept} {
		for _, keep := range []*bool{nil, &no, &yes} {
			view := service.HarnessSession{Keep: keep, Cleanup: state, Detail: host.KeptDeferred}.Outcome()
			one := 1
			waits := executor.AutoPending(task.Session{KeepSession: keep, Cleanup: state, CleanupDetail: host.KeptDeferred, CleanupTries: &one})
			// An unknown count never waits, until the journal
			// gives the count.
			if executor.AutoPending(task.Session{KeepSession: keep, Cleanup: state}) {
				t.Errorf("%q with an unknown count waits", state)
			}
			if want := task.Outcome(state); view != want {
				t.Errorf("%q: view %q, want %q", state, view, want)
			}
			if state != "" && (view == task.CleanupPending) != waits {
				t.Errorf("%q keep %v: view %q, driver waits %v", state, keep, view, waits)
			}
			if state == "" && (view != task.CleanupPending || waits) {
				t.Errorf("nothing recorded: view %q, driver waits %v", view, waits)
			}
		}
	}
}
