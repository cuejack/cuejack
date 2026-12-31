package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
)

func TestAgentLineCarriesHighPermission(t *testing.T) {
	t.Parallel()
	for mark, want := range map[bool]bool{true: true, false: false} {
		b, err := json.Marshal(agentItem(service.AgentView{Handle: "claude-abc123", Kind: "executor", HighPermission: mark}, false))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `"highPermission":true`) != want {
			t.Fatalf("mark %v: %s", mark, b)
		}
	}
}

func TestAgentLineSaysWhyAwake(t *testing.T) {
	t.Parallel()
	for r, want := range map[*host.AwakeReason]string{
		{Kind: host.AwakeBackground, Count: 1}: `"awake":"1 background process"`,
		{Kind: host.AwakeHarness}:              "", // no words for a harness that does not sleep
		nil:                                    "",
	} {
		b, err := json.Marshal(agentItem(service.AgentView{Handle: "claude-abc123", Kind: "executor", Status: "idle", Awake: r}, false))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), `"awake"`); got != (want != "") || !strings.Contains(string(b), want) {
			t.Fatalf("reason %+v: %s", r, b)
		}
	}
}
