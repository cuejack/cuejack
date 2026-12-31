package menubar

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// machinesStatus is a local status with one paired machine of each kind:
// reachable, unreachable with its last view, without the view scope,
// connecting, and one whose view needs the owner.
func machinesStatus(now time.Time) service.Status {
	age := int64(4)
	view := func(agents ...service.StatusAgent) *service.Status {
		return &service.Status{Repositories: []service.StatusRepository{{Repository: "/remote/app/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
			{Kind: service.WorkspaceWorktree, ID: "ws_remote", Name: "feature", Path: "/remote/app/feature", Agents: agents},
		}}}}
	}
	needs := view(service.StatusAgent{Handle: "asks", RecordedName: task.RecordedName{Name: "Asks", Source: "user"}, Kind: "session", Harness: "codex", Status: "idle", Tasks: []service.StatusTask{{TaskID: "task_r", Title: "Remote", State: "input-required", Reason: "owner-resolution", Unresolved: true}}})
	needs.Approvals = []service.StatusApproval{{ID: "apr_remote", TaskID: "task_r", Summary: "Run make", OwnerOnly: true, Options: []service.StatusOption{{ID: "always", Kind: "allow_always"}}}}
	return service.Status{
		Repositories: []service.StatusRepository{{Repository: "/local/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Path: "/local", Agents: []service.StatusAgent{{Handle: "here", RecordedName: task.RecordedName{Name: "Here", Source: "user"}, Kind: "session", Status: "idle"}}}}}},
		Machines: []service.MachineView{
			{Name: "air", MachineID: "m_air", Reachable: true, UpdatedSecondsAgo: &age, View: needs},
			{Name: "mbp", MachineID: "m_mbp", Reachable: true, UpdatedSecondsAgo: &age, View: view(
				service.StatusAgent{Handle: "w", RecordedName: task.RecordedName{Name: "Worker", Source: "user"}, Kind: "executor", Harness: "codex", Status: "working"},
				service.StatusAgent{Handle: "lost", RecordedName: task.RecordedName{Name: "Lost", Source: "user"}, Kind: "session", Harness: "claude", Status: "unverifiable", Why: "Not loaded."},
			)},
			{Name: "mini", MachineID: "m_mini", UpdatedSecondsAgo: &age, ObservedAt: now.Add(-time.Hour).UTC().Format(time.RFC3339), UnreachableSince: now.Add(-50 * time.Minute).UTC().Format(time.RFC3339), View: view(service.StatusAgent{Handle: "old", RecordedName: task.RecordedName{Name: "Old", Source: "user"}, Kind: "session", Status: "idle"})},
			// A first read that failed: no answer yet, so still connecting.
			{Name: "new", MachineID: "m_new", Reconnecting: true, UnreachableSince: now.Add(-time.Minute).UTC().Format(time.RFC3339)},
			{Name: "peer", MachineID: "m_peer", Reachable: true, UpdatedSecondsAgo: &age},
		},
	}
}

func TestMachineSections(t *testing.T) {
	now := time.Date(2026, 10, 27, 15, 0, 0, 0, time.Local)
	m := shapeAt(plugins, machinesStatus(now), now)
	shapeMachines(plugins, &m, "", now)
	// The icon tells what the header tells: air's need and
	// mbp's working executor; this Mac's own needs and agents stay its own.
	if m.Icon != "needs-you" || !m.NeedsFresh || m.ExecutorsWorking != 1 || len(m.Needs) != 0 || m.Agents != 1 {
		t.Fatalf("icon %s fresh %v working %d needs %+v agents %d", m.Icon, m.NeedsFresh, m.ExecutorsWorking, m.Needs, m.Agents)
	}
	if m.Host != service.HostName() || m.Host == "" {
		t.Fatalf("host = %q", m.Host)
	}
	want := []struct {
		name, line string
		agents     int
		reachable  bool
		stale      bool
		needs      int
		tree       bool
	}{
		{"air", "1 agent · updated 4 s ago", 1, true, false, 2, true},
		{"mbp", "1 agent · updated 4 s ago", 1, true, false, 0, true},
		{"mini", "last seen " + now.Add(-time.Hour).Format("15:04"), 1, false, true, 0, true},
		{"new", "connecting", 0, false, false, 0, false},
		{"peer", "no view", 0, true, false, 0, false},
	}
	if len(m.Machines) != len(want) {
		t.Fatalf("machines = %+v", m.Machines)
	}
	for i, w := range want {
		got := m.Machines[i]
		if got.Name != w.name || got.Line != w.line || got.Agents != w.agents || got.Reachable != w.reachable || got.Stale != w.stale || len(got.Needs) != w.needs || (got.Tree != nil) != w.tree {
			t.Fatalf("machine %d = %+v, want %+v", i, got, w)
		}
	}
	if n := m.Machines[0].Needs; n[0].Summary != "Run make" || n[1].Kind != "resolve" {
		t.Fatalf("air needs = %+v", n)
	}
	mbp := m.Machines[1].Tree
	if ws := mbp.Repositories[0].Workspaces[0]; ws.Label != "feature" || len(ws.Agents) != 2 || ws.Agents[0].Label != "Worker" || ws.Agents[1].Other != "" {
		t.Fatalf("mbp tree = %+v", mbp.Repositories)
	}
	if len(mbp.Other) != 0 {
		t.Fatalf("mbp other = %+v", mbp.Other)
	}
	if got := m.Machines[0].Tree.Repositories[0].Workspaces[0].Agents[0].DisplayState; got != "idle" {
		t.Fatalf("display words: %q", got)
	}
	for _, v := range m.Status.Machines {
		if v.View != nil {
			t.Fatalf("the page model carries the raw view of %s", v.Name)
		}
	}
	if yesterday := now.Add(-26 * time.Hour); sinceLabel(yesterday.UTC().Format(time.RFC3339), now) != yesterday.Format("Jan 2 15:04") {
		t.Fatal("an earlier day shows its date")
	}
	// Notifications stay local: a remote need is never told.
	var p Policy
	p.Observe(service.Status{}, true, false, nil, nil)
	for _, n := range p.Observe(machinesStatus(now), true, false, nil, nil) {
		if strings.Contains(n.ID, "apr_remote") || strings.Contains(n.ID, "task_r") {
			t.Fatalf("a remote need was notified: %+v", n)
		}
	}
	// The policy has no machine selection: an open popover marks this
	// Mac's device and relay-key notices seen under any selection, which
	// is honest because the page shows them under any selection
	// (TestWebMachineSections, "a device-paired card shows").
	notices := machinesStatus(now)
	notices.Devices = []service.StatusDevice{{ID: "dev_1", Name: "phone"}}
	notices.RelayKeys = []service.RelayKeyRequest{{ID: "rk_1", DeviceID: "dev_1", Name: "pad", Fingerprint: "ab12"}}
	var open, closed Policy
	open.Observe(service.Status{}, true, false, nil, nil)
	closed.Observe(service.Status{}, true, false, nil, nil)
	if got := open.Observe(notices, true, true, nil, nil); len(got) != 0 {
		t.Fatalf("seen while open: %+v", got)
	}
	if got := open.Observe(notices, true, false, nil, nil); len(got) != 0 {
		t.Fatalf("told again after close: %+v", got)
	}
	if got := closed.Observe(notices, true, false, nil, nil); len(got) != 1 || !strings.Contains(got[0].Body, "phone is paired") || !strings.Contains(got[0].Body, "pad asks to use the relay") {
		t.Fatalf("closed popover: %+v", got)
	}
	local := shapeAt(plugins, service.Status{}, now)
	shapeMachines(plugins, &local, "", now)
	// Without a pairing this Mac still has its name.
	if local.Host == "" || local.Here != local.Host || local.Machines != nil {
		t.Fatalf("no machines, no filter: %+v", local)
	}
}

func TestMachineDisplayNames(t *testing.T) {
	now := time.Date(2026, 10, 27, 15, 0, 0, 0, time.Local)
	m := shapeAt(plugins, machinesStatus(now), now)
	m.Settings.MachineNames = map[string]string{"mch_self": "Basement Mac mini", "m_air": "Air in the studio"}
	shapeMachines(plugins, &m, "mch_self", now)
	if m.Here != "Basement Mac mini" || m.Host != service.HostName() {
		t.Fatalf("here = %q, host = %q", m.Here, m.Host)
	}
	if m.Machines[0].Name != "Air in the studio" || m.Machines[1].Name != "mbp" {
		t.Fatalf("names = %q, %q", m.Machines[0].Name, m.Machines[1].Name)
	}
	if m.Status.Machines[0].Name != "air" {
		t.Fatalf("the pairing name changed: %q", m.Status.Machines[0].Name)
	}
	// An unknown machine id (its read failed) falls back to the host name.
	shapeMachines(plugins, &m, "", now)
	if m.Here != m.Host {
		t.Fatalf("fallback here = %q, host = %q", m.Here, m.Host)
	}
}

func TestMachineFullView(t *testing.T) {
	now := time.Date(2026, 10, 27, 15, 0, 0, 0, time.Local)
	agent := func(i int) service.StatusAgent {
		return service.StatusAgent{Handle: fmt.Sprintf("a%d", i), RecordedName: task.RecordedName{Name: fmt.Sprintf("Agent %d", i), Source: "user"}, Kind: "session", Harness: "codex", Status: "idle",
			Tasks: []service.StatusTask{{TaskID: fmt.Sprintf("task_%d", i), Title: strings.Repeat("t", 200), State: "completed"}}}
	}
	one, _ := json.Marshal(agent(100000))
	ws := service.StatusWorkspace{Kind: service.WorkspaceDirectory, Path: "/remote/big"}
	for i := 0; i < (780<<10)/(len(one)+1); i++ {
		ws.Agents = append(ws.Agents, agent(i))
	}
	view := service.Status{Repositories: []service.StatusRepository{{Repository: "/remote/big", Kind: service.RepositoryDirectory, Workspaces: []service.StatusWorkspace{ws}}}}
	raw, _ := json.Marshal(view)
	if len(raw) > 768<<10 || len(raw) < 760<<10 {
		t.Fatalf("fixture view is %d bytes, not a full view", len(raw))
	}
	age := int64(1)
	m := shapeAt(plugins, service.Status{Machines: []service.MachineView{{Name: "mbp", MachineID: "m", Reachable: true, UpdatedSecondsAgo: &age, View: &view}}}, now)
	shapeMachines(plugins, &m, "", now)
	if got := len(m.Machines[0].Tree.Repositories[0].Workspaces[0].Agents); got != len(ws.Agents) {
		t.Fatalf("shown %d of %d agents", got, len(ws.Agents))
	}
	model, _ := json.Marshal(m)
	if len(model) > 2*len(raw) {
		t.Fatalf("model is %d bytes for a %d-byte view", len(model), len(raw))
	}
	node := webNode(t)
	path := filepath.Join(t.TempDir(), "full.json")
	if err := os.WriteFile(path, model, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "full").CombinedOutput(); err != nil {
		t.Fatalf("full: %v\n%s", err, out)
	}
}

// In the actual embedded script: the filter (all by default, its label, the
// at-least-one rule, joining and leaving machines), the list merged by folder
// name with read-only tagged remote rows, the mixed needs card, the header
// count, no bridge effect.
func TestWebMachineSections(t *testing.T) {
	node := webNode(t)
	now := time.Now()
	m := shapeAt(plugins, machinesStatus(now), now)
	m.Settings.MachineNames = map[string]string{"mch_self": "Basement Mac mini", "m_air": "Air in the studio", "m_mini": "Mini 😀 top"}
	shapeMachines(plugins, &m, "mch_self", now)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "machines.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "machines").CombinedOutput(); err != nil {
		t.Fatalf("machines: %v\n%s", err, out)
	}
}

