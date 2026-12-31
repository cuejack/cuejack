package host_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
)

func promptWith(e *env, attempt, nonce string, s *host.Settings) (host.TurnView, error) {
	var v host.TurnView
	err := e.call(host.MethodPrompt, host.PromptParams{Control: ctl("task-1", attempt), Nonce: nonce, Text: "hello", Settings: s}, &v)
	return v, err
}

// A next-turn adjustment is applied before the prompt intent and verified
// against the adapter's report of the value in effect. A revision is applied
// once; a later prompt carrying it applies nothing again.
func TestNextTurnSettingsApplied(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	s := &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b", "thought_level": "high"}}
	v, err := promptWith(e, "att-1", "nonce-adj-1", s)
	if err != nil || v.SettingsRevision != 1 || v.Settings["model"] != "fake-b" || v.Settings["thought_level"] != "high" {
		t.Fatalf("prompt = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	if !strings.Contains(e.readAgentSession(), `"model":"fake-b"`) {
		t.Fatalf("the adapter session does not have the model: %s", e.readAgentSession())
	}
	recs := e.records()
	adjusted, intent := 0, 0
	for i, r := range recs {
		switch r.Type {
		case host.RecSettingsAdjusted:
			adjusted = i
		case host.RecPromptIntent:
			intent = i
		}
	}
	if adjusted == 0 || adjusted > intent {
		t.Fatal("the adjustment is not durable before the prompt intent")
	}
	if _, err := promptWith(e, "att-2", "nonce-adj-2", s); err != nil {
		t.Fatal(err)
	}
	if n := e.count(host.RecSettingsAdjusted); n != 1 {
		t.Fatalf("revision 1 applied %d times", n)
	}
}

// An adjustment the adapter does not offer, or does not report in effect,
// refuses the turn before its intent. Repeating the same revision fails the
// same way and never starts the turn without its settings.
func TestNextTurnSettingsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env    []string
		values map[string]string
		want   string
	}{
		"not offered": {nil, map[string]string{"model": "fake-z"}, `the session does not offer model "fake-z"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture); fake-c (Fake C fixture)`},
		"no setting":  {nil, map[string]string{"mode": "plan", "thought_level": "max"}, `the session does not offer thought_level "max"; it offers: low; high`},
		"unverified":  {[]string{"FAKE_ACP_IGNORE_CONFIG=1"}, map[string]string{"model": "fake-b"}, `reports "fake-a" in effect, not "fake-b"`},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.start(c.env...)
			for range 2 {
				_, err := promptWith(e, "att-1", "nonce-ref-1", &host.Settings{Revision: 1, Values: c.values})
				if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("err = %v", err)
				}
			}
			if e.count(host.RecPromptIntent) != 0 || e.promptsSent("nonce-ref-1") != 0 {
				t.Fatal("the turn started without its settings")
			}
			if n := e.count(host.RecSettingsAdjusted); n != 1 {
				t.Fatalf("adjustment attempted %d times", n)
			}
			// Nothing was applied when a value was not offered: values are
			// checked before any is set.
			if name == "no setting" && strings.Contains(e.readAgentSession(), `"mode":"plan"`) {
				t.Fatal("a partial adjustment was applied")
			}
		})
	}
}

