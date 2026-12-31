package harness_test

import (
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
)

// Each plugin gives its harness's words; what no plugin names stays as it is.
func TestDisplay(t *testing.T) {
	r, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{}, antigravity.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ harness, name, short, from string }{
		{"claude", "Claude Code", "Claude", "Claude"},
		{"codex", "Codex", "Codex", "Codex"},
		{"antigravity", "Antigravity", "Antigravity", "Antigravity"},
		{"else", "else", "else", ""},
	} {
		if n, s, f := r.DisplayName(c.harness), r.ShortName(c.harness), r.UsageFrom(c.harness, "a source"); n != c.name || s != c.short || f != c.from {
			t.Errorf("%s: %q %q %q", c.harness, n, s, f)
		}
		if _, ok := r.Logo(c.harness); ok != (c.harness != "else") {
			t.Errorf("%s: logo %t", c.harness, ok)
		}
	}
	for _, c := range []struct{ harness, model, want string }{
		{"codex", "gpt-6.1-sol", "sol 6.1"}, {"codex", "gpt-6-astra", "astra 6"}, {"codex", "gpt-5.6-terra", "5.6-terra"}, {"codex", "gpt-5.5", "5.5"}, {"codex", "gpt-", "gpt-"}, {"claude", "claude-", "claude-"}, {"antigravity", "gpt-", "gpt-"},
		{"claude", "claude-opus-5-5", "opus 5.5"}, {"claude", "claude-sonnet-4-6-20261001", "sonnet 4.6"}, {"claude", "opus", "opus"},
		{"claude", "claude-fable-5-2", "fable-5-2"}, {"claude", "other-model", "other-model"}, {"claude", "", ""},
		{"antigravity", "claude-sonnet-5-5", "sonnet 5.5"}, {"antigravity", "gemini-4-neon", "gemini-4-neon"}, {"antigravity", "gpt-oss-120b-medium", "oss-120b-medium"},
		{"else", "claude-opus-5-5", "claude-opus-5-5"}, {"", "m", "m"},
	} {
		if got := r.ShortModel(c.harness, c.model); got != c.want {
			t.Errorf("%s runs %s: %q, want %q", c.harness, c.model, got, c.want)
		}
	}
	var none *harness.Registry
	if none.DisplayName("x") != "x" || none.ShortModel("x", "m") != "m" {
		t.Error("no registry")
	}
}