// On the shaped fixture, a new remote worktree joins this Mac's main
// checkout's children; a remote group without one stays flat.
func TestWebMergedMachines(t *testing.T) {
	node := webNode(t)
	raw, err := json.Marshal(fixtureModel(t))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "merge.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "merge").CombinedOutput(); err != nil {
		t.Fatalf("merge: %v\n%s", err, out)
	}
}

// A paired machine's tree groups by its daemon's inMain, its paths absent
// here; a view without the field (an older daemon) stays flat.
func TestMachineTreeFromInMain(t *testing.T) {
	now := time.Date(2026, 10, 27, 15, 0, 0, 0, time.Local)
	view := func(inMain string) *service.Status {
		return &service.Status{Repositories: []service.StatusRepository{{Repository: "/absent/cuejack/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
			{Kind: service.WorkspaceWorktree, ID: "ws_tree", Name: "fix", Path: "/absent/cuejack/fix"},
			{Kind: service.WorkspaceLocal, Path: "/absent/cuejack", Branch: "main", InMain: inMain, Agents: []service.StatusAgent{{Handle: "lead", RecordedName: task.RecordedName{Name: "Lead", Source: "owner"}, Kind: "session", Status: "idle"}}},
		}}}}
	}
	age := int64(1)
	m := shapeAt(plugins, service.Status{Machines: []service.MachineView{
		{Name: "mini", MachineID: "m_new", Reachable: true, UpdatedSecondsAgo: &age, View: view(".")},
		{Name: "old", MachineID: "m_old", Reachable: true, UpdatedSecondsAgo: &age, View: view("")},
	}}, now)

	shapeMachines(plugins, &m, "", now)
	r := m.Machines[0].Tree.Repositories[0]
	if r.Name != "cuejack" || len(r.Workspaces) != 2 || !r.Workspaces[0].MainCheckout || r.Workspaces[0].Label != "main" || !r.Workspaces[1].Child {
		t.Fatalf("remote tree: %+v", r)
	}
	for _, w := range m.Machines[1].Tree.Repositories[0].Workspaces {
		if w.MainCheckout || w.Child {
			t.Fatalf("an older daemon's view was grouped: %+v", w)
		}
	}
}

