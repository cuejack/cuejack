package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestRecordUnknownStateAndGates(t *testing.T) {
	e := newRecordsEnv(t)
	pid, start, _ := e.child()
	seen, _ := json.Marshal(sighting{pid, start})
	for _, status := range []any{nil, "", "unknown"} {
		e.write(pid, map[string]any{"procStart": start, "sessionId": "s1", "status": status, "updatedAt": time.Now().Add(time.Hour).UnixMilli()})
		if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended || o.Status != task.StatusUnverifiable || len(o.Sighting) == 0 {
			t.Fatal(o)
		}
	}
	for _, fields := range []map[string]any{{"version": "2.1.301"}, {"version": "2.2.0"}, {"pidDomain": "linux"}, {"version": nil}} {
		fields["procStart"] = start
		fields["sessionId"] = "s1"
		fields["status"] = "idle"
		e.write(pid, fields)
		if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended || o.Status != task.StatusUnverifiable || len(o.Sighting) > 0 {
			t.Fatal(o)
		}
	}
	e.write(pid, map[string]any{"procStart": start, "sessionId": "s1", "status": "idle"})
	if err := os.Chmod(recordPath(e.dir, pid), 0000); err != nil {
		t.Fatal(err)
	}
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended || o.Status != task.StatusUnverifiable {
		t.Fatal(o)
	}
	os.Chmod(recordPath(e.dir, pid), 0600)
	recordsOS = false
	defer func() { recordsOS = true }()
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended || o.Status != task.StatusUnverifiable || len(o.Sighting) > 0 {
		t.Fatal(o)
	}
}

func TestUncheckedReplacementRecord(t *testing.T) {
	e := newRecordsEnv(t)
	pid, start, _ := e.child()
	seen, _ := json.Marshal(sighting{pid, start})
	for _, fields := range []map[string]any{
		{"version": "2.2.0"}, {"version": "2.1.301"}, {"pidDomain": "linux"}, {"version": nil},
	} {
		fields["sessionId"] = "other"
		fields["procStart"] = start
		e.write(pid, fields)
		o := e.observe(harness.Target{Native: "s1", Sighting: seen})
		if o.Ended {
			t.Errorf("unchecked record supplied end evidence: fields=%v observation=%+v", fields, o)
		}
	}
}

// Records past the read bound leave the scan incomplete, so a live holder
// beyond it blocks the end. Every record inside the bound is excluded (the
// filler pids cannot exist, the old pid moved to another session), so only
// the bound keeps the end from being proven.
func TestTruncatedRecordScanBlocksEnd(t *testing.T) {
	e := newRecordsEnv(t)
	old, start, _ := e.child()
	current, currentStart, _ := e.child()
	seen, _ := json.Marshal(sighting{old, start})
	e.write(old, map[string]any{"procStart": start, "sessionId": "other"})
	e.write(current, map[string]any{"procStart": currentStart, "sessionId": "s1", "status": "busy"})
	// The filler pids are above the macOS pid range, so kill(pid, 0) says
	// no such process; their names sort before the live holder's, so the
	// holder is a record left out.
	last := strconv.Itoa(current) + ".json"
	for i := 0; i < maxRecords; i++ {
		pid := 10_000_000 + i
		if strconv.Itoa(pid)+".json" >= last {
			t.Skipf("pid %d sorts before every filler name", current)
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("filler pid %d: %v", pid, err)
		}
		e.write(pid, map[string]any{"procStart": "stale", "sessionId": fmt.Sprint("stale-", i)})
	}
	o := e.observe(harness.Target{Native: "s1", Sighting: seen})
	if o.Ended {
		t.Fatalf("a still-live resumed session beyond the read cap was ended: %+v", o)
	}
}

// A process check that fails is unknown, not absence: the live resume's
// record stays unresolved, so the dead old process gives no end evidence.
// A cancelled ctx makes every ps fail; kill(pid, 0) still proves the old
// pid dead.
func TestUnresolvedResumeGivesNoEnd(t *testing.T) {
	e := newRecordsEnv(t)
	old, start, kill := e.child()
	current, currentStart, _ := e.child()
	seen, _ := json.Marshal(sighting{old, start})
	e.write(current, map[string]any{"procStart": currentStart, "sessionId": "s1", "status": "busy"})
	kill()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if o := e.observeIn(ctx, harness.Target{Native: "s1", Sighting: seen}); o.Ended {
		t.Fatalf("an unresolved live resume was treated as absent: %+v", o)
	}
}

// A failed ps is unknown, not gone, so it gives no end evidence for a live
// sighted process. With every ps failing (a cancelled ctx) and no record, only
// the sighted process's check decides; with a working ps the same fixture ends
// (an exit in progress), which shows that the transcript and the scan admit an
// end.
func TestFailedPSIsNoEndEvidence(t *testing.T) {
	e := newRecordsEnv(t)
	pid, start, _ := e.child()
	seen, _ := json.Marshal(sighting{pid, start})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := checkProcess(ctx, pid, start); got != processUnknown {
		t.Fatalf("a failed ps classified the live child as %v", got)
	}
	if o := e.observeIn(ctx, harness.Target{Native: "s1", Sighting: seen}); o.Ended {
		t.Fatalf("a failed ps gave end evidence for a live session: %+v", o)
	}
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); !o.Ended {
		t.Fatalf("the control did not end: %+v", o)
	}
}
