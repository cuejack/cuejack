package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
)

func TestSlowHeadCheckDoesNotHoldTheHost(t *testing.T) {
	e := newEnv(t, nil)
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	script := `#!/bin/sh
: > "$REVIEW180_STARTED"
exec /bin/sleep 30
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	e.start("PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "REVIEW180_STARTED="+started)
	e.mustPrompt("task-review", "att-review", "nonce-review", "just answer")
	e.phase(host.PhaseEnded)
	type answer struct {
		raw json.RawMessage
		err error
	}
	done := make(chan answer, 1)
	start := time.Now()
	go func() {
		r, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: host.Report{AttemptID: "att-review", Outcome: "succeeded", Summary: "slow git", Typed: outputs.Typed{Head: strings.Repeat("a", 40)}}})
		done <- answer{r, err}
	}()
	e.eventually("git started", func() bool { _, err := os.Stat(started); return err == nil })
	helloStart := time.Now()
	if _, err := e.hello(); err != nil {
		t.Fatal(err)
	}
	helloTime := time.Since(helloStart)
	select {
	case a := <-done:
		var r host.ReportResult
		if a.err != nil || json.Unmarshal(a.raw, &r) != nil || !strings.Contains(r.HeadUnverified, "timed out after 5s") {
			t.Fatalf("result %s %v", a.raw, a.err)
		}
		t.Logf("host hello during git=%s; report=%s; mark=%q", helloTime, time.Since(start), r.HeadUnverified)
		if helloTime > 3*time.Second {
			t.Fatalf("host blocked: %s", helloTime)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("report did not time out")
	}
}

func TestHeadMarkSurvivesHostRestart(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-replay", "att-replay", "nonce-replay", "just answer")
	e.phase(host.PhaseEnded)
	r := host.Report{AttemptID: "att-replay", Outcome: "succeeded", Summary: "durable report", Typed: outputs.Typed{Head: strings.Repeat("a", 40), HeadUnverified: "forged"}}
	params := host.ReportParams{Incarnation: "inc_test", Report: r}
	raw, err := e.call2(host.MethodReport, params)
	if err != nil {
		t.Fatal(err)
	}
	var first host.ReportResult
	if err := json.Unmarshal(raw, &first); err != nil || first.HeadUnverified == "" {
		t.Fatal(string(raw), err)
	}
	if n := e.count(host.RecReport); n != 1 {
		t.Fatal(n)
	}
	e.killHost()
	e.start()
	raw, err = e.call2(host.MethodReport, params)
	if err != nil {
		t.Fatal(err)
	}
	var second host.ReportResult
	if err := json.Unmarshal(raw, &second); err != nil || !second.Duplicate || second.Seq != first.Seq {
		t.Fatal(string(raw), err)
	}
	if n := e.count(host.RecReport); n != 1 {
		t.Fatal(n)
	}
	rec := e.last(host.RecReport)
	rep := rec["report"].(map[string]any)
	if rep["headUnverified"] != first.HeadUnverified {
		t.Fatal(rec)
	}
	t.Logf("after restart: one durable report seq=%d mark=%q; retry duplicate=%v", first.Seq, first.HeadUnverified, second.Duplicate)
}