func TestMachineGapGrace(t *testing.T) {
	now := time.Date(2026, 11, 4, 15, 0, 0, 0, time.Local)
	age := int64(3)
	view := &service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{Kind: service.WorkspaceLocal, Path: "/r", Agents: []service.StatusAgent{{Handle: "a", RecordedName: task.RecordedName{Name: "A", Source: "user"}, Kind: "session", Status: "working"}}}}}}}
	for _, tc := range []struct {
		gap                       time.Duration
		reachable, reading, stale bool
		line                      string
	}{
		{0, true, false, false, "1 agent · updated 3 s ago"},
		{time.Second, true, false, false, "1 agent · updated 3 s ago"},
		{2 * time.Second, true, true, false, "1 agent · updated 3 s ago"},
		{29 * time.Second, true, true, false, "1 agent · updated 3 s ago"},
		{30 * time.Second, false, true, true, "last seen " + now.Add(-time.Minute).Format("15:04")},
	} {
		st := service.Status{Machines: []service.MachineView{{Name: "mbp", MachineID: "m_mbp", Reconnecting: true, UpdatedSecondsAgo: &age, View: view,
			ObservedAt: now.Add(-time.Minute).UTC().Format(time.RFC3339), UnreachableSince: now.Add(-tc.gap).UTC().Format(time.RFC3339)}}}
		m := shapeAt(plugins, st, now)
		shapeMachines(plugins, &m, "", now)
		got := m.Machines[0]
		if got.Reachable != tc.reachable || got.Reading != tc.reading || got.Stale != tc.stale || got.Line != tc.line || got.Tree == nil {
			t.Errorf("gap %s: %+v", tc.gap, got)
		}
	}
}

