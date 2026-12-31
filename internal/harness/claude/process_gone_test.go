package claude

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestProcessGoneSeparatesReusedPIDFromLiveHolder(t *testing.T) {
	e := newRecordsEnv(t)
	pid, actualStart, _ := e.child()
	actual, err := time.Parse(time.ANSIC, actualStart)
	if err != nil {
		t.Fatal(err)
	}
	prior := actual.Add(-time.Minute).Format(time.ANSIC)
	seen, _ := json.Marshal(sighting{pid, prior})
	addr, _ := json.Marshal(Address{TranscriptPath: filepath.Join(e.dir, "projects", "-work", "spare.jsonl")})
	target := harness.Target{Native: "spare", Address: addr, Sighting: seen}
	e.write(pid, map[string]any{"sessionId": "different", "procStart": actualStart})
	if got := e.observe(target); !got.ProcessGone || got.Ended {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := e.observeIn(ctx, target); got.ProcessGone || got.Ended {
		t.Fatalf("a failed ps was used as evidence: %+v", got)
	}
	e.write(pid, map[string]any{"sessionId": "spare", "procStart": actualStart})
	if got := e.observe(target); got.ProcessGone || got.Ended || got.Sighting == nil {
		t.Fatalf("a live holder did not win: %+v", got)
	}
}
