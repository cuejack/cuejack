package executor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// withSpeedProvider gives the service a providers entry for the fake agent
// under provider (claude or codex) whose Codex home has the owner's /fast in
// its config.toml (service_tier = "fast", as Codex's TUI writes it). The fake
// agent offers the plugin's speed option (FAKE_ACP_SPEED in the host env)
// for fake-a and fake-b and starts a new session at the owner's tier.
func withSpeedProvider(t *testing.T, e *env, provider string) {
	t.Helper()
	home := filepath.Join(e.root, "codex-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"fake-a\"\nservice_tier = \"fast\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"providers":{"` + provider + `":{"adapter":{"command":["` + e.bin + `"],"env":{"` + roleEnv + `":"agent","FAKE_ACP_STATE":"` + e.agent +
		`","CODEX_HOME":"` + home + `"}},"path":"` + e.bin + `","modes":["default","plan"]}},"profiles":[]}`
	file := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := host.LoadConfig(plugins, file)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = map[string]harness.Catalog{provider: {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}}}}
	e.shutdown()
	e.config = &cfg
	e.daemon()
}

// speeds is the tier each prompt ran at, as the fake agent logged it.
func (e *env) speeds() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "speeds.log"))
	return strings.Fields(strings.ReplaceAll(string(b), " model=", "/"))
}

// The fake adapter starts the session fast because the owner's Codex config
// says service_tier = "fast". Both plugins' options work: codex-acp's
// "fast-mode", claude-agent-acp's "fast".
func TestExplicitSpeedWinsOverOwnerConfig(t *testing.T) {
	for provider, id := range map[string]string{"claude": "fast", "codex": "fast-mode"} {
		t.Run(provider, func(t *testing.T) {
			e := newEnv(t, "FAKE_ACP_SPEED="+id)
			withSpeedProvider(t, e, provider)
			tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", provider })
			if r := tk.Options.Context.Resolved; r["speed"] != harness.SpeedNormal || tk.Options.Context.Sources["speed"] != host.ModeFromCuejack {
				t.Fatalf("resolved = %v %v", r, tk.Options.Context.Sources)
			}
			// Codex's bridge comes through its wrapper, which the fake agent
			// does not run: its turn ends without a report. The turn's
			// options are journaled before the adapter reads the prompt,
			// and the speed log is written as it does: the turn's end
			// comes after both.
			d := e.wait(tk, "the turn ended", func(d service.TaskDetail) bool {
				return d.Options != nil && d.Options.Ran != nil && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
			})
			if got := strings.Join(e.speeds(), " "); got != "speed=normal/fake-a" {
				t.Fatalf("turns ran at %q", got)
			}
			ran := d.Options.Ran
			if ran.Effective["speed"] != harness.SpeedNormal || ran.Sources["speed"] != host.ModeFromCuejack || len(ran.Unverified) != 0 {
				t.Fatalf("ran = %+v", ran)
			}
			c, err := e.store.Context(e.ctx, tk.ContextID)
			if err != nil || c.Launch == nil || c.Launch.Effective["speed"] != harness.SpeedNormal || c.Launch.Targets["speed"] != harness.SpeedNormal {
				t.Fatalf("launch = %+v %v", c.Launch, err)
			}
			// The adapter started at the owner's fast; the setup set normal.
			var setups []string
			for _, r := range records(e.hostDir(tk)) {
				if r.Type == host.RecSettingsApplied {
					var v struct{ Before, Applied map[string]string }
					if err := json.Unmarshal(r.Data, &v); err != nil {
						t.Fatal(err)
					}
					setups = append(setups, v.Before["speed"]+">"+v.Applied["speed"])
				}
			}
			if strings.Join(setups, " ") != "fast>normal" {
				t.Fatalf("setups %v", setups)
			}
		})
	}
}

// After fast is adjusted, a restarted host's loaded session comes back at the
// owner's tier (FAKE_ACP_LOAD_DEFAULTS); then an adjust goes back to normal.
func TestSpeedAdjustAndRestore(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SPEED=fast", "FAKE_ACP_LOAD_DEFAULTS=1")
	withSpeedProvider(t, e, "claude")
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" })
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Speed: harness.SpeedFast}); err != nil {
		t.Fatal(err)
	}
	two := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	if r := two.Options.Ran; r.Effective["speed"] != harness.SpeedFast || r.Sources["speed"] != service.SourceAdjust {
		t.Fatalf("ran = %+v", r)
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Speed: harness.SpeedNormal}); err != nil {
		t.Fatal(err)
	}
	third := e.delegate("fake:report three", inContext(tk))
	if r := e.wait(third, "completed", state(task.Completed)).Options.Ran; r.Effective["speed"] != harness.SpeedNormal || r.Sources["speed"] != service.SourceAdjust {
		t.Fatalf("ran = %+v", r)
	}
	// A new host loads the session at the owner's fast; the target, normal,
	// is set again before the next turn.
	h, err := hello(e.hostDir(tk))
	if err != nil {
		t.Fatal(err)
	}
	e.signal(h.PID, syscall.SIGKILL)
	e.wait(third, "host exit", func(service.TaskDetail) bool { now, err := hello(e.hostDir(tk)); return err != nil || now.PID != h.PID })
	e.wait(e.delegate("fake:report four", inContext(tk)), "completed", state(task.Completed))
	if got := strings.Join(e.speeds(), " "); got != "speed=normal/fake-a speed=fast/fake-a speed=normal/fake-a speed=normal/fake-a" {
		t.Fatalf("turns ran at %q", got)
	}
}

