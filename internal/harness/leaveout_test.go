package harness_test

import (
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

func TestLeaveOutCheckAndLine(t *testing.T) {
	ok := harness.LeaveOut{Plugins: []string{"b@m", "a@m"}, MCPServers: []string{"playwright"}}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []harness.LeaveOut{
		{MCPServers: []string{""}},
		{MCPServers: []string{"a b"}},
		{Plugins: []string{"x\n"}},
		{MCPServers: []string{"a", "a"}},
		{MCPServers: make([]string, harness.MaxLeaveOutEntries+1)},
		{MCPServers: []string{strings.Repeat("a", 201)}},
	} {
		if bad.Check() == nil {
			t.Fatalf("%+v passed", bad)
		}
	}
	if got := ok.Sorted().Line(); got != "Not loaded in this session: plugin a@m, plugin b@m, MCP server playwright (owner setting)." {
		t.Fatalf("line %q", got)
	}
	if (harness.LeaveOut{}).Line() != "" {
		t.Fatal("an empty list has a line")
	}
}
