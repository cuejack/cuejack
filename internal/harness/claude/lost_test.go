package claude

import (
	"encoding/json"
	"testing"
)

// Only the exact code, the whole message and no data.
func TestAgentLost(t *testing.T) {
	const died = "The Claude Agent process exited unexpectedly. Please start a new session."
	for _, c := range []struct {
		code    int
		message string
		data    string
		want    bool
	}{
		{-32603, "Internal error: " + died, "", true},
		{-32603, "Internal error: The Claude Agent session has ended. Please start a new session.", "", true},
		{-32603, "Internal error: API Error: 529 Overloaded", "", false},
		{-32603, "Internal error: I read this: " + died, "", false},
		{-32000, "Internal error: " + died, "", false},
		{-32603, died, "", false},
		{-32603, "Internal error: " + died, `{"errorKind":"unknown"}`, false},
	} {
		if got := (Plugin{}).AgentLost(c.code, c.message, json.RawMessage(c.data)); got != c.want {
			t.Errorf("%d %q: %v", c.code, c.message, got)
		}
	}
}
