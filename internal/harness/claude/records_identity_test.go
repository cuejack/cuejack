package claude

import (
	"encoding/json"
	"github.com/cuejack/cuejack/internal/harness"
	"testing"
)

func TestRecordMissingIdentityIsUnresolved(t *testing.T) {
	e := newRecordsEnv(t)
	old, start, kill := e.child()
	current, currentStart, _ := e.child()
	seen, _ := json.Marshal(sighting{old, start})
	kill()
	// The live resume's record is parseable but its session identity is not available.
	e.write(current, map[string]any{"procStart": currentStart, "status": "busy"})
	o := e.observe(harness.Target{Native: "s1", Sighting: seen})
	if o.Ended {
		t.Fatalf("record with unknown session identity supplied absence proof: %+v", o)
	}
}
