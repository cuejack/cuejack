package host_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
)

// A swarm member that is not the finalizer hands in by message: the host
// refuses its task_done with the way to hand in, journals no report, and
// still refuses it after a restart (the prompt's record keeps it). A turn
// without HandInTo (the finalizer, any other executor) reports as before.
func TestSwarmMemberReportIsRefused(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	member := host.PromptParams{Control: ctl("task-m", "att-m"), Nonce: "nonce-member", Text: "just answer", HandInTo: "modeler"}
	var v host.TurnView
	if err := e.call(host.MethodPrompt, member, &v); err != nil {
		t.Fatal(err)
	}
	// A repeat of the prompt must name the same finalizer: an exact repeat
	// returns the turn, a changed or empty HandInTo conflicts.
	repeat := func(when string) {
		t.Helper()
		if err := e.call(host.MethodPrompt, member, &v); err != nil {
			t.Fatalf("%s: exact repeat: %v", when, err)
		}
		for _, to := range []string{"other", ""} {
			changed := member
			changed.HandInTo = to
			if err := e.call(host.MethodPrompt, changed, &v); rpcCode(err) != host.CodeConflict {
				t.Fatalf("%s: repeat with HandInTo %q: %v", when, to, err)
			}
		}
	}
	repeat("before a restart")
	e.phase(host.PhaseEnded)
	// The prompt's last line says how the member hands in, not task_done.
	prompts := 0
	for _, r := range e.records() {
		var in struct{ Sent string }
		if r.Type != host.RecPromptIntent || json.Unmarshal(r.Data, &in) != nil {
			continue
		}
		prompts++
		if !strings.HasSuffix(in.Sent, "\n"+host.HandIn("modeler")+"\n") || strings.Contains(in.Sent, "call the task_done tool") {
			t.Fatalf("prompt sent:\n%s", in.Sent)
		}
	}
	if prompts != 1 {
		t.Fatalf("prompt intents = %d", prompts)
	}
	report := host.ReportParams{Incarnation: "inc_test", Report: host.Report{AttemptID: "att-m", Outcome: "succeeded", Summary: "my part"}}
	refused := func(when string) {
		t.Helper()
		_, err := e.call2(host.MethodReport, report)
		var rpc *acp.RPCError
		if !errors.As(err, &rpc) || rpc.Code != host.CodeRejected ||
			!strings.Contains(rpc.Message, "You are a member of a swarm, not its finalizer: Cuejack records no task_done from you. "+
				"Send your results to the finalizer, modeler, by name") ||
			!strings.Contains(rpc.Message, "then end your turn. A message wakes you in this task.") {
			t.Fatalf("%s: report = %v", when, err)
		}
		if n := e.count(host.RecReport); n != 0 {
			t.Fatalf("%s: reports journaled = %d", when, n)
		}
	}
	refused("first")
	e.killHost()
	e.start()
	refused("after a restart")
	repeat("after a restart")
	e.mustPrompt("task-f", "att-f", "nonce-finalizer", "just answer")
	e.phase(host.PhaseEnded)
	if _, err := e.call2(host.MethodReport, host.ReportParams{Incarnation: "inc_test", Report: host.Report{AttemptID: "att-f", Outcome: "succeeded", Summary: "result"}}); err != nil {
		t.Fatal(err)
	}
	if n := e.count(host.RecReport); n != 1 {
		t.Fatalf("reports journaled = %d", n)
	}
}
