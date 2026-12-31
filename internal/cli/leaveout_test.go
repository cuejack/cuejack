package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

func TestLeaveOutRows(t *testing.T) {
	s := service.Settings{
		HostedLeaveOut: map[string]json.RawMessage{"codex": json.RawMessage(`{"mcpServers":["ghost"],"plugins":["my.plugin@m"]}`)},
		LeaveOutNotApplied: map[string][]harness.NotApplied{"codex": {
			{Kind: harness.EntryMCPServer, Name: "ghost", Reason: harness.CannotLeaveOut},
			{Kind: harness.EntryPlugin, Name: "my.plugin@m", Reason: harness.NotAddressable}}},
	}
	var b strings.Builder
	tw := table(&b)
	leaveOutRows(tw, s)
	tw.Flush()
	for _, want := range []string{
		"leave out codex    plugin my.plugin@m, MCP server ghost",
		"not applied codex  MCP server ghost: the harness cannot leave out one server. Turn it off in its config; plugin my.plugin@m: the harness cannot address this name",
	} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("want %q in\n%s", want, b.String())
		}
	}
}