// readAgentSession returns the fake agent's persisted session.
func (e *env) readAgentSession() string {
	e.t.Helper()
	h, err := e.hello()
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(e.agent, h.ACPSessionID+".json"))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// Thought levels depend on the model (real adapters: Claude's Haiku and a
// custom Codex model offer none). A thought level set with a model change is
// checked against the options that change reports: allowed when the new
// model offers it, refused explicitly when it offers none. A session started
// on a model without thought levels can still move to one that has them, as
// a new adapter re-applying an adjustment does.
func TestModelDependentThoughtLevel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model = "fake-c" })
	e.start()
	_, err := promptWith(e, "att-1", "nonce-dep-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c", "thought_level": "high"}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `with model "fake-c": the adapter offers no thought_level setting`) {
		t.Fatalf("thought level for a model without them: %v", err)
	}
	v, err := promptWith(e, "att-1", "nonce-dep-2", &host.Settings{Revision: 2, Values: map[string]string{"model": "fake-b", "thought_level": "high"}})
	if err != nil || v.Settings["model"] != "fake-b" || v.Settings["thought_level"] != "high" || len(v.Unverified) != 0 {
		t.Fatalf("thought level after the model change = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
}

// A mode set through session/set_mode (an agent without a mode config
// option) cannot be read back: it is reported unverified, never verified.
func TestModeWithoutReadBackIsUnverified(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_MODES_ONLY=1")
	v, err := promptWith(e, "att-1", "nonce-modes-1", &host.Settings{Revision: 1, Values: map[string]string{"mode": "plan"}})
	if err != nil || v.Settings["mode"] != "plan" || len(v.Unverified) != 1 || v.Unverified[0] != "mode" {
		t.Fatalf("prompt = %+v %v", v, err)
	}
	if !strings.Contains(e.text(), `"unverified":["mode"]`) {
		t.Fatal("the journal does not record the mode as unverified")
	}
	e.phase(host.PhaseEnded)
	// A model set through its config option is verified and clears nothing
	// else: the mode stays unverified.
	v, err = promptWith(e, "att-2", "nonce-modes-2", &host.Settings{Revision: 2, Values: map[string]string{"model": "fake-b"}})
	if err != nil || len(v.Unverified) != 1 || v.Settings["model"] != "fake-b" {
		t.Fatalf("prompt = %+v %v", v, err)
	}
}

// An adjustment keeps the delegation's settings: a model without thought
// levels cannot replace the model of a session that requested one, and a
// side effect on a target fails when the owner's limits exclude the new
// value. An empty limit does not restrict. An allowed side effect is never
// adopted as a target: a new adapter restores the snapshot's value.
func TestAdjustKeepsProfileConstraints(t *testing.T) {
	t.Parallel()
	// The delegation requested the thought level: it holds exactly.
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Effort, s.Profile.Constraints = "high", &host.Constraints{Requested: []string{"thought_level"}}
	})
	e.start()
	_, err := promptWith(e, "att-1", "nonce-con-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c"}})
	// The setup left the targets to the revision, which restores the
	// requested level with the new model, which offers none.
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `with model "fake-c": the adapter offers no thought_level setting`) {
		t.Fatalf("adjust dropping a requested thought level: %v", err)
	}
	// A pre-filled value under no owner limit is not requested: its side
	// effect is accepted (and shown).
	e = newEnv(t, func(s *host.Spec) { s.Profile.Effort = "high" })
	e.start()
	if v, err := promptWith(e, "att-1", "nonce-con-0", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c"}}); err != nil || v.Settings["model"] != "fake-c" {
		t.Fatalf("unrestricted side effect = %+v %v", v, err)
	}
	// The effort follows the model: fake-c offers none, so the target has
	// none, and a new adapter restores the session without asking for it.
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start()
	if v, err := promptWith(e, "att-2", "nonce-con-00", nil); err != nil || v.Settings["model"] != "fake-c" {
		t.Fatalf("restore after the dropped effort = %+v %v", v, err)
	}
	if targets := e.last(host.RecSettingsApplied)["targets"].(map[string]any); targets["thought_level"] != nil || targets["model"] != "fake-c" {
		t.Fatalf("targets after the dropped effort: %v", targets)
	}
	e.phase(host.PhaseEnded)
	// fake-c resets the mode; this profile requires plan but allows default.
	e = newEnv(t, func(s *host.Spec) {
		s.Profile.Mode, s.Profile.Adjust = "plan", host.Adjustments{Modes: []string{"plan", "default"}, Models: []string{"fake-c"}}
	})
	e.start()
	v, err := promptWith(e, "att-1", "nonce-con-2", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c"}})
	if err != nil || v.Settings["mode"] != "default" || v.Settings["model"] != "fake-c" {
		t.Fatalf("allowed side effect = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start()
	if _, err := promptWith(e, "att-2", "nonce-con-3", nil); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if targets := e.last(host.RecSettingsApplied)["targets"].(map[string]any); targets["mode"] != "plan" || targets["model"] != "fake-c" {
		t.Fatalf("the side effect became a target: %v", targets)
	}
}

// A new adapter restores the session's targets. A loaded session that comes
// back with other settings (FAKE_ACP_LOAD_DEFAULTS, as Codex does) is set
// back; an adapter that ignores the change fails the start explicitly,
// never counts as restored.
func TestRestoreIsVerified(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	if _, err := promptWith(e, "att-1", "nonce-rv-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b"}}); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_LOAD_DEFAULTS=1")
	if v, err := promptWith(e, "att-2", "nonce-rv-2", nil); err != nil || v.Settings["model"] != "fake-b" {
		t.Fatalf("restored = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_LOAD_DEFAULTS=1", "FAKE_ACP_IGNORE_CONFIG=1")
	_, err := promptWith(e, "att-3", "nonce-rv-3", nil)
	if rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), `reports "fake-a" in effect, not "fake-b"`) {
		t.Fatalf("an ignoring adapter: %v", err)
	}
	if e.promptsSent("nonce-rv-3") != 0 {
		t.Fatal("the turn ran without its settings")
	}
}