// A machine that does not answer keeps its gone sessions: not seen now is not
// gone, also in the grace of a short gap. One silent for a day stays folded.
func TestUnreachableMachineHidesNoGoneSession(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	view := &service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{
		{Kind: service.WorkspaceLocal, Path: "/r", Agents: []service.StatusAgent{
			{Handle: "old", Kind: "session", Status: "unverifiable", ProcessGone: true, DaySilent: true},
			{Handle: "new", Kind: "session", Status: "unverifiable", ProcessGone: true}}}}}}}
	for _, tc := range []struct {
		name string
		v    service.MachineView
		want string
	}{
		{"answers", service.MachineView{Reachable: true}, "new true;"},
		{"short gap", service.MachineView{Reconnecting: true, UnreachableSince: at(time.Second)}, "old true;new false;"},
		{"long gap", service.MachineView{Reconnecting: true, UnreachableSince: at(time.Hour)}, "old true;new false;"},
	} {
		tc.v.Name, tc.v.MachineID, tc.v.View, tc.v.ObservedAt = "mbp", "m_mbp", view, at(2*time.Hour)
		m := shapeAt(plugins, service.Status{Machines: []service.MachineView{tc.v}}, now)
		shapeMachines(plugins, &m, "", now)
		got := ""
		for _, a := range m.Machines[0].Tree.Repositories[0].Workspaces[0].Agents {
			got += fmt.Sprint(a.Handle, " ", a.Folded, ";")
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMachineGapGraceSubsecond(t *testing.T) {
	failed := time.Date(2026, 11, 4, 15, 0, 0, 900_000_000, time.UTC)
	age := int64(1)
	view := &service.Status{}
	for _, tc := range []struct {
		after              time.Duration
		reachable, reading bool
	}{
		{1500 * time.Millisecond, true, false},
		{1999 * time.Millisecond, true, false},
		{2 * time.Second, true, true},
		{29500 * time.Millisecond, true, true},
		{30 * time.Second, false, true},
	} {
		now := failed.Add(tc.after)
		st := service.Status{Machines: []service.MachineView{{Name: "mbp", MachineID: "m_mbp", Reconnecting: true, UpdatedSecondsAgo: &age, View: view,
			ObservedAt: failed.Add(-time.Second).Format(time.RFC3339), UnreachableSince: failed.Format(time.RFC3339Nano)}}}
		m := shapeAt(plugins, st, now)
		shapeMachines(plugins, &m, "", now)
		if got := m.Machines[0]; got.Reachable != tc.reachable || got.Reading != tc.reading {
			t.Errorf("%s after the failure: reachable %v, reading %v", tc.after, got.Reachable, got.Reading)
		}
	}
}

// The icon follows the paired Macs through the shaping path: a paired
// Mac's working executor turns the star and its need hops only while the
// actual read reaches it; within the display grace (1 s, 5 s) and past it
// the star stops and the need stays, still. A stale Mac's need still sets
// needs-you (the badge and the still image).
func TestIconFollowsPairedMacs(t *testing.T) {
	asks := func(v service.MachineView) service.MachineView {
		v.View.Approvals = []service.StatusApproval{{ID: "apr_x", TaskID: "x", Summary: "Run make", OwnerOnly: true}}
		return v
	}
	for _, gap := range []time.Duration{0, time.Second, 5 * time.Second, time.Hour} {
		m := shaped(nil, peer("mini", gap, true, "x"))
		if live := gap == 0; (m.Icon == "working") != live || (m.ExecutorsWorking > 0) != live {
			t.Fatalf("gap %v: working: icon %s executors %d", gap, m.Icon, m.ExecutorsWorking)
		}
		m = shaped(nil, asks(peer("mini", gap, true, "x")))
		if m.Icon != "needs-you" || m.NeedsFresh != (gap == 0) {
			t.Fatalf("gap %v: need: icon %s fresh %v", gap, m.Icon, m.NeedsFresh)
		}
	}
	if m := shaped(nil); m.Icon != "idle" || m.NeedsFresh || m.ExecutorsWorking != 0 {
		t.Fatalf("no paired Mac: %s %v %d", m.Icon, m.NeedsFresh, m.ExecutorsWorking)
	}
}

// The icon sums every source's needCount: the needs-you state follows the
// sum exactly and a waiting connection counts. The page's header, summing
// the same fields over its selected sources, shows the icon's count with
// all machines selected and this Mac's own with Only this Mac.
func TestIconCountsTheHeaderNeeds(t *testing.T) {
	node := webNode(t)
	asks := func(v service.MachineView) service.MachineView {
		v.View.Approvals = []service.StatusApproval{
			{ID: "apr_1", TaskID: "x", Summary: "Run make", OwnerOnly: true},
			{ID: "apr_2", TaskID: "x", Summary: "Run tests", OwnerOnly: true},
		}
		return v
	}
	waiting := []service.Connection{{Code: "ABCD-1234", Client: "test", State: service.ConnectionWaiting}}
	for _, c := range []struct {
		name      string
		peers     []service.MachineView
		conn      bool
		all, only int
		fresh     bool
	}{
		{"nothing", nil, false, 0, 0, false},
		{"a connection", nil, true, 1, 1, true},
		{"fresh peer", []service.MachineView{asks(freshPeer("mini", "x"))}, false, 2, 0, true},
		{"stale peer", []service.MachineView{asks(peer("mini", time.Hour, true, "x"))}, false, 2, 0, false},
		{"stale peer and a connection", []service.MachineView{asks(peer("mini", time.Hour, true, "x"))}, true, 3, 1, true},
	} {
		s := service.Status{Complete: true, Machines: c.peers}
		if c.conn {
			s.Connections = waiting
		}
		m := shapeAt(plugins, s, peerNow)
		shapeMachines(plugins, &m, "", peerNow)
		counted, fresh := iconNeeds(m)
		n := len(counted)
		if n != c.all || m.NeedCount != c.only || fresh != c.fresh || (m.Icon == "needs-you") != (n > 0) || m.NeedsFresh != fresh {
			t.Fatalf("%s: count %d here %d fresh %v icon %s needsFresh %v", c.name, n, m.NeedCount, fresh, m.Icon, m.NeedsFresh)
		}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "header.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		// The header over all sources equals the icon's count.
		want := fmt.Sprintf(`{"all":%d,"only":%d}`, n, m.NeedCount)
		if out, err := nodeCommand(node, "web/review-regressions.cjs", path, "headerNeeds", want).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, out)
		}
	}
}

