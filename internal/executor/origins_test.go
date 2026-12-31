package executor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A context from before origins were kept: its journal and stored settings
// lack them. The same sequence then runs with origins kept.
func TestOldOriginsStayUnknownUntilARequest(t *testing.T) {
	for _, c := range []struct {
		name     string
		old      bool
		env      []string
		restored string // the model the restored session runs
	}{
		{"origins kept", false, []string{"FAKE_ACP_ALIASES=1"}, "fake-b"},
		{"origins kept, restore resolves again", false, []string{"FAKE_ACP_ALIASES=1", "FAKE_ACP_RESOLVED_MODELS=1"}, "fake-b-resolved"},
		{"old state", true, []string{"FAKE_ACP_ALIASES=1"}, "fake-b"},
		{"old state, restore resolves again", true, []string{"FAKE_ACP_ALIASES=1", "FAKE_ACP_RESOLVED_MODELS=1"}, "fake-b-resolved"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, c.env...)
			withProvider(t, e)
			e.shutdown()
			e.config.Providers["claude"] = withModels(e.config.Providers["claude"], nil)
			e.daemon()
			tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
			e.wait(tk, "every turn ended", func(d service.TaskDetail) bool {
				for _, a := range d.Attempts {
					if a.Phase != task.PhaseEnded {
						return false
					}
				}
				return d.State == task.Completed && len(d.Attempts) > 0
			})
			dir := e.hostDir(tk)
			e.shutdown()
			if h, err := hello(dir); err == nil {
				e.signal(h.PID, syscall.SIGKILL)
				testenv.Eventually(t, "the host exits", 10*time.Second, func() bool { _, err := hello(dir); return err != nil })
			}
			if c.old {
				removeOrigins(t, filepath.Join(dir, host.JournalFile), filepath.Join(e.root, "tasks.db"))
			}
			e.daemon()
			source := func(d service.TaskDetail, model, want string) {
				t.Helper()
				if r := d.Options.Ran; r == nil || r.Effective["model"] != model || r.Sources["model"] != want {
					t.Fatalf("ran = %+v, want model %s from %q", r, model, want)
				}
			}
			first, second := service.SourceCall, service.SourceContext
			if c.old {
				first, second = service.SourceNotRecorded, service.SourceNotRecorded
			}
			source(e.task(tk.ID), "fake-b", first)
			two := e.delegate("fake:report two", inContext(tk))
			source(e.wait(two, "completed", state(task.Completed)), c.restored, second)
			if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "c"}); err != nil {
				t.Fatal(err)
			}
			three := e.delegate("fake:report three", inContext(tk))
			source(e.wait(three, "completed", state(task.Completed)), "fake-c", service.SourceAdjust)
		})
	}
}

// removeOrigins gives a context the shapes from before origins were kept:
// its journal's settings records without `origins`, and the ledger's stored
// settings without `origins`.
func removeOrigins(t *testing.T, journal, ledger string) {
	t.Helper()
	raw, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		var typ string
		_ = json.Unmarshal(rec["type"], &typ)
		if typ == host.RecSettingsApplied || typ == host.RecSettingsAdjusted {
			var data map[string]json.RawMessage
			_ = json.Unmarshal(rec["data"], &data)
			delete(data, "origins")
			rec["data"], _ = json.Marshal(data)
		}
		b, _ := json.Marshal(rec)
		out = append(append(out, b...), '\n')
	}
	if err := os.WriteFile(journal, out, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := testenv.OpenLedger(ledger)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`UPDATE sessions SET turn_settings=json_remove(turn_settings,'$.origins')`, `UPDATE attempts SET settings=json_remove(settings,'$.origins')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSameLaunchValueStaysTheContexts(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_ALIASES=1")
	withProvider(t, e)
	e.shutdown()
	e.config.Providers["claude"] = withModels(e.config.Providers["claude"], nil)
	e.daemon()
	one := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "b" })
	if r := e.wait(one, "completed", state(task.Completed)).Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.Sources["model"] != service.SourceCall {
		t.Fatalf("launching task ran = %+v", r)
	}
	two := e.delegate("fake:report two", func(in *service.DelegateRequest) { inContext(one)(in); in.Model = "b" })
	d := e.wait(two, "completed", state(task.Completed))
	if c, err := e.store.Context(e.ctx, one.ContextID); err != nil || c.AdjustRevision != 0 {
		t.Fatalf("the repeat made a revision: %+v %v", c, err)
	}
	if r := d.Options.Ran; d.Options.Requested["model"] != "b" || r == nil || r.Effective["model"] != "fake-b" || r.Sources["model"] != service.SourceContext {
		t.Fatalf("later task requested %v ran %+v", d.Options.Requested, r)
	}
	if r := e.task(one.ID).Options.Ran; r == nil || r.Sources["model"] != service.SourceCall {
		t.Fatalf("the launching task's source changed: %+v", r)
	}
}

// A later task's call names a value that fails, or one that an adjust
// overwrites before it applies.
func TestFailedOrOverwrittenCallKeepsTheTrueSource(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		t.Run(map[bool]string{false: "failed", true: "overwritten"}[overwrite], func(t *testing.T) {
			e := newEnv(t)
			withProvider(t, e)
			one := e.delegate("fake:report first", func(in *service.DelegateRequest) { in.Profile, in.Provider, in.Model = "", "claude", "fake-b" })
			first := e.wait(one, "completed", state(task.Completed))
			e.wait(one, "ended", func(d service.TaskDetail) bool { return len(d.Attempts) > 0 && d.Attempts[0].Phase == task.PhaseEnded })
			e.stop()
			testenv.Await(t, "the driver's Run", 90*time.Second, e.done, "cuejack/internal/executor.")
			e.stop = nil
			two := e.delegate("fake:report second", inContext(one), func(in *service.DelegateRequest) {
				in.Model = "fake-c"
				if !overwrite {
					in.Effort = "high" // fake-c offers no effort: the revision fails
				}
			})
			if overwrite {
				if _, err := e.svc.Adjust(e.ctx, service.Agent, one.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b"}); err != nil {
					t.Fatal(err)
				}
			}
			e.store.Close()
			e.daemon()
			if overwrite {
				if r := e.wait(two, "completed", state(task.Completed)).Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.Sources["model"] != service.SourceAdjust {
					t.Fatalf("overwritten call ran = %+v", r)
				}
			} else {
				if d := e.wait(two, "failed", state(task.Failed)); d.Options.Ran != nil {
					t.Fatalf("a failed revision claimed a turn: %+v", d.Options.Ran)
				}
				if _, err := e.svc.Adjust(e.ctx, service.Agent, one.ContextID, service.AdjustRequest{Originator: "orig", Mode: "plan"}); err != nil {
					t.Fatal(err)
				}
				three := e.delegate("fake:report corrected", inContext(one))
				if r := e.wait(three, "completed", state(task.Completed)).Options.Ran; r == nil || r.Effective["model"] != "fake-b" || r.Sources["model"] != service.SourceContext {
					t.Fatalf("correction ran = %+v", r)
				}
			}
			later := e.task(one.ID)
			if r := later.Options.Ran; r == nil || r.Sources["model"] != first.Options.Ran.Sources["model"] || r.Sources["model"] != service.SourceCall ||
				later.Attempts[0].Settings.Sources["model"] != first.Attempts[0].Settings.Sources["model"] {
				t.Fatalf("the first task's source changed: before %+v after %+v", first.Options.Ran, r)
			}
		})
	}
}
