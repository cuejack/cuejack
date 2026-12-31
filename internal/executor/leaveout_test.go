package executor_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
)

func (e *env) setLeaveOut(provider string, l harness.LeaveOut) {
	e.t.Helper()
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &s.Revision, HostedLeaveOut: map[string]harness.LeaveOut{provider: l}}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) optionsLog() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "options.log"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestOwnerLeaveOutReachesTheSession(t *testing.T) {
	e := sleepEnv(t, 2, "FAKE_ACP_RESUME=1")
	e.setLeaveOut("claude", harness.LeaveOut{Plugins: []string{"discord@claude-plugins-official"}, MCPServers: []string{"playwright"}})
	tk := e.delegate("hello")
	if o := tk.Options; o != nil && o.Context != nil && o.Context.LeftOut != nil {
		t.Fatalf("the delegate answer claims a list before any start: %+v", o.Context.LeftOut)
	}
	e.wait(tk, "no report", state("input-required/no-report"))
	if got := e.optionsLog(); len(got) != 1 || got[0] != `session/new {"askWhenAutoModeCannotCheck":false,"settings":{"deniedMcpServers":[{"serverName":"playwright"}],"enabledPlugins":{"discord@claude-plugins-official":false},"remoteControlAtStartup":false}}` {
		t.Fatalf("options.log %q", got)
	}
	if e.prompts("Not loaded in this session: plugin discord@claude-plugins-official, MCP server playwright (owner setting).") != 1 {
		t.Fatal("the brief turn does not name what was left out")
	}
	applied := func() string {
		o := e.task(tk.ID).Options
		if o == nil || o.Context == nil || o.Context.LeftOut == nil {
			return ""
		}
		return strings.Join(o.Context.LeftOut.Applied.Entries(), ",")
	}
	if got := applied(); got != "plugin discord@claude-plugins-official,MCP server playwright" {
		t.Fatalf("task view leftOut %q", got)
	}
	if line := service.OptionsLine(e.task(tk.ID).Options); !strings.Contains(line, "left out by the owner: plugin discord@claude-plugins-official, MCP server playwright") {
		t.Fatalf("options line %q", line)
	}
	// The owner clears the list while the adapter runs: the view keeps
	// what that adapter applied.
	e.setLeaveOut("claude", harness.LeaveOut{MCPServers: []string{"other"}})
	if got := applied(); got != "plugin discord@claude-plugins-official,MCP server playwright" {
		t.Fatalf("task view after the owner's change, adapter still running: %q", got)
	}
	dir := e.hostDir(tk)
	e.eventually("the adapter asleep", func() bool { return count(dir, host.RecAdapterSleep) == 1 })
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the woken turn", func() bool { return e.prompts("go on") == 1 && len(e.optionsLog()) == 2 })
	if got := e.optionsLog(); got[1] != `session/resume {"askWhenAutoModeCannotCheck":false,"settings":{"deniedMcpServers":[{"serverName":"other"}],"remoteControlAtStartup":false}}` {
		t.Fatalf("options.log %q", got)
	}
	if e.prompts("Not loaded in this session: MCP server other (owner setting).") != 1 {
		t.Fatal("the woken adapter's first prompt does not name its list")
	}
	e.eventually("the view after the wake", func() bool { return applied() == "MCP server other" })
}

func TestLeaveOutNamesStayWithTheOwner(t *testing.T) {
	e := sleepEnv(t, 0)
	e.setLeaveOut("claude", harness.LeaveOut{Plugins: []string{"private-company@internal"}, MCPServers: []string{"private-payroll"}})
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	list, err := e.svc.Agents(e.ctx, service.Agent, service.AgentsRequest{Originator: "orig", Scope: service.ScopeAll})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(list)
	if strings.Contains(string(b), "private-") {
		t.Fatalf("the agents read names the owner's setup: %s", b)
	}
	s, err := e.svc.Settings(e.ctx, service.Agent)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(s); strings.Contains(string(b), "private-") {
		t.Fatalf("an agent's settings read names the owner's setup: %s", b)
	}
	if s, err := e.svc.Settings(e.ctx, service.Owner); err != nil || len(s.HostedLeaveOut["claude"]) == 0 {
		t.Fatalf("the owner's settings read: %v %v", s.HostedLeaveOut, err)
	}
}

func TestCodexEntriesNotAppliedAreStated(t *testing.T) {
	e := providerSleepEnv(t, 0, "codex")
	e.setLeaveOut("codex", harness.LeaveOut{Plugins: []string{"my.plugin@market", "gmail@openai-curated"}, MCPServers: []string{"cuejack-test-absent"}})
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	o := e.task(tk.ID).Options
	if o == nil || o.Context == nil || o.Context.LeftOut == nil {
		t.Fatalf("task options %+v", o)
	}
	lo := o.Context.LeftOut
	want := []harness.NotApplied{{Kind: harness.EntryMCPServer, Name: "cuejack-test-absent", Reason: harness.CannotLeaveOut},
		{Kind: harness.EntryPlugin, Name: "my.plugin@market", Reason: harness.NotAddressable}}
	if strings.Join(lo.Applied.Plugins, ",") != "gmail@openai-curated" || len(lo.Applied.MCPServers) != 0 || !slices.Equal(lo.NotApplied, want) {
		t.Fatalf("leftOut %+v", lo)
	}
	b, err := os.ReadFile(filepath.Join(e.agent, "codex_path"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "'plugins.gmail@openai-curated.enabled=false'") || strings.Contains(string(script), "cuejack-test-absent") || strings.Contains(string(script), "my.plugin") {
		t.Fatalf("wrapper %s", script)
	}
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil || !slices.Equal(s.LeaveOutNotApplied["codex"], want) {
		t.Fatalf("owner's not applied %+v %v", s.LeaveOutNotApplied, err)
	}
	if s, err := e.svc.Settings(e.ctx, service.Agent); err != nil || s.LeaveOutNotApplied != nil {
		t.Fatalf("an agent's settings read: %+v %v", s.LeaveOutNotApplied, err)
	}
}

func TestLeaveOutRefusedWithoutTheCapability(t *testing.T) {
	e := newEnv(t)
	s, err := e.svc.Settings(e.ctx, service.Owner)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.UpdateSettings(e.ctx, service.Owner, service.SettingsPatch{Revision: &s.Revision, HostedLeaveOut: map[string]harness.LeaveOut{"nosuch": {MCPServers: []string{"x"}}}})
	if err == nil || !strings.Contains(err.Error(), "cannot leave out plugins or MCP servers") {
		t.Fatalf("a provider without the capability: %v", err)
	}
	tk := e.delegate("hello")
	e.wait(tk, "no report", state("input-required/no-report"))
	if got := e.optionsLog(); len(got) != 1 || got[0] != "session/new null" {
		t.Fatalf("a generic agent's options.log %q", got)
	}
}
