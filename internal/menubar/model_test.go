package menubar

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func fixture() service.Status {
	return service.Status{
		Approvals:    []service.StatusApproval{{ID: "apr_agent", AgentAnswers: true, Options: []service.StatusOption{{ID: "once", Kind: "allow_once"}, {ID: "no", Kind: "reject_once"}}}, {ID: "apr_owner", Detail: "command: make race", OwnerOnly: true, AgentAnswers: true, Options: []service.StatusOption{{ID: "always", Kind: "allow_always"}}}},
		Questions:    []service.StatusQuestion{{ID: "q_form", Mode: "form"}, {ID: "q_url", Mode: "url", URL: "https://example.com"}},
		Repositories: []service.StatusRepository{{Repository: "/repo", Workspaces: []service.StatusWorkspace{{Path: "/repo/w", Agents: []service.StatusAgent{{Status: "working", Tasks: []service.StatusTask{{TaskID: "task_uncertain", State: "input-required", Reason: "owner-resolution", Unresolved: true}, {TaskID: "task_idle", State: "input-required", Reason: "no-report"}, {TaskID: "task_done", State: "completed"}, {TaskID: "task_signed", State: "completed", Accepted: true}}}}}}}},
	}
}
func TestShapeOwnerOnlyAndDisplayWords(t *testing.T) {
	s := fixture()
	m := Shape(plugins, s)
	if m.Icon != "needs-you" || m.Agents != 1 || len(m.Needs) != 3 {
		t.Fatalf("%+v", m)
	}
	if n := m.Needs[0]; n.ID != "apr_owner" || n.Detail != "command: make race" {
		t.Fatalf("approval need = %+v", n)
	}
	want := []string{"pending · uncertain", "pending · no report", "delivered", "signed"}
	for i, w := range want {
		if got := m.Status.Repositories[0].Workspaces[0].Agents[0].Tasks[i].State; got != w {
			t.Fatalf("%q != %q", got, w)
		}
	}
	if s.Repositories[0].Workspaces[0].Agents[0].Tasks[0].State != "input-required" {
		t.Fatal("mutated route shape")
	}
	s.Approvals = nil
	s.Questions = nil
	s.Repositories[0].Workspaces[0].Agents[0].Tasks = nil
	if Shape(plugins, s).Icon != "working" {
		t.Fatal("working")
	}
	s.Repositories[0].Workspaces[0].Agents[0].Status = "idle"
	if Shape(plugins, s).Icon != "idle" {
		t.Fatal("idle")
	}
}
func TestPolicyDedupCoalescingAndOpen(t *testing.T) {
	var p Policy
	s := fixture()
	if notes := p.Observe(s, true, false, nil, nil); len(notes) != 0 {
		t.Fatal("startup must be quiet", notes)
	}
	s.Approvals[1].ID = "apr_new"
	s.Questions[1].ID = "q_new"
	notes := p.Observe(s, true, false, nil, nil)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "Your call") {
		t.Fatalf("%+v", notes)
	}
	if len(p.Observe(s, true, false, nil, nil)) != 0 {
		t.Fatal("repeated")
	}
	if len(p.Observe(service.Status{}, false, false, nil, nil)) != 1 {
		t.Fatal("daemon stopping")
	}
	if len(p.Observe(service.Status{}, false, false, nil, nil)) != 0 {
		t.Fatal("repeated outage")
	}
	var open Policy
	if len(open.Observe(s, true, true, nil, nil)) != 0 || len(open.Observe(s, true, false, nil, nil)) != 0 {
		t.Fatal("seen in popover")
	}
}
func TestPolicyResultsAndWindows(t *testing.T) {
	var p Policy
	tasks := []service.Task{{ID: "task_result", Originator: "o", State: "completed", Report: &service.Report{}}, {ID: "task_fail", State: "failed"}}
	s := service.Status{}
	p.Observe(s, true, false, nil, nil)
	if n := p.Observe(s, true, false, tasks, nil); len(n) != 1 || n[0].Title != "A task failed" {
		t.Fatalf("unknown liveness: %+v", n)
	}
	if n := p.Observe(s, true, false, tasks, map[string]bool{"o": true}); len(n) != 0 {
		t.Fatal("live originator")
	}
	if n := p.Observe(s, true, false, tasks, map[string]bool{"o": false}); len(n) != 1 || n[0].Title != "A result is waiting" {
		t.Fatalf("%+v", n)
	}
	u := service.UsageView{Provider: "codex", Account: "a", Supported: true, Windows: []service.UsageWindowView{{UsageWindow: harness.UsageWindow{ID: "week", Label: "week", UsedPercent: 90, ResetsAt: "2030-01-01"}}}}
	s.Usage = []service.UsageView{u}
	if len(p.Observe(s, true, false, nil, nil)) != 1 || len(p.Observe(s, true, false, nil, nil)) != 0 {
		t.Fatal("90 dedup")
	}
	s.Usage[0].Windows[0].UsedPercent = 100
	if len(p.Observe(s, true, false, nil, nil)) != 1 {
		t.Fatal("100")
	}
	s.Usage[0].Stale = true
	s.Usage[0].Windows[0].ResetsAt = "2030-01-02"
	if len(p.Observe(s, true, false, nil, nil)) != 0 {
		t.Fatal("stale")
	}
	s.Usage[0].Stale = false
	if len(p.Observe(s, true, false, nil, nil)) != 1 {
		t.Fatal("new window coalesced")
	}
}
func TestBridgeValidation(t *testing.T) {
	for _, raw := range []string{`{"action":"quit"}`, `{"action":"approve","id":"apr_x","option":"once"}`, `{"action":"approve","id":"apr_x","option":"allow once:session"}`, `{"action":"resolve","id":"task_x","generation":0,"reason":"process stopped"}`, `{"action":"nested","value":false,"revision":2}`} {
		if _, e := DecodeAction([]byte(raw)); e != nil {
			t.Fatalf("%s: %v", raw, e)
		}
	}
	for _, raw := range []string{`{}`, `{"action":"exec"}`, `{"action":"quit","id":"task_x"}`, `{"action":"approve","id":"../../x","option":"x"}`, `{"action":"resolve","id":"task_x","reason":"x"}`, `{"action":"nested","value":true}`, `{"action":"quit"}{}`, `{"action":"quit","extra":1}`, `{"action":"open-phone"}`, `{"action":"quit","action":"quit"}`, `{"action":"resolve","id":"task_x","generation":3,"reason":"x","confirmStopped":null}`, `{"action":"workspace","path":"relative"}`} {
		if _, e := DecodeAction([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	b, _ := json.Marshal(Action{Action: "quit", Reason: strings.Repeat("x", 9000)})
	if _, e := DecodeAction(b); e == nil {
		t.Fatal("oversize")
	}
	// copy carries only bounded, non-empty text; text at the bound fits
	// the message bound with every character escaped.
	for _, text := range []string{"{\n  \"a\": 1\n}", strings.Repeat("\x01", MaxCopyText)} {
		b, _ := json.Marshal(Action{Action: "copy", Text: text})
		if _, e := DecodeAction(b); e != nil {
			t.Fatalf("copy %d bytes: %v", len(text), e)
		}
	}
	for _, raw := range []string{`{"action":"copy"}`, `{"action":"copy","text":""}`, `{"action":"copy","text":"a\u0000b"}`, `{"action":"copy","text":"x","id":"task_x"}`, `{"action":"quit","text":"x"}`} {
		if _, e := DecodeAction([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	b, _ = json.Marshal(Action{Action: "copy", Text: strings.Repeat("x", MaxCopyText+1)})
	if _, e := DecodeAction(b); e == nil {
		t.Fatal("oversize copy")
	}
	if CopyAnswer(Action{Action: "quit"}, &fakePasteboard{ok: true}) != "window.cuejackCopied&&window.cuejackCopied(false)" {
		t.Fatal("only a copy action writes")
	}
}

func TestRestartBaselinesCurrentItemsAndUsage(t *testing.T) {
	s := fixture()
	s.Usage = []service.UsageView{{Supported: true, Provider: "codex", Windows: []service.UsageWindowView{{UsageWindow: harness.UsageWindow{ID: "week", UsedPercent: 90, ResetsAt: "2030-01-01"}}}}}
	tasks := []service.Task{{ID: "existing", State: "failed"}}
	var p Policy
	if n := p.Observe(s, true, false, tasks, nil); len(n) != 0 {
		t.Fatal("startup repeated items", n)
	}
	s.Usage[0].Windows[0].UsedPercent = 100
	if n := p.Observe(s, true, false, tasks, nil); len(n) != 1 || !strings.Contains(n[0].Title, "100%") {
		t.Fatal("new crossing", n)
	}
	var restart Policy
	if n := restart.Observe(s, true, false, tasks, nil); len(n) != 0 {
		t.Fatal("restart repeated items", n)
	}
	s.Approvals[1].ID = "new_after_restart"
	if n := restart.Observe(s, true, false, tasks, nil); len(n) != 1 {
		t.Fatal("new owner decision", n)
	}
}

func TestNotificationRevokeAction(t *testing.T) {
	raw, ok := NotificationAction("paired:dev_12345678", RevokeAction)
	if !ok || string(raw) != `{"action":"device-revoke","id":"dev_12345678"}` {
		t.Fatalf("revoke = %s %v", raw, ok)
	}
	for _, bad := range [][2]string{{"paired:dev_1", "com.apple.UNNotificationDefaultActionIdentifier"}, {"failed:task_1", RevokeAction},
		{"paired:../x", RevokeAction}, {"paired:", RevokeAction}} {
		if raw, ok := NotificationAction(bad[0], bad[1]); ok {
			t.Fatalf("%v = %s", bad, raw)
		}
	}
	// A merged notification offers no action.
	var p Policy
	p.Observe(service.Status{}, true, false, nil, nil)
	notes := p.Observe(service.Status{Devices: []service.StatusDevice{{ID: "dev_a", Name: "a"}, {ID: "dev_b", Name: "b"}}}, true, false, nil, nil)
	if len(notes) != 1 || notes[0].Category != "" {
		t.Fatalf("merged = %+v", notes)
	}
}

func TestPolicyTellsPairedDeviceOnce(t *testing.T) {
	var p Policy
	s := service.Status{Devices: []service.StatusDevice{{ID: "dev_old", Name: "old", PairedAt: "2026-10-13T00:00:00Z"}}}
	if notes := p.Observe(s, true, false, nil, nil); len(notes) != 0 {
		t.Fatal("startup must be quiet", notes)
	}
	s.Devices = append([]service.StatusDevice{{ID: "dev_new", Name: "phone", PairedAt: "2026-10-13T01:00:00Z"}}, s.Devices...)
	notes := p.Observe(s, true, false, nil, nil)
	if len(notes) != 1 || notes[0].Title != "phone is paired" || notes[0].Category != PairedCategory || notes[0].ID != "paired:dev_new" {
		t.Fatalf("%+v", notes)
	}
	if len(p.Observe(s, true, false, nil, nil)) != 0 {
		t.Fatal("repeated")
	}
}

func TestNeedsAreTheSharedSelection(t *testing.T) {
	t.Parallel()
	options := []service.StatusOption{{ID: "o", Kind: "allow_once"}, {ID: "r", Kind: "reject_once"}}
	s := service.Status{
		Approvals: []service.StatusApproval{
			{ID: "apr_owner", TaskID: "t1", Summary: "push", Escalated: true, OwnerOnly: true, AgentAnswers: true, Options: options},
			{ID: "apr_agent", TaskID: "t1", Summary: "ls", AgentAnswers: true, Options: options},
		},
		Questions: []service.StatusQuestion{
			{ID: "q_url", TaskID: "t1", Mode: "url", Summary: "open", URL: "https://example.com"},
			{ID: "q_escalated", TaskID: "t1", Mode: "form", Summary: "which", Escalated: true},
			{ID: "q_form", TaskID: "t1", Mode: "form", Summary: "color"},
		},
		Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
			{Handle: "claude-impl-aaaaaa", Kind: "executor", Status: "working", Tasks: []service.StatusTask{
				{TaskID: "t_uncertain", State: "input-required", Reason: "owner-resolution", Unresolved: true, Title: "uncertain work"},
				{TaskID: "t_reported", State: "completed", Unresolved: true, Title: "reported, its end not known"},
				{TaskID: "t_noreport", State: "input-required", Reason: "no-report", Title: "no report"}}},
			{Handle: "claude-cli-bbbbbb", Kind: "session", Status: "waiting-on-user", Prompts: []harness.Prompt{{ID: "p1", Kind: harness.PermissionPrompt, Title: "Bash"}}},
		}}}}},
		Connections: []service.Connection{{Code: "K7Q-49M", Client: "ChatGPT"}},
	}
	want := map[string]bool{}
	for _, n := range attention.Needs(s) {
		want[n.Kind+":"+n.ID] = true
	}
	delete(want, "prompt:p1")
	// A need that shows and that nothing tells: its report was told.
	if !want["resolve:t_reported"] || !slices.ContainsFunc(shapeAt(plugins, s, time.Now()).Needs, func(n ownerview.Need) bool { return n.ID == "t_reported" }) {
		t.Fatalf("the reported task is no need: %v", want)
	}
	delete(want, "resolve:t_reported")
	var p Policy
	p.Observe(service.Status{}, true, false, nil, nil) // the quiet baseline
	got := map[string]bool{}
	for _, n := range p.Observe(s, true, false, nil, nil) {
		// Several fresh items come as one notification.
		for _, line := range strings.Split(n.Body, "\n") {
			got[line] = true
		}
	}
	lines := []string{"Your call · approval: push", "Your call · question: open", "Your call · question: which", "Your call · resolve: uncertain work",
		"ChatGPT wants to use Cuejack: Code K7Q-49M. Approve it in the menu bar only if you started this connection."}
	if len(got) != len(lines) || len(want) != len(lines) {
		t.Fatalf("notified %d lines, the selection has %d without the prompt, want %d: %v", len(got), len(want), len(lines), got)
	}
	for _, line := range lines {
		if !got[line] {
			t.Fatalf("not notified: %q in %v", line, got)
		}
	}
	m := Shape(plugins, s)
	var cards []string
	for _, n := range m.Needs {
		cards = append(cards, n.Kind+":"+n.ID)
	}
	if strings.Join(cards, " ") != "approval:apr_owner question:q_url question:q_escalated resolve:t_uncertain resolve:t_reported" || m.Icon != "needs-you" {
		t.Fatalf("cards %v, icon %s", cards, m.Icon)
	}
	// An escalated form question alone has a card, counts in the header and
	// sets the icon, as an approval does.
	form := service.Status{Questions: s.Questions[1:2]}
	if m := Shape(plugins, form); len(m.Needs) != 1 || m.NeedCount != 1 || m.Icon != "needs-you" {
		t.Fatalf("an escalated form question alone: needs %v, count %d, icon %s", m.Needs, m.NeedCount, m.Icon)
	}
	var q Policy
	q.Observe(service.Status{}, true, false, nil, nil)
	if got := q.Observe(form, true, false, nil, nil); len(got) != 1 || got[0].ID != "question:q_escalated" || got[0].Title != "Your call · question" {
		t.Fatalf("an escalated form question: %+v", got)
	}
	if again := q.Observe(form, true, false, nil, nil); len(again) != 0 {
		t.Fatalf("told again: %+v", again)
	}
	if m := Shape(plugins, service.Status{Connections: s.Connections}); m.Icon != "needs-you" {
		t.Fatalf("a connection alone: icon %s", m.Icon)
	}
	// A session's prompt alone is no menu bar need.
	only := service.Status{}
	only.Repositories = []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: s.Repositories[0].Workspaces[0].Agents[1:]}}}}
	if m := Shape(plugins, only); len(m.Needs) != 0 || m.Icon == "needs-you" {
		t.Fatalf("a prompt alone: needs %v, icon %s", m.Needs, m.Icon)
	}
}

