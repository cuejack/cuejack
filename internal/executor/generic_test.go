package executor_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// The generic door with the fake ACP agent as a profile without a provider.
// A synthetic adapter: not acceptance against a real harness.
func TestGenericProfileDoor(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	e.prof.AutoAllow = []string{"fake__cuejack__task_done"}
	e.daemon()
	result, err := os.ReadFile(filepath.Join("..", "harness", "testdata", "acp-usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "prompt-result.json"), result, 0o600); err != nil {
		t.Fatal(err)
	}
	profile := func() service.Profile {
		t.Helper()
		list, err := e.svc.Providers(e.ctx, service.Agent)
		if err != nil || len(list.Profiles) != 1 {
			t.Fatalf("providers = %+v, %v", list, err)
		}
		return list.Profiles[0]
	}
	if p := profile(); p.Provider != "" || !slices.Equal(p.AutoAllow, e.prof.AutoAllow) || p.Catalog != nil {
		t.Fatalf("before any session: %+v", p)
	}
	tk := e.delegate("fake:report-permit")
	// The usage is recorded at the turn's end, which follows the report:
	// wait for the end, not the report.
	e.wait(tk, "the turn's end", func(d service.TaskDetail) bool {
		return d.State == task.Completed && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})

	d, err := e.svc.Task(e.ctx, service.Owner, tk.ID, service.TaskQuery{})
	if err != nil || len(d.Attempts) != 1 || len(d.Attempts[0].Usage) != 1 {
		t.Fatalf("attempts = %+v, %v", d.Attempts, err)
	}
	if u := d.Attempts[0].Usage[0]; u.State != task.UsageUnreadable || u.Reason != harness.ReasonScopeUnknown || u.Provider != "" ||
		u.Projection != harness.StandardUsageID || u.Decoder != harness.StandardUsageID || len(u.Models) != 0 {
		t.Fatalf("usage = %+v", u)
	}

	p := profile()
	c := p.Catalog
	if c == nil || c.Source != service.SourceSession || c.ProbedAt == "" || c.Note == "" || c.DefaultModel == "" {
		t.Fatalf("catalog = %+v", c)
	}
	var models, modes []string
	for _, x := range c.Models {
		models = append(models, x.ID)
		if (x.ID == c.DefaultModel) != (x.Efforts != nil) {
			t.Fatalf("efforts are known only for the model in effect: %+v", c.Models)
		}
	}
	for _, x := range c.Modes {
		modes = append(modes, x.ID)
	}
	if strings.Join(models, ",") != "fake-a,fake-b,fake-c" || !slices.Contains(modes, "default") || !slices.Contains(modes, "plan") {
		t.Fatalf("catalog = %+v", c)
	}
}

// One session reports a session total (110, then 220), the other a turn's
// own count (110 twice). Summed, the session total counted 330 for 220
// spent.
func TestGenericUsageScopeUnknown(t *testing.T) {
	for _, cumulative := range []bool{false, true} {
		t.Run(fmt.Sprint("cumulative=", cumulative), func(t *testing.T) {
			e := newEnv(t)
			e.shutdown()
			e.prof.AutoAllow = []string{"fake__cuejack__task_done"}
			e.daemon()
			var contextID string
			for turn := 1; turn <= 2; turn++ {
				n := 1
				if cumulative {
					n = turn
				}
				body := fmt.Sprintf(`{"usage":{"inputTokens":%d,"outputTokens":%d,"cachedReadTokens":0,"cachedWriteTokens":0,"totalTokens":%d}}`, 100*n, 10*n, 110*n)
				if err := os.WriteFile(filepath.Join(e.agent, "prompt-result.json"), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				tk := e.delegate("fake:report-permit", func(in *service.DelegateRequest) { in.ContextID = contextID })
				contextID = tk.ContextID
				e.wait(tk, "usage imported", func(d service.TaskDetail) bool {
					owner, err := e.svc.Task(e.ctx, service.Owner, tk.ID, service.TaskQuery{})
					return err == nil && d.State == task.Completed && len(owner.Attempts) > 0 && len(owner.Attempts[0].Usage) == 1
				})
			}
			a, err := e.svc.Usage(e.ctx, service.Owner, service.UsageQuery{})
			if err != nil {
				t.Fatal(err)
			}
			total := a.Total
			if total.Records != 2 || total.UnknownRecords[service.UnknownScope] != 2 || len(total.UnknownRecords) != 1 {
				t.Fatalf("records = %d, unknown %v", total.Records, total.UnknownRecords)
			}
			for name, k := range map[string]service.KindSum{"input": total.Input, "output": total.Output, "cacheRead": total.CacheRead, "cacheWrite": total.CacheWrite} {
				if k.Tokens != nil || !k.Partial {
					t.Fatalf("%s = %+v: counted or not marked partial", name, k)
				}
			}
		})
	}
}