// A question past the bounded list of open questions is still a question by
// its task's typed reason, on this Mac and in a paired Mac's tree. The read
// does not say who decides it, so its words and its row claim nobody.
func TestCardNeedPastTheRequestPage(t *testing.T) {
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	s := ownerviewtest.Home(now)
	s.Questions = nil
	for i := range 100 {
		s.Questions = append(s.Questions, service.StatusQuestion{ID: fmt.Sprintf("q_%d", i), TaskID: fmt.Sprintf("other_%d", i), Mode: "form", Summary: "Earlier"})
	}
	peer := ownerviewtest.Home(now)
	peer.Questions = s.Questions
	s.Machines = []service.MachineView{{MachineID: "m", Name: "Peer", Reachable: true, ObservedAt: now.Format(time.RFC3339Nano), View: &peer}}
	m := shapeAt(plugins, s, now)
	shapeMachines(plugins, &m, "self", now)
	for name, p := range map[string]*ownerview.Presentation{"this Mac": &m.Presentation, "a paired Mac": m.Machines[0].Tree} {
		found := false
		for _, w := range p.Repositories[0].Workspaces {
			for _, r := range w.Card.Rows {
				if r.TaskID != "s4" {
					continue
				}
				found = true
				if n := r.Need; n == nil || n.For != service.WaitUnknown || n.Kind != "question" || n.ID != "" || n.Action != "" || r.Card.State != ownerview.CardRest || !strings.HasSuffix(r.Card.Label, "asks a question") {
					t.Errorf("%s: %+v, card %+v", name, r, r.Card)
				}
			}
		}
		if !found {
			t.Errorf("%s: no row", name)
		}
	}
}