// Every requested value must still be in effect at the end: a model switch
// that resets the mode is refused, with the state the adapter reports.
func TestSettingsResetByModelChangeRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	_, err := promptWith(e, "att-1", "nonce-reset-1", &host.Settings{Revision: 1, Values: map[string]string{"mode": "plan", "model": "fake-c"}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `mode is "default" after the other settings, not "plan"`) {
		t.Fatalf("err = %v", err)
	}
	h, _ := e.hello()
	if h.Settings["mode"] != "default" || h.Settings["model"] != "fake-c" {
		t.Fatalf("the reported state was not recorded: %v", h.Settings)
	}
}

// Claude lists a loaded session's model under its resolved id.
func TestModelResolvedByTheAdapter(t *testing.T) {
	t.Parallel()
	claude := func(s *host.Spec) { s.Profile.Provider = "claude" }
	e := newEnv(t, claude)
	e.start("FAKE_ACP_ALIASES=1")
	v, err := promptWith(e, "att-1", "nonce-res-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "b"}})
	if err != nil || v.Settings["model"] != "fake-b" {
		t.Fatalf("alias = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	if r := e.last(host.RecSettingsAdjusted); r["targets"].(map[string]any)["model"] != "fake-b" || r["requested"].(map[string]any)["model"] != "b" {
		t.Fatalf("adjusted = %v", r)
	}
	_, err = promptWith(e, "att-2", "nonce-res-2", &host.Settings{Revision: 2, Values: map[string]string{"model": "zz"}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `the session does not offer model "zz"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture); fake-c (Fake C fixture)`) {
		t.Fatalf("refused alias: %v", err)
	}
	e.killHost()
	e.start("FAKE_ACP_RESOLVED_MODELS=1")
	v, err = promptWith(e, "att-3", "nonce-res-3", nil)
	if err != nil || v.Settings["model"] != "fake-b-resolved" {
		t.Fatalf("restored = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	if targets := e.last(host.RecSettingsApplied)["targets"].(map[string]any); targets["model"] != "fake-b-resolved" {
		t.Fatalf("targets = %v", targets)
	}
	// Without the declaration (a generic agent) the restore fails.
	g := newEnv(t, nil)
	g.start()
	if _, err := promptWith(g, "att-1", "nonce-gen-1", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b"}}); err != nil {
		t.Fatal(err)
	}
	g.phase(host.PhaseEnded)
	g.killHost()
	g.start("FAKE_ACP_RESOLVED_MODELS=1")
	if _, err := promptWith(g, "att-2", "nonce-gen-2", nil); rpcCode(err) != host.CodeUnavailable ||
		!strings.Contains(err.Error(), `the session does not offer model "fake-b"; it offers: fake-a (Fake A fixture); fake-b-resolved (Fake B fixture)`) {
		t.Fatalf("generic restore: %v", err)
	}
}

func TestSetupTakesTheFollowUpModel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model = "fake-c" })
	e.start()
	if _, err := promptWith(e, "att-1", "nonce-gone-1", nil); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_DROP_MODEL=fake-c")
	if _, err := promptWith(e, "att-2", "nonce-gone-2", nil); rpcCode(err) != host.CodeUnavailable ||
		!strings.Contains(err.Error(), `the session does not offer model "fake-c"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture)`) {
		t.Fatalf("without a model: %v", err)
	}
	v, err := promptWith(e, "att-3", "nonce-gone-3", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-b"}})
	if err != nil || v.Settings["model"] != "fake-b" || v.SettingsRevision != 1 {
		t.Fatalf("with a model = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	if setup := e.last(host.RecSettingsApplied); setup["targets"].(map[string]any)["model"] != "fake-c" || fmt.Sprint(setup["deferred"]) != "[model]" {
		t.Fatalf("setup = %v", setup)
	}
	if targets := e.last(host.RecSettingsAdjusted)["targets"].(map[string]any); targets["model"] != "fake-b" {
		t.Fatalf("targets = %v", targets)
	}
}

func TestFailedRevisionLeavesNoTarget(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model = "fake-b" })
	e.start()
	if _, err := promptWith(e, "att-1", "nonce-fail-1", nil); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_DROP_MODEL=fake-b")
	// fake-c offers no effort: revision 1 fails after its model was set.
	_, err := promptWith(e, "att-2", "nonce-fail-2", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c", "thought_level": "high"}})
	if rpcCode(err) != host.CodeSettings {
		t.Fatalf("revision 1: %v", err)
	}
	if setup := e.last(host.RecSettingsApplied); setup["targets"].(map[string]any)["model"] != "fake-b" {
		t.Fatalf("setup targets = %v", setup["targets"])
	}
	if adj := e.last(host.RecSettingsAdjusted); adj["targets"] != nil || adj["effective"].(map[string]any)["model"] != "fake-c" {
		t.Fatalf("failed revision = %v", adj) // its partial state is kept as evidence, not as a target
	}
	_, err = promptWith(e, "att-3", "nonce-fail-3", &host.Settings{Revision: 2, Values: map[string]string{"mode": "plan"}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `the session does not offer model "fake-b"`) {
		t.Fatalf("revision 2 on the same adapter: %v", err)
	}
	e.killHost()
	e.start()
	v, err := promptWith(e, "att-4", "nonce-fail-4", &host.Settings{Revision: 3, Values: map[string]string{"thought_level": "high"}})
	if err != nil || v.Settings["model"] != "fake-b" || v.Settings["thought_level"] != "high" {
		t.Fatalf("revision 3 = %+v %v", v, err)
	}
	if n := e.count(host.RecPromptIntent); n != 2 {
		t.Fatalf("%d work intents", n)
	}
}

func TestFollowUpModelClearsInheritedSpeed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider, s.Profile.Model, s.Profile.Speed = "claude", "fake-b", "fast"
		s.Profile.Constraints = &host.Constraints{Requested: []string{"model", "speed"}}
	})
	e.start("FAKE_ACP_SPEED=fast")
	if v, err := promptWith(e, "att-1", "nonce-speed-1", nil); err != nil || v.Settings["speed"] != "fast" {
		t.Fatalf("one = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_SPEED=fast", "FAKE_ACP_DROP_MODEL=fake-b")
	v, err := promptWith(e, "att-2", "nonce-speed-2", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c"}})
	if err != nil || v.Settings["model"] != "fake-c" || v.Settings["speed"] != "normal" || v.SettingsCleared["speed"] != "normal" {
		t.Fatalf("two = %+v %v", v, err)
	}
}

func TestUnlistedCurrentModelIsSet(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", ""} {
		e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Model = provider, "fake-b" })
		e.start()
		if _, err := promptWith(e, "att-1", "nonce-cur-1", nil); err != nil {
			t.Fatal(err)
		}
		e.phase(host.PhaseEnded)
		e.killHost()
		e.start("FAKE_ACP_DROP_MODEL=fake-b")
		if _, err := promptWith(e, "att-2", "nonce-cur-2", nil); rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), `the session does not offer model "fake-b"`) {
			t.Fatalf("%q: %v", provider, err)
		}
		if n := e.count(host.RecPromptIntent); n != 1 {
			t.Fatalf("%q: %d work intents", provider, n)
		}
	}
}

