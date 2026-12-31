package harness

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

type hostedOnly struct{ name string }

func (p hostedOnly) Name() string                                      { return p.name }
func (hostedOnly) Seed() Catalog                                       { return Catalog{} }
func (hostedOnly) Check(l Launch, _ map[string]string) (Launch, error) { return l, nil }
func (hostedOnly) BridgeTools(string, []string) []string               { return nil }
func (hostedOnly) BridgeInSession() bool                               { return true }
func (hostedOnly) LaunchEnv(string, Launch, *BridgeEnv) ([]string, error) {
	return nil, nil
}
func (hostedOnly) LaunchEnvNames() []string      { return nil }
func (hostedOnly) HomeEnv(string) []string       { return nil }
func (hostedOnly) PrepareDiscovery(string) error { return nil }
func (hostedOnly) OwnerEnvPrefixes() []string    { return nil }
func (hostedOnly) Speed() *SpeedOption           { return nil }
func (hostedOnly) ResolvesModels() bool          { return false }
func (hostedOnly) Without(Launch) []string       { return nil }

type pullOnly struct{ name string }

func (p pullOnly) Name() string                     { return p.name }
func (pullOnly) Kind() Kind                         { return Pull }
func (pullOnly) CheckAddress(json.RawMessage) error { return nil }
func (pullOnly) Binder(BindOptions) (Binder, error) { return nil, nil }
func (pullOnly) TakesHome() bool                    { return false }
func (pullOnly) Bind(context.Context, Call) (string, json.RawMessage, error) {
	return "", nil, nil
}

type neither struct{}

func (neither) Name() string { return "neither" }

type pushWithoutOpen struct{ pullOnly }

func (pushWithoutOpen) Kind() Kind { return Push }

// A plugin may support one capability: the registry finds each by its own
// lookups, and refuses a plugin with none, a duplicate or a push plugin that
// cannot open sessions.
func TestRegistryCapabilities(t *testing.T) {
	r, err := NewRegistry(hostedOnly{"zeta"}, pullOnly{"alpha"}, hostedOnly{"beta"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.HostedNames(); !slices.Equal(got, []string{"beta", "zeta"}) {
		t.Fatalf("hosted names = %v", got)
	}
	if got := r.Names(); !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("attached names = %v", got)
	}
	if _, ok := r.Hosted("alpha"); ok {
		t.Fatal("an attached-only plugin is hosted")
	}
	if _, ok := r.Get("zeta"); ok || r.Has("zeta") {
		t.Fatal("a hosted-only plugin is attached")
	}
	if p, ok := r.For("alpha:s1"); !ok || p.Name() != "alpha" || SessionNative("alpha:s1") != "s1" {
		t.Fatalf("For = %v %v", p, ok)
	}
	if _, ok := r.For("zeta:s1"); ok {
		t.Fatal("an originator bound under a hosted-only plugin")
	}
	if _, ok := r.Binding("alpha"); !ok {
		t.Fatal("no binding")
	}
	if _, ok := r.Binding("zeta"); ok {
		t.Fatal("a hosted-only plugin binds calls")
	}
	if len(r.Pushers()) != 0 {
		t.Fatal("a pull plugin pushes")
	}
	for name, plugins := range map[string][]Plugin{
		"neither":   {neither{}},
		"duplicate": {hostedOnly{"a"}, pullOnly{"a"}},
		"bad name":  {hostedOnly{"A"}},
		"push":      {pushWithoutOpen{pullOnly{"p"}}},
	} {
		if _, err := NewRegistry(plugins...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	var none *Registry
	if none.HostedNames() != nil || none.Names() != nil || none.Has("a") {
		t.Fatal("a nil registry has plugins")
	}
	if _, ok := none.Hosted("a"); ok {
		t.Fatal("a nil registry hosts")
	}
}
