package claude

import (
	"encoding/json"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"os"
	"testing"
)

func TestPositiveHolderSurvivesUnknowns(t *testing.T) {
	e := newRecordsEnv(t)
	old, start, kill := e.child()
	current, currentStart, _ := e.child()
	unknown, unknownStart, _ := e.child()
	seen, _ := json.Marshal(sighting{old, start})
	kill()
	e.write(current, map[string]any{"procStart": currentStart, "sessionId": "s1", "status": "busy"})
	e.write(unknown, map[string]any{"procStart": unknownStart, "sessionId": "unrelated", "version": "2.2.0"})
	// The failed read makes the scan incomplete, but cannot erase a positive holder.
	if err := os.WriteFile(recordPath(e.dir, old), []byte(`{"pid":`), 0600); err != nil {
		t.Fatal(err)
	}
	o := e.observe(harness.Target{Native: "s1", Sighting: seen, Silent: true})
	var got sighting
	if o.Ended || o.Status != task.StatusWorking || json.Unmarshal(o.Sighting, &got) != nil || got.PID != current {
		t.Fatalf("positive holder lost: %+v", o)
	}
}

// A record of another live session is excluded only when it passes the
// gate, names its session and its process is the same one; an ungated
// record (the first three cases, each with the child's real procStart, so
// only the gate fails), a procStart that differs, or a missing session id
// leave it unresolved and block the end.
func TestUnrelatedUnknownRecordBlocksEnd(t *testing.T) {
	e := newRecordsEnv(t)
	old, start, kill := e.child()
	other, otherStart, killOther := e.child()
	seen, _ := json.Marshal(sighting{old, start})
	kill()
	for _, fields := range []map[string]any{
		{"sessionId": "s2", "procStart": otherStart, "version": "2.2.0"},
		{"sessionId": "s2", "procStart": otherStart, "version": nil},
		{"sessionId": "s2", "procStart": otherStart, "pidDomain": "linux"},
		{"sessionId": "s2", "procStart": "stale start"},
		{"procStart": otherStart},
		{"sessionId": "s2"},
	} {
		e.write(other, fields)
		if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended {
			t.Errorf("unknown unrelated record supplied absence proof: %v %+v", fields, o)
		}
	}
	// A checked record of a different live session is positive exclusion.
	e.write(other, map[string]any{"sessionId": "s2", "procStart": otherStart})
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); !o.Ended {
		t.Fatalf("positive exclusion not recognized: %+v", o)
	}
	// Once the pid is confirmed dead, excluded does not depend on the record gate.
	killOther()
	e.write(other, map[string]any{"version": "2.2.0"})
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); !o.Ended {
		t.Fatalf("dead pid not excluded: %+v", o)
	}
}

func TestPIDReuseRequiresResolvedNewRecord(t *testing.T) {
	e := newRecordsEnv(t)
	pid, start, _ := e.child()
	seen, _ := json.Marshal(sighting{pid, "former process start"})
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": "former process start"})
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); o.Ended {
		t.Fatal("stale record at reused pid was excluded", o)
	}
	e.write(pid, map[string]any{"sessionId": "s2", "procStart": start})
	if o := e.observe(harness.Target{Native: "s1", Sighting: seen}); !o.Ended {
		t.Fatal("resolved reuse did not supply end evidence", o)
	}
}
