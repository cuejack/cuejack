package claude

import "testing"

func TestAdapterResolvesModels(t *testing.T) {
	if !(Plugin{}).ResolvesModels() {
		t.Fatal("the Claude plugin must declare that its adapter resolves models")
	}
}

func TestLimitModelIsTheFamily(t *testing.T) {
	for in, want := range map[string]string{
		"fable": "fable", "Fable": "fable", "claude-fable-5-2": "fable", "claude-fable-5-1": "fable", "claude-fable-5-2[1m]": "fable",
		"opus[1m]": "opus", "claude-opus-5-5": "opus", "claude-haiku-4-5-20251001": "haiku", "sonnet": "sonnet",
		"default": "default", "claude-3-5-sonnet-20241022": "claude-3-5-sonnet-20241022", "my-model": "my-model", "": "",
	} {
		if got := (Plugin{}).LimitModel(in); got != want {
			t.Errorf("LimitModel(%q) = %q, want %q", in, got, want)
		}
	}
}