// idleSessions is a pull plugin whose sessions are idle: a live
// originator.
type idleSessions struct{}

func (idleSessions) Name() string                       { return "idle" }
func (idleSessions) Kind() harness.Kind                 { return harness.Pull }
func (idleSessions) CheckAddress(json.RawMessage) error { return errors.New("no address") }
func (idleSessions) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusIdle}
	}
	return out
}

// liveApproval puts into store a pending approval of a task that an idle
// session delegated, with both one-time choices and a persistent one, and
// returns the service over store and the approval's creation time.
func liveApproval(t *testing.T, store *task.Store) (*service.Service, time.Time) {
	t.Helper()
	ctx := context.Background()
	reg, err := harness.NewRegistry(idleSessions{})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(store, host.ProfilesConfig(plugins, []host.Profile{{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}}),
		reg)
	if _, err := svc.RegisterWaiter(ctx, service.Agent, service.WaiterRequest{Originator: "idle:lead", Waiter: "wlead", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "idle:lead", Key: "k", Profile: "fake", Brief: "b",
		Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	options := json.RawMessage(`[{"optionId":"o","kind":"allow_once"},{"optionId":"r","kind":"reject_once"},{"optionId":"a","kind":"allow_always"}]`)
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	list, _, err := store.Approvals(ctx, "", 0, false)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	created, err := time.Parse(time.RFC3339Nano, list[0].CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	return svc, created
}

// statusAt is the owner status with the service clock at at.
func statusAt(t *testing.T, svc *service.Service, at time.Time) service.Status {
	t.Helper()
	svc.SetClock(func() time.Time { return at })
	st, err := svc.Status(context.Background(), service.Owner, service.StatusRequest{})
	if err != nil || len(st.Approvals) != 1 {
		t.Fatalf("%v: %+v", err, st.Approvals)
	}
	return st
}

// After a live agent's window ended, a wall clock set back keeps the
// approval's card and its notification: the window does not open again.
func TestApprovalCardStaysAfterClockBack(t *testing.T) {
	t.Parallel()
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc, created := liveApproval(t, store)
	var p Policy
	p.Observe(service.Status{}, true, false, nil, nil) // the quiet baseline
	quiet := statusAt(t, svc, created.Add(service.AgentWindow-time.Second))
	if n := p.Observe(quiet, true, false, nil, nil); len(Shape(plugins, quiet).Needs) != 0 || len(n) != 0 {
		t.Fatalf("in the window: %d cards, %d notifications", len(Shape(plugins, quiet).Needs), len(n))
	}
	expired := statusAt(t, svc, created.Add(service.AgentWindow+time.Second))
	if n := p.Observe(expired, true, false, nil, nil); len(Shape(plugins, expired).Needs) != 1 || len(n) != 1 {
		t.Fatalf("after the window: %d cards, %d notifications", len(Shape(plugins, expired).Needs), len(n))
	}
	rewound := statusAt(t, svc, created.Add(service.AgentWindow-2*time.Second))
	if m := Shape(plugins, rewound); len(m.Needs) != 1 || m.Icon != "needs-you" {
		t.Fatalf("clock set back: %d cards, icon %s", len(m.Needs), m.Icon)
	}
}

// Shown is equal for two reads that differ only in instants and ages, and tells
// every other difference.
func TestShownLeavesOutOnlyTheAges(t *testing.T) {
	read := func(change func(*Model)) string {
		m := Model{Status: service.Status{Revision: "a"}, Detail: TaskPage{RawState: "working"},
			Machines: []MachinePresentation{{Reachable: true, Line: "1 agent · updated 1 s ago"}, {Line: "connecting"}}}
		change(&m)
		return m.Shown()
	}
	was := read(func(*Model) {})
	for name, c := range map[string]struct {
		change func(*Model)
		same   bool
	}{
		"the read time":      {func(m *Model) { m.LastRead = "now" }, true},
		"a Mac's age":        {func(m *Model) { m.Machines[0].Line = "1 agent · updated 6 s ago" }, true},
		"a task page's time": {func(m *Model) { m.Detail = TaskPage{RawState: "working", ReadAt: "now"} }, true},
		"the status":         {func(m *Model) { m.Status.Revision = "b" }, false},
		"another run":        {func(m *Model) { m.Status.Run = "r2" }, false},
		"a Mac's agents":     {func(m *Model) { m.Machines[0].Agents = 2 }, false},
		"a Mac away":         {func(m *Model) { m.Machines[1].Line = "last seen 10:00" }, false},
		"the task page":      {func(m *Model) { m.Detail = TaskPage{RawState: "completed"} }, false},
		"a grant":            {func(m *Model) { m.Grants = []GrantPresentation{{ID: "g1"}} }, false},
		"a part not read":    {func(m *Model) { m.Unread = []string{PartGrants} }, false},
	} {
		if got := read(c.change) == was; got != c.same {
			t.Errorf("%s: the same %v, want %v", name, got, c.same)
		}
	}
}
