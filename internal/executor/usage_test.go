package executor_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A synthetic adapter sends the payload under the adapter name the plugin
// declares: this is not acceptance against a real harness.
func TestTurnUsageReachesTheTaskView(t *testing.T) {
	adapter := codex.Plugin{}.UsageReports().Adapters[0]
	e := newEnv(t, "FAKE_ACP_DELETE=1", "FAKE_ACP_AGENT_NAME="+adapter)
	withCodex(t, e)
	result, err := os.ReadFile(filepath.Join("..", "harness", "codex", "testdata", "usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "prompt-result.json"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("hello", codexTask)
	dir := e.hostDir(tk)
	check := func(when string) {
		t.Helper()
		d, err := e.svc.Task(e.ctx, service.Owner, tk.ID, service.TaskQuery{})
		if err != nil || len(d.Attempts) != 1 || len(d.Attempts[0].Usage) != 1 {
			t.Fatalf("%s: attempts = %+v, %v", when, d.Attempts, err)
		}
		u := d.Attempts[0].Usage[0]
		if u.State != task.UsageReported || u.Provider != "codex" || u.Adapter != adapter || u.Source != harness.SourceModelUsage ||
			u.Projection == "" || u.Decoder != u.Projection || len(u.Models) != 1 {
			t.Fatalf("%s: usage = %+v", when, u)
		}
		m := u.Models[0]
		if m.Model != "gpt-6-luna" || m.ModelFrom != harness.ModelFromAdapter || *m.Input.Tokens != 2254 || *m.Output.Tokens != 5 ||
			*m.CacheRead.Tokens != 11520 || *m.CacheWrite.Tokens != 0 || *m.Reasoning.Tokens != 0 {
			t.Fatalf("%s: row = %+v", when, m)
		}
		// The originator's view of the task has its total, not the turn
		// rows; the owner's has the rows and the same total.
		a, err := e.svc.Task(e.ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig"})
		if err != nil || len(a.Attempts) != 1 || a.Attempts[0].Usage != nil || a.Usage == nil || a.Usage.Total.Records != 1 ||
			*a.Usage.Total.Input.Tokens != 2254 || *a.Usage.Total.CacheRead.Tokens != 11520 || d.Usage == nil ||
			d.Usage.Total.Records != 1 || *d.Usage.Total.Input.Tokens != 2254 || len(d.Usage.NotCounted) != len(a.Usage.NotCounted) {
			t.Fatalf("%s: the agent's view = %+v %+v, %v", when, a.Attempts, a.Usage, err)
		}
		// The row names the declaration that the provider's plugin had at
		// the import, by value.
		p, _ := plugins.UsageProjector("codex")
		stored := p.UsageReports().Recorded()
		if len(stored.NotCounted) == 0 || len(a.Usage.NotCounted) != len(stored.NotCounted) || a.Usage.Declared.Records != 1 || a.Usage.Declared.NotRecorded != 0 {
			t.Fatalf("%s: notCounted = %+v, declared %+v, want %v", when, a.Usage.NotCounted, a.Usage.Declared, stored.NotCounted)
		}
		for i, n := range a.Usage.NotCounted {
			if n.Source != stored.NotCounted[i] || n.Harness != "codex" || *n.Records != 1 {
				t.Fatalf("%s: notCounted[%d] = %+v", when, i, n)
			}
		}

	}
	e.idleThenClose(tk, func() {
		spec, err := host.ReadSpec(plugins, dir)
		if err != nil || spec.UsageProjection == nil || spec.UsageProjection.ID == "" {
			t.Fatalf("spec projection = %+v, %v", spec.UsageProjection, err)
		}
		check("while the session lives")
	})
	if h := e.cleanupOf(tk); h.Cleanup != task.CleanupDeleted {
		t.Fatalf("harness session = %+v", h)
	}
	e.waitRetired(tk)
	if exists(dir) {
		t.Fatal("the deleted session kept its host directory")
	}
	check("after the delete")
}

// Every turn of a task counts: a turn that ended without a report, then the
// turn a message started. While that turn runs its usage is in no record:
// the read lists it as not counted (running_turns), never as nothing. Both
// views carry the same block, with the reference amount.
func TestEveryTurnOfATaskCounts(t *testing.T) {
	adapter := codex.Plugin{}.UsageReports().Adapters[0]
	e := newEnv(t, "FAKE_ACP_AGENT_NAME="+adapter)
	withCodex(t, e)
	result, err := os.ReadFile(filepath.Join("..", "harness", "codex", "testdata", "usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "prompt-result.json"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("hello", codexTask)
	views := func(when string, records int, running bool) {
		t.Helper()
		d, err := e.svc.Task(e.ctx, service.Owner, tk.ID, service.TaskQuery{})
		if err != nil {
			t.Fatal(err)
		}
		a, err := e.svc.Task(e.ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig"})
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range []*service.UsageAnswer{d.Usage, a.Usage} {
			if u == nil || u.Total.Records != records || *u.Total.Input.Tokens != int64(2254*records) {
				t.Fatalf("%s: usage = %+v", when, u)
			}
			if u.Total.Amount == nil || len(u.Machines) != 1 || u.Machines[0].Prices == nil {
				t.Fatalf("%s: no reference amount: %+v %+v", when, u.Total.Amount, u.Machines)
			}
			listed := slices.ContainsFunc(u.NotCounted, func(n service.NotCounted) bool {
				return n.Source == service.NotCountedRunningTurns && n.Harness == "codex" && n.Records != nil && *n.Records == 1
			})
			if listed != running || len(u.NotCounted) == 0 {
				t.Fatalf("%s: notCounted = %+v, want running turns %v", when, u.NotCounted, running)
			}
		}
	}
	e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.State == task.InputRequired })
	views("after the first turn", 1, false)
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on\nfake:steerable"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the second turn runs", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 2 && d.Attempts[1].Phase == task.PhaseRunning
	})
	views("while the second turn runs", 1, true)
	if err := os.WriteFile(filepath.Join(e.agent, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "idle again", func(d service.TaskDetail) bool {
		return d.State == task.InputRequired && len(d.Attempts) == 2 && d.Attempts[1].Phase == task.PhaseEnded
	})
	views("after the second turn", 2, false)
}

// The same recorded payload comes from an adapter of another name (a custom
// or replacement bridge under the provider's profile).
func TestTurnUsageOfAnotherAdapterIsUnreadable(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_DELETE=1") // the fake's own name
	withCodex(t, e)
	result, err := os.ReadFile(filepath.Join("..", "harness", "codex", "testdata", "usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "prompt-result.json"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("hello", codexTask)
	e.idleThenClose(tk, nil)
	e.waitRetired(tk)
	d, err := e.svc.Task(e.ctx, service.Owner, tk.ID, service.TaskQuery{})
	if err != nil || len(d.Attempts) != 1 || len(d.Attempts[0].Usage) != 1 {
		t.Fatalf("attempts = %+v, %v", d.Attempts, err)
	}
	u := d.Attempts[0].Usage[0]
	if u.State != task.UsageUnreadable || u.Reason != harness.ReasonAdapterMismatch || u.Adapter != "cuejack-fake-agent" || u.Decoder != "" || len(u.Models) != 0 {
		t.Fatalf("usage = %+v", u)
	}
}