// A continuation names a model with the speed and the speed again; an adjust
// names both a model and a speed it lacks.
func TestModelChangeClearsSpeed(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SPEED=fast")
	withSpeedProvider(t, e, "claude")
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) {
		in.Profile, in.Provider, in.Speed = "", "claude", harness.SpeedFast
	})
	one := e.wait(tk, "completed", state(task.Completed))
	if r := one.Options.Ran; r.Effective["speed"] != harness.SpeedFast || r.Sources["speed"] != service.SourceCall {
		t.Fatalf("ran = %+v", r)
	}
	// fake-c has no fast speed.
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-c"}); err != nil {
		t.Fatal(err)
	}
	two := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	if r := two.Options.Ran; r.Effective["speed"] != harness.SpeedNormal || r.Sources["speed"] != service.SourceSpeedCleared {
		t.Fatalf("ran = %+v", r)
	}
	if strings.Join(two.Adjustment.SideEffects, "|") != "speed: normal (changed by model switch)" || two.Options.Context.Resolved["speed"] != harness.SpeedNormal {
		t.Fatalf("adjustment = %+v resolved %v", two.Adjustment, two.Options.Context.Resolved)
	}
	if line := service.OptionsLine(two.Options); !strings.Contains(line, "model fake-c, speed normal") {
		t.Fatalf("options line = %q", line)
	}
	// The session's model offers only normal.
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Speed: harness.SpeedFast}); service.CodeOf(err) != service.InvalidArgument ||
		!strings.Contains(err.Error(), `does not offer speed "fast"; it offers normal`) {
		t.Fatalf("unoffered speed: %v", err)
	}
	// A continuation naming fake-a and fast: fast is not the override now,
	// so it goes into the revision.
	three := e.wait(e.delegate("fake:report three", inContext(tk), func(in *service.DelegateRequest) {
		in.Model, in.Speed = "fake-a", harness.SpeedFast
	}), "completed", state(task.Completed))
	if r := three.Options.Ran; r.Effective["speed"] != harness.SpeedFast || r.Effective["model"] != "fake-a" || r.Sources["speed"] != service.SourceCall {
		t.Fatalf("ran = %+v", r)
	}
	// Naming fake-c and fast together fails the adjustment: a named speed
	// is never cleared.
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-c", Speed: harness.SpeedFast}); err != nil {
		t.Fatal(err)
	}
	four := e.wait(e.delegate("fake:report four", inContext(tk)), "failed", func(d service.TaskDetail) bool { return task.Terminal(d.State) })
	if four.State != task.Failed || four.Adjustment.Error == "" || !strings.Contains(four.Adjustment.Error, `speed "fast" is not offered`) {
		t.Fatalf("task = %s adjustment %+v", four.State, four.Adjustment)
	}
	if got := strings.Join(e.speeds(), " "); got != "speed=fast/fake-a speed=normal/fake-c speed=fast/fake-a" {
		t.Fatalf("turns ran at %q", got)
	}
}