func TestRefusalIsBounded(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Model = "nope" })
	e.start("FAKE_ACP_BIG_MODEL=1")
	_, err := promptWith(e, "att-1", "nonce-big-1", nil)
	if rpcCode(err) != host.CodeUnavailable || len(err.Error()) > 4096 ||
		!strings.Contains(err.Error(), `the session does not offer model "nope"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture); fake-c (Fake C fixture) (3 of 4 shown)`) {
		t.Fatalf("%d bytes: %.300s", len(err.Error()), err)
	}
	if rec := e.last(host.RecSettingsApplied); len(rec["error"].(string)) > 4096 {
		t.Fatalf("journaled error of %d bytes", len(rec["error"].(string)))
	}
}

// A mode set through session/set_mode on one adapter is not taken as in
// effect on the next: a loaded session that comes back in another mode gets
// the target mode set again, still reported unverified.
func TestRestoreSetsUnverifiedModeAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start("FAKE_ACP_MODES_ONLY=1")
	if v, err := promptWith(e, "att-1", "nonce-mode-1", &host.Settings{Revision: 1, Values: map[string]string{"mode": "plan"}}); err != nil || v.Unverified[0] != "mode" {
		t.Fatalf("adjust = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	e.killHost()
	e.start("FAKE_ACP_MODES_ONLY=1", "FAKE_ACP_LOAD_DEFAULTS=1")
	v, err := promptWith(e, "att-2", "nonce-mode-2", nil)
	if err != nil || v.Settings["mode"] != "plan" || len(v.Unverified) != 1 {
		t.Fatalf("restored = %+v %v", v, err)
	}
	e.phase(host.PhaseEnded)
	if !strings.Contains(e.readAgentSession(), `"mode":"plan"`) {
		t.Fatalf("set_mode was not sent again: %s", e.readAgentSession())
	}
}

// A value the delegation requested explicitly holds exactly: a model switch
// that resets the requested mode fails the setup before any work, with the
// mode unmet, although the profile lists the resulting mode as an allowed
// adjustment. Without the request, the side effect is accepted.
func TestRequestedValuesHoldExactly(t *testing.T) {
	t.Parallel()
	for _, requested := range []bool{true, false} {
		e := newEnv(t, func(s *host.Spec) {
			s.Profile.Mode, s.Profile.Model = "plan", "fake-c"
			s.Profile.Adjust = host.Adjustments{Modes: []string{"default", "plan"}}
			if requested {
				s.Profile.Constraints = &host.Constraints{Requested: []string{"mode", "model"}}
			}
		})
		e.start()
		_, err := e.prompt("task-1", "att-1", "nonce-req-1", "hi")
		if !requested {
			if err != nil {
				t.Fatalf("unrequested side effect refused: %v", err)
			}
			continue
		}
		if rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), `mode is "default" after the other settings, not "plan"`) ||
			!strings.Contains(err.Error(), `mode "plan" unmet`) || !strings.Contains(err.Error(), `model "fake-c" applied`) {
			t.Fatalf("err = %v", err)
		}
		if e.count(host.RecPromptIntent) != 0 {
			t.Fatal("work was sent with an unmet option")
		}
		if rec := e.last(host.RecSettingsApplied); rec["error"] == nil || fmt.Sprint(rec["unmet"]) != "[mode]" {
			t.Fatalf("settings record = %v", rec)
		}
	}
}

