package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
)

const usageResult = `{"note":"PRIVATE-NOTE","usage":{"inputTokens":11,"outputTokens":7,"comment":"PRIVATE-NOTE"},
"_meta":{"quota":{"model_usage":[{"model":"model-a","token_count":{"inputTokens":5},"prompt":"PRIVATE-NOTE"}]}}}`

func usageProjection() *harness.UsageProjection {
	return &harness.UsageProjection{ID: "fake.1", Paths: []harness.UsagePath{
		{Path: "usage.inputTokens", Type: harness.SlotNumber},
		{Path: "usage.outputTokens", Type: harness.SlotNumber},
		{Path: "_meta.quota.model_usage.*.model", Type: harness.SlotString},
		{Path: "_meta.quota.model_usage.*.token_count.inputTokens", Type: harness.SlotNumber},
	}}
}

func (e *env) setResult(body string) {
	e.t.Helper()
	path := filepath.Join(e.agent, "prompt-result.json")
	if body == "" {
		_ = os.Remove(path)
		return
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// endUsage runs one turn to its end and returns the usage part of its
// turn_end record.
func (e *env) endUsage(n int, text string) map[string]any {
	e.t.Helper()
	id := string(rune('0' + n))
	e.mustPrompt("task-"+id, "att-"+id, "nonce-usage-"+id, text)
	e.eventually("turn end "+id, func() bool { return e.count(host.RecTurnEnd) == n })
	u, _ := e.last(host.RecTurnEnd)["usage"].(map[string]any)
	if u == nil {
		e.t.Fatalf("turn_end %d has no usage part:\n%s", n, e.dump())
	}
	return u
}

func TestTurnEndKeepsUsage(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.UsageProjection = usageProjection() })
	e.setResult(usageResult)
	e.start()
	u := e.endUsage(1, "just answer")
	if u["seen"] != host.UsageKept || u["adapter"] != "cuejack-fake-agent" || u["adapterVersion"] != "0" || u["projection"] != "fake.1" || u["afterStart"] != nil {
		t.Fatalf("usage 1 = %v", u)
	}
	if values, _ := u["values"].([]any); len(values) != 4 {
		t.Fatalf("usage 1 values = %v", u["values"])
	}
	if d, _ := u["dropped"].(float64); d != 4 { // stopReason, note, comment, prompt
		t.Fatalf("usage 1 dropped = %v", u["dropped"])
	}
	// The model is stated, or stated unknown: never left open.
	if model, _ := u["model"].(string); (model == "") != (u["modelUnknown"] == true) {
		t.Fatalf("usage 1 model = %v, modelUnknown = %v", u["model"], u["modelUnknown"])
	}
	// An answer without usage, a failed prompt and a cancelled turn each
	// say that nothing was seen.
	e.setResult("")
	if u := e.endUsage(2, "just answer"); u["seen"] != host.UsageNone || u["values"] != nil || u["projection"] != "fake.1" {
		t.Fatalf("usage 2 = %v", u)
	}
	e.setResult(usageResult)
	if u := e.endUsage(3, "fake:api-error"); u["seen"] != host.UsageNone || u["values"] != nil {
		t.Fatalf("usage 3 (failed prompt) = %v", u)
	}
	// After a host restart the new adapter loads or resumes the session:
	// the first end says so, the second does not.
	e.eventually("idle 3", func() bool { return e.count(host.RecIdle) == 3 })
	e.killHost()
	e.start()
	u = e.endUsage(4, "just answer")
	if (u["afterStart"] != harness.AfterLoad && u["afterStart"] != harness.AfterResume) || u["adapter"] != "cuejack-fake-agent" || u["seen"] != host.UsageKept {
		t.Fatalf("usage 4 (after a restart) = %v", u)
	}
	if u := e.endUsage(5, "just answer"); u["afterStart"] != nil || u["seen"] != host.UsageKept {
		t.Fatalf("usage 5 = %v", u)
	}
	b, err := os.ReadFile(filepath.Join(e.dir, host.JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "PRIVATE-NOTE") {
		t.Fatalf("text outside the projection reached the journal")
	}
}

func TestTurnEndWithoutProjection(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.setResult(usageResult)
	e.start()
	u := e.endUsage(1, "just answer")
	if u["seen"] != host.UsageNone || u["projection"] != nil || u["values"] != nil || u["adapter"] != "cuejack-fake-agent" {
		t.Fatalf("usage = %v", u)
	}
	b, _ := os.ReadFile(filepath.Join(e.dir, host.JournalFile))
	if strings.Contains(string(b), "PRIVATE-NOTE") {
		t.Fatalf("an answer's text reached the journal without a projection")
	}
}
