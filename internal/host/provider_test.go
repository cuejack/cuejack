package host

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// seeds are plugin seeds as the composition root passes them: the Cuejack
// default mode and the high-permission marks.
var seeds = map[string]harness.Catalog{
	"claude": {CuejackDefaultMode: "bypassPermissions", Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}, {ID: "bypassPermissions", HighPermission: true}}},
	"codex":  {CuejackDefaultMode: "agent-full-access", Modes: []harness.Choice{{ID: "agent"}, {ID: "agent-full-access", HighPermission: true}}},
}

// A provider entry is the owner's optional limits and default model and
// effort: it fills what its profiles leave out, its defaults rank below a
// profile's values and a call's options, and a requested option must lie in
// a list it gives. A profile never restricts; a profile outside the entry is
// refused at load. The snapshot records the owner's limits and the seed's
// high-permission modes.
func TestProviderConfig(t *testing.T) {
	cfg, err := LoadConfig(plugins, writeProfiles(t, `{"providers":{"claude":{"adapter":{"command":["/opt/acp/claude"],"package":"@x/claude-acp@1"},"path":"/opt/bin/claude",
		"model":"sonnet","effort":"medium","modes":["default","acceptEdits","plan"],"models":["sonnet","opus"],"efforts":["low","medium","high"]}},
	"profiles":[{"name":"review","purpose":"review","provider":"claude","model":"opus","mode":"plan"},
		{"name":"sh","purpose":"generic","adapter":{"command":["/bin/sh"]},"model":"m1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = seeds
	owner := map[string]string{"claude": "default"}
	review, _ := cfg.Profile("review")
	if review.Adapter.Command[0] != "/opt/acp/claude" || review.Path != "/opt/bin/claude" ||
		review.Mode != "plan" || review.Model != "opus" || review.Effort != "medium" {
		t.Fatalf("profile filled from its provider = %+v", review)
	}
	// Precedence: provider defaults < profile < call options; the mode:
	// call < profile < owner setting.
	for _, c := range []struct {
		profile, provider string
		o                 Options
		want              Options
		source            string
	}{
		{"", "claude", Options{}, Options{Mode: "default", Model: "sonnet", Effort: "medium"}, ModeFromOwner},
		{"review", "", Options{}, Options{Mode: "plan", Model: "opus", Effort: "medium"}, ModeFromProfile},
		{"review", "claude", Options{Model: "sonnet", Effort: "high", Mode: "acceptEdits"}, Options{Mode: "acceptEdits", Model: "sonnet", Effort: "high"}, ModeFromCall},
	} {
		p, err := cfg.Resolve(plugins, c.profile, c.provider, c.o, owner)
		if got := (Options{Mode: p.Mode, Model: p.Model, Effort: p.Effort}); err != nil || got != c.want || p.ModeSource != c.source {
			t.Errorf("resolve %s/%s %+v = %+v %s %v", c.profile, c.provider, c.o, got, p.ModeSource, err)
		}
	}
	// A provider snapshot is a configuration, not a profile: listed nowhere,
	// with the owner's lists as its allowed adjustments, the mode held
	// exactly, and stable when the host re-validates it from the spec.
	p, err := cfg.Resolve(plugins, "", "claude", Options{Model: "opus"}, owner)
	if err != nil || p.Name != "claude" || p.Provider != "claude" || !reflect.DeepEqual(p.Adjust.Models, []string{"sonnet", "opus"}) ||
		!reflect.DeepEqual(p.Constraints, &Constraints{ModeCeiling: []string{"default", "acceptEdits", "plan"}, Requested: []string{"mode", "model"}}) ||
		!reflect.DeepEqual(p.HighPermissionModes, []string{"bypassPermissions"}) || !p.HighPermission("bypassPermissions") || p.HighPermission("default") {
		t.Fatalf("snapshot = %+v %+v %v", p, p.Constraints, err)
	}
	if _, ok := cfg.Profile("claude"); ok || len(cfg.Profiles) != 2 {
		t.Fatal("a provider snapshot became a profile")
	}
	b, _ := json.Marshal(p)
	var back Profile
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if again, err := back.Effective(plugins); err != nil || !reflect.DeepEqual(again, p) {
		t.Fatalf("snapshot not stable through the spec:\n%+v\n%+v %v", again, p, err)
	}
	// Refusals are typed and name the allowed values; nothing is clamped. A
	// default outside the owner's modes is refused with how to set one. A
	// generic profile is not restricted and gets no default mode.
	for _, c := range []struct {
		profile, provider string
		o                 Options
		want              string
	}{
		{"", "claude", Options{Mode: "bypassPermissions"}, `mode "bypassPermissions" is not allowed. The provider claude allows: default, acceptEdits, plan.`},
		{"review", "", Options{Effort: "max"}, `effort "max" is not allowed. The provider claude allows: low, medium, high.`},
	} {
		_, err := cfg.Resolve(plugins, c.profile, c.provider, c.o, owner)
		var oe *OptionError
		if !errors.As(err, &oe) || err.Error() != c.want {
			t.Errorf("resolve %s/%s %+v: %v", c.profile, c.provider, c.o, err)
		}
	}
	if _, err := cfg.Resolve(plugins, "", "claude", Options{}, nil); err == nil ||
		!strings.Contains(err.Error(), "the default mode bypassPermissions (Cuejack default) is not allowed. The provider claude allows: default, acceptEdits, plan. Name a mode; to set the default, give your user this command: cuejack admin settings --default-mode claude=MODE") {
		t.Fatalf("Cuejack default outside the owner's modes: %v", err)
	}
	if p, err := cfg.Resolve(plugins, "sh", "", Options{Model: "m3", Mode: "plan"}, owner); err != nil || p.Model != "m3" || p.Mode != "plan" || p.Constraints.ModeCeiling != nil {
		t.Fatalf("a generic profile restricted a call: %+v %v", p, err)
	}
	if p, err := cfg.Resolve(plugins, "sh", "", Options{}, owner); err != nil || p.Mode != "" || p.ModeSource != "" {
		t.Fatalf("a generic agent got a default mode: %+v %v", p, err)
	}
	for _, c := range []struct{ profile, provider, want string }{
		{"", "codex", "provider codex is not configured. profiles.json has no providers.codex entry and no codex profile."},
		{"", "gemini", `unknown provider "gemini"`},
		{"nope", "", `unknown profile "nope"`},
		{"review", "codex", `profile review is for provider claude; drop the profile or use provider claude`},
		{"", "", "delegate needs a provider or a profile. Providers: claude. Profiles: review (claude), sh (generic)."},
	} {
		if _, err := cfg.Resolve(plugins, c.profile, c.provider, Options{}, owner); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("resolve %s/%s: %v", c.profile, c.provider, err)
		}
	}
	entry := `"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"modes":["default"],"models":["sonnet"]}`
	for name, body := range map[string]string{
		"profile model outside":   `{"providers":{` + entry + `},"profiles":[{"name":"a","purpose":"p","provider":"claude","model":"opus"}]}`,
		"profile mode outside":    `{"providers":{` + entry + `},"profiles":[{"name":"a","purpose":"p","provider":"claude","mode":"plan"}]}`,
		"default outside":         `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"model":"opus","models":["sonnet"]}}}`,
		"unknown provider":        `{"providers":{"gemini":{"adapter":{"command":["/bin/x"]}}}}`,
		"unknown field":           `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"colour":"red"}}}`,
		"bare adapter":            `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["node"]}}}}`,
		"codex without binary":    `{"providers":{"codex":{"adapter":{"command":["/bin/x"]}}}}`,
		"profile constraints":     `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"constraints":{"modeCeiling":["x"]}}]}`,
		"profile high permission": `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"highPermissionModes":["x"]}]}`,
		"profile mode source":     `{"profiles":[{"name":"a","purpose":"p","adapter":{"command":["/bin/x"]},"modeSource":"call"}]}`,
		// modes: [] allows no mode at all.
		"empty modes": `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"modes":[]}}}`,
	} {
		if _, err := LoadConfig(plugins, writeProfiles(t, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The default mode is the daemon's setting, never the file's.
	if _, err := LoadConfig(plugins, writeProfiles(t, `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"mode":"default"}}}`)); err == nil ||
		!strings.Contains(err.Error(), "The default mode is a daemon setting; to set it, give your user this command: cuejack admin settings --default-mode PROVIDER=MODE") {
		t.Fatalf("providers mode: %v", err)
	}
	// The file's profile type has no adjust field: the key fails as unknown
	// in any spelling and with any value, naming the providers section.
	for _, key := range []string{"adjust", "Adjust", "ADJUST"} {
		for _, value := range []string{`{"modes":["plan"]}`, `{}`, `{"modes":[]}`, `null`} {
			body := `{"profiles":[{"name":"a","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/bin/x"]},"` + key + `":` + value + `}]}`
			if _, err := LoadConfig(plugins, writeProfiles(t, body)); err == nil || !strings.Contains(err.Error(), `the key "`+key+`" is removed. Profiles do not restrict values`) ||
				!strings.Contains(err.Error(), "providers entry") {
				t.Fatalf("profile %s %s: %v", key, value, err)
			}
		}
	}
}

// A file without provider entries keeps loading. A provider takes its
// launch configuration (adapter, binary) from its profiles when they agree
// on it, with no defaults and no limits: a provider delegate sets the mode
// (owner setting, else the Cuejack default) and only what the call names
// besides; the harness's defaults apply to model and effort.
func TestLaunchFromProfiles(t *testing.T) {
	path := writeProfiles(t, `{"profiles":[
		{"name":"impl","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/opt/acp/claude"]},"model":"opus","mode":"acceptEdits"},
		{"name":"rev","purpose":"p","provider":"claude","path":"/bin/sh","adapter":{"command":["/opt/acp/claude"]},"mode":"plan","model":"haiku"},
		{"name":"cx1","purpose":"p","provider":"codex","adapter":{"command":["/opt/acp/codex"]},"path":"/opt/bin/codex"},
		{"name":"cx2","purpose":"p","provider":"codex","adapter":{"command":["/opt/acp/codex"]},"path":"/elsewhere/codex"}]}`)
	cfg, err := LoadConfig(plugins, path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = seeds
	h, ok := cfg.Providers["claude"]
	if !ok || !h.Derived || h.Model != "" || h.Models != nil || h.Modes != nil || h.Adapter.Command[0] != "/opt/acp/claude" {
		t.Fatalf("claude from its profiles = %+v", h)
	}
	if _, ok := cfg.Providers["codex"]; ok || !strings.Contains(cfg.Underived["codex"], "Profiles cx1 and cx2 use different adapters or binaries") {
		t.Fatalf("codex from disagreeing profiles: %v", cfg.Underived)
	}
	p, err := cfg.Resolve(plugins, "", "claude", Options{}, nil)
	if err != nil || p.Mode != "bypassPermissions" || p.ModeSource != ModeFromCuejack || p.Model != "" || p.Effort != "" ||
		p.Constraints == nil || strings.Join(p.Constraints.Requested, ",") != "mode" || p.Constraints.ModeCeiling != nil {
		t.Fatalf("provider delegate without options = %+v %+v %v", p, p.Constraints, err)
	}
	p, err = cfg.Resolve(plugins, "", "claude", Options{Model: "fable"}, map[string]string{"claude": "plan"})
	if err != nil || p.Model != "fable" || p.Mode != "plan" || p.ModeSource != ModeFromOwner || strings.Join(p.Constraints.Requested, ",") != "mode,model" {
		t.Fatalf("provider delegate with the owner's mode = %+v %v", p, err)
	}
	// A profile pre-fills and never limits; its mode ranks above the owner's.
	if p, err := cfg.Resolve(plugins, "impl", "", Options{Model: "haiku", Mode: "default"}, nil); err != nil || p.Model != "haiku" || p.Mode != "default" {
		t.Fatalf("a profile restricted a call: %+v %v", p, err)
	}
	if p, err := cfg.Resolve(plugins, "rev", "", Options{}, map[string]string{"claude": "default"}); err != nil || p.Mode != "plan" || p.ModeSource != ModeFromProfile {
		t.Fatalf("profile without options = %+v %v", p, err)
	}
	if ps, err := LoadProfiles(path); err != nil || len(ps) != 4 {
		t.Fatalf("profiles = %d %v", len(ps), err)
	}
}

// One delegate shape: a provider, a profile, or both. A model or effort
// nobody gives is not set; an entry that lists no models, efforts or modes
// leaves them to the adapter (stage 2) and the catalog (stage 1). `modes: []`
// allows no mode and is refused at load. Renamed keys fail to load and name
// the new key.
func TestOneDelegateShape(t *testing.T) {
	cfg, err := LoadConfig(plugins, writeProfiles(t, `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/opt/acp/claude"]},"modes":["default","plan"]}},
		"profiles":[{"name":"impl","purpose":"p","provider":"claude","model":"opus","effort":"high"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seeds = seeds
	owner := map[string]string{"claude": "default"}
	if p, err := cfg.Resolve(plugins, "", "claude", Options{}, owner); err != nil || p.Model != "" || p.Mode != "default" {
		t.Fatalf("no model = %+v %v", p, err)
	}
	if p, err := cfg.Resolve(plugins, "", "claude", Options{Model: "anything", Effort: "max"}, owner); err != nil || p.Model != "anything" || p.Effort != "max" {
		t.Fatalf("models and efforts not listed = %+v %v", p, err)
	}
	if _, err := cfg.Resolve(plugins, "", "claude", Options{Mode: "bypassPermissions"}, owner); err == nil {
		t.Fatal("a mode outside the owner's list was accepted")
	}
	if _, err := LoadConfig(plugins, writeProfiles(t, `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]},"modes":[]}}}`)); err == nil ||
		!strings.Contains(err.Error(), "modes is empty, so it allows no mode") {
		t.Fatalf("empty modes: %v", err)
	}
	open, err := LoadConfig(plugins, writeProfiles(t, `{"providers":{"claude":{"path":"/bin/sh","adapter":{"command":["/bin/x"]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	open.Seeds = seeds
	if p, err := open.Resolve(plugins, "", "claude", Options{Mode: "plan"}, owner); err != nil || p.Mode != "plan" || p.Constraints.ModeCeiling != nil {
		t.Fatalf("an entry without modes restricted the mode: %+v %v", p, err)
	}
	// A profile pre-fills; the call's fields replace; the provider may be named too.
	if p, err := cfg.Resolve(plugins, "impl", "claude", Options{Effort: "low"}, owner); err != nil || p.Model != "opus" || p.Effort != "low" || p.Provider != "claude" {
		t.Fatalf("profile with fields = %+v %v", p, err)
	}
	for old, body := range map[string]string{
		`"harnesses" is renamed. Use "providers"`:           `{"harnesses":{}}`,
		`"harness" is renamed. Use "provider" in a profile`: `{"profiles":[{"name":"a","purpose":"p","harness":"claude","adapter":{"command":["/bin/x"]}}]}`,
	} {
		if _, err := LoadConfig(plugins, writeProfiles(t, body)); err == nil || !strings.Contains(err.Error(), old) {
			t.Errorf("%s: %v", body, err)
		}
	}
}

// The file's profile type carries every Profile field an owner sets, and
// none that only a delegation sets (adjust, constraints,
// highPermissionModes, modeSource, speedSource), which stored snapshots still read
// through Profile.
func TestFileProfileFields(t *testing.T) {
	names := func(v any) map[string]bool {
		out := map[string]bool{}
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
			out[name] = true
		}
		return out
	}
	file, all := names(fileProfile{}), names(Profile{})
	for name := range all {
		delegation := name == "adjust" || name == "constraints" || name == "highPermissionModes" || name == "modeSource" || name == "speedSource"
		if file[name] == delegation {
			t.Errorf("field %s: in the file type %v", name, file[name])
		}
	}
	if len(file) != len(all)-5 {
		t.Fatalf("file fields %v", file)
	}
	var p Profile
	if err := json.Unmarshal([]byte(`{"name":"p","adjust":{"models":["opus"]},"highPermissionModes":["x"]}`), &p); err != nil ||
		strings.Join(p.Adjust.Models, ",") != "opus" || len(p.HighPermissionModes) != 1 {
		t.Fatalf("a stored snapshot no longer reads: %+v %v", p, err)
	}
}