// The owner's mode ceiling binds the mode in effect, also one nobody set:
// an adapter that starts in a mode outside it fails the setup before any
// work. An adjustment whose model switch moves a requested mode is refused.
func TestModeCeilingCheckedBeforeWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t, func(s *host.Spec) { s.Profile.Constraints = &host.Constraints{ModeCeiling: []string{"plan"}} })
	e.start()
	_, err := e.prompt("task-1", "att-1", "nonce-ceil-1", "hi")
	if rpcCode(err) != host.CodeUnavailable || !strings.Contains(err.Error(), `mode "default" in effect is outside the modes the owner allows (plan)`) {
		t.Fatalf("err = %v", err)
	}
	if rec := e.last(host.RecSettingsApplied); fmt.Sprint(rec["unmet"]) != "[mode]" || e.count(host.RecPromptIntent) != 0 {
		t.Fatalf("settings record = %v, intents %d", rec, e.count(host.RecPromptIntent))
	}

	e = newEnv(t, func(s *host.Spec) {
		s.Profile.Mode = "plan"
		s.Profile.Adjust = host.Adjustments{Modes: []string{"default", "plan"}, Models: []string{"fake-a", "fake-c"}}
		s.Profile.Constraints = &host.Constraints{ModeCeiling: []string{"default", "plan"}, Requested: []string{"mode"}}
	})
	e.start()
	_, err = promptWith(e, "att-1", "nonce-ceil-2", &host.Settings{Revision: 1, Values: map[string]string{"model": "fake-c"}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), `mode is "default" after the other settings, not "plan"`) {
		t.Fatalf("adjust moving a requested mode: %v", err)
	}
}

