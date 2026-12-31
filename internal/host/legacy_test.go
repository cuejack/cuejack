package host_test

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

// legacyTurn makes the upgrade case of a legacy resolve fence: a turn runs,
// its host and adapter die, and the journal holds a recorded descendant whose
// pid an unrelated live process now has. With legacy its start is in the old
// local-time form, which no reading can compare; else it is a current-form
// start that differs from the holder's. It returns the restarted env and the
// unrelated process.
func legacyTurn(t *testing.T, legacy bool, start string) (*env, host.Proc) {
	t.Helper()
	e := newEnv(t, func(s *host.Spec) { s.RecoveryMillis = 50 })
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-legacy-1", "fake:slow")
	e.phase(host.PhaseRunning)
	// The adapter has the prompt, so its history replays the nonce.
	e.eventually("prompt received", func() bool { return e.promptsSent("nonce-legacy-1") == 1 })
	e.killHost()
	group := int(e.last(host.RecAdapterStarted)["pgid"].(float64))
	e.killOwned("agent")
	e.eventually("adapter group gone", func() bool { return syscall.Kill(-group, 0) == syscall.ESRCH })
	unrelated, _ := sleeper(t)
	recorded := unrelated
	switch {
	case start == sameStart:
	case start != "":
		recorded.Start = start
	case legacy:
		recorded.Start = "Tue Nov 3 00:00:00 2020"
	default:
		recorded.Start = "2020-11-03T00:00:00Z"
	}
	e.appendRecord(host.RecAdapterProcesses, map[string]any{"adapterPid": group, "procs": []host.Proc{recorded}})
	e.start()
	return e, unrelated
}

// confirmStopped is the delete-only host's flag of the owner's
// confirmation (cuejack __host --delete --confirm-stopped).
const confirmStopped = "--confirm-stopped"

// sameStart records the unrelated process with its own identity: visible.
const sameStart = "same"

func (e *env) appendRecord(typ string, data any) {
	e.t.Helper()
	j, _, err := host.OpenJournal(filepath.Join(e.dir, host.JournalFile))
	if err != nil {
		e.t.Fatal(err)
	}
	defer j.Close()
	if _, err := j.Append(typ, 0, data); err != nil {
		e.t.Fatal(err)
	}
	if err := j.Sync(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) resolveConfirmed() {
	e.t.Helper()
	var v host.TurnView
	err := e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"),
		Reason: "the owner verified that the old work stopped; the pid was reused", ConfirmStopped: true}, &v)
	if err != nil || v.Phase != host.PhaseResolved {
		e.t.Fatalf("resolve: %+v %v", v, err)
	}
}

func alive(t *testing.T, p host.Proc) {
	t.Helper()
	if err := syscall.Kill(p.PID, 0); err != nil {
		t.Fatalf("the unrelated process was signalled: %v", err)
	}
}

// An owner's confirmed resolution of a turn whose only open evidence is an
// old-form record settles it in the journal: the next prompt, a restart and
// the delete-only host no longer wait for the unrelated process, which is
// never signalled. The same stale record in the current form is a reused
// pid, gone without the owner.
func TestLegacyResolveSettlesTheAdapterFence(t *testing.T) {
	t.Parallel()
	t.Run("current form needs no owner", func(t *testing.T) {
		t.Parallel()
		e, unrelated := legacyTurn(t, false, "")
		e.phase(host.PhaseInterrupted)
		if _, err := e.prompt("task-2", "att-2", "nonce-legacy-2", "next"); err != nil {
			t.Fatal(err)
		}
		e.phase(host.PhaseEnded)
		alive(t, unrelated)
	})
	t.Run("next prompt", func(t *testing.T) {
		t.Parallel()
		e, unrelated := legacyTurn(t, true, "")
		e.phase(host.PhaseUncertain)
		e.resolveConfirmed()
		if s := e.last(host.RecResolved)["settled"]; s == nil || len(s.([]any)) != 1 {
			t.Fatalf("resolved record settles %v", s)
		}
		if _, err := e.prompt("task-2", "att-2", "nonce-legacy-2", "next"); err != nil {
			t.Fatalf("owner resolved but the next prompt is blocked: %v", err)
		}
		e.phase(host.PhaseEnded)
		alive(t, unrelated)
	})
	t.Run("restart", func(t *testing.T) {
		t.Parallel()
		e, unrelated := legacyTurn(t, true, "")
		e.phase(host.PhaseUncertain)
		e.resolveConfirmed()
		e.killHost()
		e.start()
		if _, err := e.prompt("task-2", "att-2", "nonce-legacy-2", "next"); err != nil {
			t.Fatalf("blocked after a restart: %v", err)
		}
		e.phase(host.PhaseEnded)
		alive(t, unrelated)
	})
	t.Run("delete-only host", func(t *testing.T) {
		t.Parallel()
		e, unrelated := legacyTurn(t, true, "")
		e.phase(host.PhaseUncertain)
		e.resolveConfirmed()
		e.killHost()
		e.appendRecord(host.RecClosed, nil)
		if err := e.deleteOnlyErr(); err != nil {
			t.Fatalf("delete-only host blocked: %v", err)
		}
		alive(t, unrelated)
	})
}

// A closed session whose only open evidence is an old-form record has the
// owner's purge path: without confirmStopped the delete-only host refuses
// and says why; with it, it journals the settlement and deletes. The
// unrelated process is never signalled.
func TestLegacyEvidenceOfAClosedSessionNeedsPurgeConfirmation(t *testing.T) {
	t.Parallel()
	e, unrelated := legacyTurn(t, true, "")
	e.phase(host.PhaseUncertain)
	e.killHost()
	e.appendRecord(host.RecClosed, nil)
	err := e.deleteOnlyErr()
	if err == nil || !strings.Contains(err.Error(), "older form") || !strings.Contains(err.Error(), "confirmStopped") {
		t.Fatalf("delete without confirmation: %v", err)
	}
	if n := e.count(host.RecProcessesSettled); n != 0 {
		t.Fatalf("settled without the owner: %d", n)
	}
	if err := e.deleteOnlyErr(confirmStopped); err != nil {
		t.Fatalf("delete with confirmation: %v", err)
	}
	if n := e.count(host.RecProcessesSettled); n != 1 {
		t.Fatalf("settlements = %d", n)
	}
	alive(t, unrelated)
}

// A live process recorded with its current-form identity still blocks
// with the owner's assertion: resolve conflicts, and the confirmed delete
// refuses. It is never signalled.
func TestConfirmationNeverSettlesAVisibleProcess(t *testing.T) {
	t.Parallel()
	e, unrelated := legacyTurn(t, false, sameStart)
	e.phase(host.PhaseUncertain)
	var v host.TurnView
	err := e.call(host.MethodResolve, host.ResolveParams{Control: ctl("task-1", "att-1"), Reason: "asserted", ConfirmStopped: true}, &v)
	if err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("resolve of a visible process: %+v %v", v, err)
	}
	e.killHost()
	e.appendRecord(host.RecClosed, nil)
	if err := e.deleteOnlyErr(confirmStopped); err == nil {
		t.Fatal("a confirmed delete went on while a recorded process is visible")
	}
	if n := e.count(host.RecProcessesSettled); n != 0 {
		t.Fatalf("settlements = %d", n)
	}
	alive(t, unrelated)
}
