package menubar

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/limitsview/limitstest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The render helper consumes the real Go presentation, never a separate UI mock.
func TestPopoverPresentationFixture(t *testing.T) {
	m := fixtureModel(t)
	if m.Agents != 5 || m.Presentation.AgentCount != "5 agents" || m.Presentation.Repositories[0].Workspaces[1].Agents[0].Activity != "Reading web_test.go" || m.Limits == nil || m.Limits.Cards[0].Windows[0].Words == "" {
		t.Fatalf("bad preview: %+v", m.Presentation)
	}
	if c := m.Presentation.Connected; len(c) != 2 || c[0].Line != "Review the menu bar · 1 min ago" || c[0].Glow != "working" || c[1].Line != "yesterday" {
		t.Fatalf("bad connected agents: %+v", c)
	}
	if m.Presentation.ConnectedHidden != 2 {
		t.Fatal("bad hidden count", m.Presentation.ConnectedHidden)
	}
	if len(m.Machines) != 3 || len(m.Machines[0].Needs) != 2 || !m.Machines[1].Stale || m.Machines[2].Tree != nil {
		t.Fatalf("bad machines: %+v", m.Machines)
	}
	if path := testenv.FixtureOption(t, "CUEJACK_POPOVER_FIXTURE"); path != "" {
		raw, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// fixtureModel shapes web/fixture.json as the controller does; its main
// checkouts are the daemons' inMain fields.
func fixtureModel(t *testing.T) Model {
	t.Helper()
	raw, err := os.ReadFile("web/fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	var s service.Status
	if err = json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	now, err := time.Parse(time.RFC3339, "2026-10-11T23:23:48+08:00")
	if err != nil {
		t.Fatal(err)
	}
	m := shapeAt(plugins, s, now)
	// Display names; the studio's is long enough to be cut.
	m.Settings.MachineNames = map[string]string{"mch_fixture": "Basement Mac mini", "m_mbp": "MacBook Pro 16", "m_studio": "Studio Mac Pro in the back office"}
	shapeMachines(plugins, &m, "mch_fixture", now)
	m.Version = "dev · UI preview"
	// The Usage tab's limit cards: the canvas's state "over" at its clock.
	limits := shapeLimits(plugins, limitsview.Shape(limitstest.States()[1].Parts, 1, limitstest.Now, &limitstest.Reader{Names: plugins}), limitstest.Now)
	m.Limits = &limits
	m.Service = "Background service installed"
	controls := (ServiceSnapshot{Daemon: JobState{Installed: true, Current: true, Running: true}, MenuBar: JobState{Installed: true, Current: true, Running: true}}).Controls()
	m.ServiceControls = &controls
	m.Settings.Revision, m.SettingsRead = 1, true
	m.Settings.NestedDelegation = true
	m.Settings.OwnerWebPort, m.Settings.OwnerWebHosts = 8765, []string{"mac.example.ts.net"}
	m.DirectAddress = DirectAddress(m.Settings)
	// Settings › My Macs with every sync line and four settings that sync
	// changed; render.cjs also shows none and one.
	list := syncList(now)
	list.Identity.DisplayName = "Basement Mac mini"
	m.Macs, m.Conflicts = presentMacs(list, now), presentConflicts(list, now)
	// The setup read as the daemon gives it: every row good, so Settings
	// has nothing to fix (render.cjs adds the fixes).
	setup := `{"integrations":[{"harness":"claude","name":"Claude Code","state":"current","delivery":"push","deliveryDetail":"The Mod starts a turn when a notice comes"},{"harness":"codex","name":"Codex","state":"current","delivery":"push","deliveryDetail":"App-server delivery connected"}],
"permissions":{"background":{"state":"allowed","pane":"x-apple.systempreferences:com.apple.LoginItems-Settings.extension"},"fullDiskAccess":{"state":"not needed","pane":"x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles"},
"folders":[{"name":"Desktop","state":"not used","pane":"x-apple.systempreferences:com.apple.preference.security?Privacy_DesktopFolder"},{"name":"Documents","state":"allowed","pane":"x-apple.systempreferences:com.apple.preference.security?Privacy_DocumentsFolder","uses":[{"path":"/Users/me/Documents/cuejack","why":"repository"}]},{"name":"Downloads","state":"allowed","pane":"x-apple.systempreferences:com.apple.preference.security?Privacy_DownloadsFolder","uses":[{"path":"/Users/me/Downloads/bin","why":"service PATH entry"}]}]},
"adapters":{"dir":"/x","current":"set-0123456789ab","build":"set-0123456789ab","packages":{"@agentclientprotocol/claude-agent-acp":"0.102.0","@zed-industries/codex-acp":"2.6.0"},"clis":[{"provider":"claude","command":"claude","binary":"/bin/claude","state":"checked","adapter":"0.102.0"},{"provider":"codex","command":"codex","binary":"/bin/codex","state":"checked","adapter":"2.6.0"},{"provider":"antigravity","command":"agy","binary":"/bin/agy","own":true,"state":"checked"}],"line":""},
"policy":{"providers":[{"name":"claude","displayName":"Claude Code","defaultMode":{"mode":"default"},"owner":{}},{"name":"codex","displayName":"Codex","defaultMode":{"mode":"high","highPermission":true},"owner":{}},{"name":"antigravity","displayName":"Antigravity","defaultMode":{"mode":"default"},"owner":{}}],"profiles":[],"executorTools":[],"nestedDelegation":true}}`
	if err = json.Unmarshal([]byte(setup), &m.Setup); err != nil {
		t.Fatal(err)
	}
	m.Settings.KeepAwake = "onPower"
	m.Status.KeepAwake = &awake.View{Setting: "onPower", State: "holding"}
	return m
}