func TestUpdateBeforeARefusedSpeedStands(t *testing.T) {
	e := newEnv(t, func(s *host.Spec) {
		s.Profile.Provider, s.Profile.Speed = "claude", harness.SpeedFast
		s.Profile.Adapter.Env["FAKE_ACP_SPEED"] = "fast"
	})
	e.start()
	if _, err := promptWith(e, "att-1", "nonce-refuse-1", nil); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if h, _ := e.hello(); h.Settings["speed"] != harness.SpeedFast {
		t.Fatalf("after setup %v", h.Settings)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "speed.refuse"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := promptWith(e, "att-2", "nonce-refuse-2", &host.Settings{Revision: 1, Values: map[string]string{"speed": harness.SpeedFast}})
	if rpcCode(err) != host.CodeSettings || !strings.Contains(err.Error(), "fast mode control rejected") {
		t.Fatalf("err = %v", err)
	}
	h, _ := e.hello()
	if h.Settings["speed"] != harness.SpeedNormal || !slices.Contains(h.Unverified, "speed") || e.count(host.RecSettingsChanged) != 1 {
		t.Fatalf("settings %v unverified %v, %d changes", h.Settings, h.Unverified, e.count(host.RecSettingsChanged))
	}
}

func TestDeferredSetupKeepsOrigin(t *testing.T) {
	origin := func(rec map[string]any) string {
		o, _ := rec["origins"].(map[string]any)
		m, _ := o["model"].(map[string]any)
		return fmt.Sprintf("%v/%v", m["request"], m["revision"])
	}
	for _, c := range []struct {
		name     string
		revision map[string]string
		fails    bool
		after    string // the model's origin on the revision's own record
	}{
		{"revision fails", map[string]string{"model": "c", "thought_level": "high"}, true, "<nil>/<nil>"},
		{"revision succeeds", map[string]string{"model": "c"}, false, "revision/1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, func(s *host.Spec) { s.Profile.Provider, s.Profile.Model = "claude", "b" })
			e.start("FAKE_ACP_ALIASES=1")
			if _, err := promptWith(e, "att-1", "nonce-org-1", nil); err != nil {
				t.Fatal(err)
			}
			e.phase(host.PhaseEnded)
			if got := origin(e.last(host.RecSettingsApplied)); got != "launch/<nil>" {
				t.Fatalf("first setup origin %s", got)
			}
			e.killHost()
			e.start("FAKE_ACP_ALIASES=1", "FAKE_ACP_DROP_MODEL=fake-b")
			_, err := promptWith(e, "att-2", "nonce-org-2", &host.Settings{Revision: 1, Values: c.revision})
			if c.fails != (rpcCode(err) == host.CodeSettings) {
				t.Fatalf("revision: %v", err)
			}
			setup := e.last(host.RecSettingsApplied)
			if targets, _ := setup["targets"].(map[string]any); targets["model"] != "fake-b" || origin(setup) != "launch/<nil>" {
				t.Fatalf("deferred setup targets %v origin %s", setup["targets"], origin(setup))
			}
			if got := origin(e.last(host.RecSettingsAdjusted)); got != c.after {
				t.Fatalf("revision origin %s, want %s", got, c.after)
			}
			if !c.fails {
				return
			}
			e.killHost()
			e.start("FAKE_ACP_ALIASES=1")
			v, err := promptWith(e, "att-3", "nonce-org-3", &host.Settings{Revision: 2, Values: map[string]string{"mode": "plan"}})
			if err != nil || v.Settings["model"] != "fake-b" {
				t.Fatalf("restore = %+v %v", v, err)
			}
			if got := origin(e.last(host.RecSettingsApplied)); got != "launch/<nil>" {
				t.Fatalf("restore origin %s", got)
			}
		})
	}
}
