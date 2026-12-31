package harness

import (
	"slices"
	"testing"
)

type credHosted struct {
	hostedOnly
	creds []string
}

func (p credHosted) CredentialEnv() []string { return p.creds }

func TestForeignCredentials(t *testing.T) {
	r, err := NewRegistry(
		credHosted{hostedOnly{"alpha"}, []string{"ALPHA_TOKEN", "SHARED_KEY"}},
		credHosted{hostedOnly{"beta"}, []string{"BETA_KEY", "SHARED_KEY"}},
		hostedOnly{"gamma"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"alpha": {"BETA_KEY"},
		"beta":  {"ALPHA_TOKEN"},
		"gamma": {"ALPHA_TOKEN", "BETA_KEY", "SHARED_KEY"},
		"":      {"ALPHA_TOKEN", "BETA_KEY", "SHARED_KEY"},
	} {
		if got := r.ForeignCredentials(name); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
	if got := (*Registry)(nil).ForeignCredentials("alpha"); got != nil {
		t.Errorf("nil registry: %v", got)
	}
	env := WithoutEnv([]string{"PATH=/bin", "BETA_KEY=synthetic", "BETA_KEYS=kept"}, r.ForeignCredentials("alpha"))
	if !slices.Equal(env, []string{"PATH=/bin", "BETA_KEYS=kept"}) {
		t.Errorf("env = %v", env)
	}
	for _, bad := range []string{"", "lower_key", "A-B", "A=B", "1KEY"} {
		if _, err := NewRegistry(credHosted{hostedOnly{"alpha"}, []string{bad}}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