// A speed is refused at once where it cannot apply: a generic agent and a
// value that is not a tier, with plain errors; a model without the speed
// fails its task before any work (stage 2), with the speed unmet.
func TestSpeedRefusals(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SPEED=fast")
	if _, err := e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "b", Cwd: e.work, Speed: harness.SpeedFast}); service.CodeOf(err) != service.InvalidArgument ||
		!strings.HasSuffix(err.Error(), ": speed is not supported: a generic ACP agent has no speed setting") {
		t.Fatalf("generic: %v", err)
	}
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Speed: harness.SpeedFast}); service.CodeOf(err) != service.InvalidArgument ||
		!strings.Contains(err.Error(), "speed is not supported: a generic ACP agent has no speed setting") {
		t.Fatalf("generic adjust: %v", err)
	}
	withSpeedProvider(t, e, "claude")
	claude := func(edit func(*service.DelegateRequest)) func(*service.DelegateRequest) {
		return func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude"; edit(in) }
	}
	if _, err := e.svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Provider: "claude", Brief: "b", Cwd: e.work, Speed: "turbo"}); service.CodeOf(err) != service.InvalidArgument ||
		!strings.HasSuffix(err.Error(), `: speed "turbo" is not a speed tier. The tiers are: normal, fast`) {
		t.Fatalf("not a tier: %v", err)
	}
	bad := e.delegate("fake:report never", claude(func(in *service.DelegateRequest) { in.Model, in.Speed = "fake-c", harness.SpeedFast }))
	d := e.wait(bad, "failed with its options", func(d service.TaskDetail) bool {
		return task.Terminal(d.State) && d.Options.Context.Status != service.OptionsPending
	})
	if d.State != task.Failed || strings.Join(d.Options.Context.Unmet, ",") != "speed" || !strings.Contains(d.Options.Context.Error, `speed "fast" is not offered`) {
		t.Fatalf("task = %s %+v", d.State, d.Options.Context)
	}
	if got := e.speeds(); len(got) != 1 { // only the generic task's turn
		t.Fatalf("turns ran at %v", got)
	}
}

// The adapter drops the speed by itself, as Claude's adapter turns fast mode
// off.
func TestHarnessDropsFast(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SPEED=fast")
	withSpeedProvider(t, e, "claude")
	tk := e.delegate("fake:fast-off fake:report one", func(in *service.DelegateRequest) {
		in.Profile, in.Provider, in.Speed = "", "claude", harness.SpeedFast
	})
	one := e.wait(tk, "completed", state(task.Completed))
	if n := count(e.hostDir(tk), host.RecSettingsChanged); n != 1 {
		t.Fatalf("%d changes journaled", n)
	}
	if !strings.Contains(strings.Join(one.Activity, "\n"), "changed by the harness: speed=normal (unverified)") {
		t.Fatalf("timeline = %v", one.Activity)
	}
	// The context's settings now are the adapter's; the turn keeps what it
	// ran with.
	one = e.wait(tk, "the change imported", func(d service.TaskDetail) bool { return d.Options.Context.Effective["speed"] == harness.SpeedNormal })
	if c := one.Options.Context; strings.Join(c.Unverified, ",") != "speed" {
		t.Fatalf("context = %+v", c)
	}
	if r := one.Options.Ran; r.Effective["speed"] != harness.SpeedFast || len(r.Unverified) != 0 {
		t.Fatalf("ran = %+v", r)
	}
	two := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	r := two.Options.Ran
	if r.Effective["speed"] != harness.SpeedNormal || r.Sources["speed"] != service.SourceChangedByHarness || strings.Join(r.Unverified, ",") != "speed" {
		t.Fatalf("ran = %+v", r)
	}
	if _, err := e.svc.Adjust(e.ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "fake-b"}); err != nil {
		t.Fatal(err)
	}
	three := e.wait(e.delegate("fake:report three", inContext(tk)), "completed", state(task.Completed))
	if r := three.Options.Ran; r.Effective["speed"] != harness.SpeedFast || r.Sources["speed"] != service.SourceContext || len(r.Unverified) != 0 {
		t.Fatalf("ran = %+v", r)
	}
	if got := strings.Join(e.speeds(), " "); got != "speed=fast/fake-a speed=normal/fake-a speed=fast/fake-b" {
		t.Fatalf("turns ran at %q", got)
	}
}

// The adapter reports the target in effect, and would follow the owner's
// later /fast without its setter (FAKE_ACP_SPEED_SDK, as Claude's SDK does).
func TestSpeedIsPinnedAtSetup(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_SPEED=fast", "FAKE_ACP_SPEED_SDK=1")
	withSpeedProvider(t, e, "claude")
	cfg := filepath.Join(e.root, "codex-home", "config.toml")
	if err := os.WriteFile(cfg, []byte("service_tier = \"normal\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tk := e.delegate("fake:report one", func(in *service.DelegateRequest) { in.Profile, in.Provider = "", "claude" })
	e.wait(tk, "completed", state(task.Completed))
	if err := os.WriteFile(cfg, []byte("service_tier = \"fast\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	two := e.wait(e.delegate("fake:report two", inContext(tk)), "completed", state(task.Completed))
	if got := strings.Join(e.speeds(), " "); got != "speed=normal/fake-a speed=normal/fake-a" {
		t.Fatalf("turns ran at %q", got)
	}
	if r := two.Options.Ran; r.Effective["speed"] != harness.SpeedNormal || len(r.Unverified) != 0 {
		t.Fatalf("ran = %+v", r)
	}
}
