package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

func TestLeaveOutSetting(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	s, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(role Role, m map[string]harness.LeaveOut) (Settings, error) {
		return svc.UpdateSettings(ctx, role, SettingsPatch{Revision: &s.Revision, HostedLeaveOut: m})
	}
	if _, err := patch(Agent, map[string]harness.LeaveOut{"claude": {MCPServers: []string{"x"}}}); CodeOf(err) != PermissionDenied {
		t.Fatalf("an agent changed the list: %v", err)
	}
	for _, bad := range []map[string]harness.LeaveOut{
		{"nosuch": {MCPServers: []string{"x"}}},
		{"claude": {MCPServers: []string{harness.BridgeServer}}},
		{"claude": {Plugins: []string{"no-marketplace"}}},
		{"codex": {MCPServers: []string{harness.BridgeServer}}},
		{"claude": {MCPServers: []string{"a", "a"}}},
	} {
		if _, err := patch(Owner, bad); CodeOf(err) != InvalidArgument {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	s, err = patch(Owner, map[string]harness.LeaveOut{"claude": {MCPServers: []string{"z-not-installed", "playwright"}}, "codex": {Plugins: []string{"gmail@openai-curated"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(s.HostedLeaveOut["claude"]); got != `{"mcpServers":["playwright","z-not-installed"]}` {
		t.Fatalf("stored %s", got)
	}
	s, err = patch(Owner, map[string]harness.LeaveOut{"claude": {}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.HostedLeaveOut["claude"]; ok || s.HostedLeaveOut["codex"] == nil {
		t.Fatalf("after removing claude's: %v", s.HostedLeaveOut)
	}
	view, err := svc.OwnerSettings(ctx, Owner)
	if err != nil || view.Fields["hostedLeaveOut"].Class != "Owner" {
		t.Fatalf("owner settings view %+v %v", view.Fields["hostedLeaveOut"], err)
	}
	if _, ok := view.Fields["leaveOutNotApplied"]; ok {
		t.Fatal("the owner settings view lists a fact of sessions as a setting")
	}
	// An agent's settings read has no names.
	if a, err := svc.Settings(ctx, Agent); err != nil || a.HostedLeaveOut != nil {
		t.Fatalf("agent settings %v %v", a.HostedLeaveOut, err)
	}
	if task.OwnerSettingLabel("hostedLeaveOut/codex") != "Left out of hosted codex sessions" {
		t.Fatal(task.OwnerSettingLabel("hostedLeaveOut/codex"))
	}
}

func TestLeftOutOnOptions(t *testing.T) {
	t.Parallel()
	l := leftOut(json.RawMessage(`{"applied":{"mcpServers":["a"]},"notApplied":[{"kind":"mcpServer","name":"ghost","reason":"cannotLeaveOut"}]}`))
	if l == nil || strings.Join(l.Applied.MCPServers, ",") != "a" || len(l.NotApplied) != 1 {
		t.Fatalf("%+v", l)
	}
	for _, raw := range []string{``, `{}`, `{"applied":{}}`, `{"applied":"x"}`} {
		if l := leftOut(json.RawMessage(raw)); l != nil {
			t.Fatalf("%q: %+v", raw, l)
		}
	}
	o := &TaskOptions{Requested: map[string]string{}, Context: &ContextOptions{Status: OptionsPending, LeftOut: l}}
	if line := OptionsLine(o); !strings.HasSuffix(line, "; left out by the owner: MCP server a; not left out: MCP server ghost: the harness cannot leave out one server. Turn it off in its config") {
		t.Fatal(line)
	}
}
