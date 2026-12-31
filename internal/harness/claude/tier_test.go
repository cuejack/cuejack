package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTierFromAccountNotice(t *testing.T) {
	long := strings.Repeat("x", 60)
	for _, c := range []struct {
		name, method, params string
		tier                 string
		ok                   bool
	}{
		{"account", authStatusMethod, `{"authStatus":{"kind":"account","label":"Claude Max","account":{"email":"a@b.invalid","organization":"Org","plan":"max"}}}`, "max", true},
		{"account without a plan", authStatusMethod, `{"authStatus":{"kind":"account","label":"Claude","account":{"email":"a@b.invalid"}}}`, "", true},
		{"api key", authStatusMethod, `{"authStatus":{"kind":"api_key","label":"Anthropic API key","account":{"plan":"max"}}}`, "", true},
		{"signed out", authStatusMethod, `{"authStatus":{"kind":"none","label":"Not logged in"}}`, "", true},
		{"no status", authStatusMethod, `{}`, "", false},
		{"not json", authStatusMethod, `[`, "", false},
		{"a wrong type", authStatusMethod, `{"authStatus":{"kind":1}}`, "", false},
		{"another method", "_claude/other", `{"authStatus":{"kind":"account","account":{"plan":"max"}}}`, "", false},
		{"bounded", authStatusMethod, `{"authStatus":{"kind":"account","account":{"plan":"` + long + `\nsecond"}}}`, strings.Repeat("x", maxTier), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tier, ok := Plugin{}.Tier(c.method, json.RawMessage(c.params))
			if tier != c.tier || ok != c.ok {
				t.Fatalf("Tier = %q %v, want %q %v", tier, ok, c.tier, c.ok)
			}
		})
	}
}
