package push

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// Handles of the fixture's agents.
const (
	hOrchestrator = "claude-cli-000474"
	hExecutor     = "claude-impl-000048"
	hPreview      = "codex-cli-000036"
	hUnnamed      = "claude-cli-000156"
	hGeneral1     = "claude-cli-000013"
	hGeneral2     = "claude-cli-000173"
	hStopped      = "claude-cli-000361"
	hBrief        = "claude-impl-000063"
	hBriefAuto    = "claude-impl-000031"
)

// private marks every text of the fixture that a payload must not carry:
// each has this word in it.
const private = "PRIVATE"

var fixtureAt = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

func stamp(d time.Duration) string { return task.Stamp(fixtureAt.Add(d)) }

func named(name, source string) task.RecordedName {
	return task.RecordedName{Name: name, Source: source}
}

// fixture is a status with every push row and every row that is not one.
// Items began to wait a minute before fixtureAt.
func fixture() service.Status {
	since := stamp(-time.Minute)
	agents := []service.StatusAgent{
		{Handle: hOrchestrator, RecordedName: named("cuejack-orchestrator", task.NameUser), Kind: task.KindSession, Status: task.StatusWaitingOnUser,
			Cwd: "/Users/owner/" + private, Step: private + " step", Why: private,
			Prompts: []harness.Prompt{
				{ID: "p1", Kind: harness.PermissionPrompt, Title: "Bash: " + private, Detail: private + " rm -rf", Created: fixtureAt.Add(-time.Minute),
					Options: []harness.PromptOption{{ID: "o1", Label: private + " allow", Kind: harness.OptionAllowOnce}}},
				{ID: "p2", Kind: harness.QuestionPrompt, Title: private + " which?", Created: fixtureAt.Add(-time.Minute)},
			}},
		{Handle: hExecutor, RecordedName: named("Login page: fix the form errors by field", task.NameTask), TaskTitled: true, Kind: task.KindExecutor, Status: task.StatusWorking,
			Tasks: []service.StatusTask{
				{TaskID: "task_uncertain", State: task.InputRequired, Reason: task.ReasonOwnerResolution, Unresolved: true, Title: "Login page", UpdatedAt: since,
					Activity: &service.StatusLine{Text: private + " activity"}, Now: &service.StatusLine{Text: private + " now"}},
				{TaskID: "task_noreport", State: task.InputRequired, Reason: "no-report", Title: private + " no report", UpdatedAt: since},
				{TaskID: "task_failed", State: "failed", Title: private + " failed", UpdatedAt: since},
				{TaskID: "task_done", State: "completed", Title: private + " done", UpdatedAt: since},
			}},
		{Handle: hPreview, RecordedName: named(private+" first prompt of the thread", task.NamePreview), Kind: task.KindSession, Status: task.StatusIdle},
		// Executors whose task has no title: the name is the brief's first
		// line. One has a harness title, which is the next name.
		{Handle: hBrief, RecordedName: named(private+" /Users/owner/secret: fix the login with password hunter2", task.NameTask), Kind: task.KindExecutor, Status: task.StatusWorking,
			Tasks: []service.StatusTask{{TaskID: "task_brief", State: task.InputRequired, Reason: task.ReasonOwnerResolution, Unresolved: true, Title: private + " brief line", UpdatedAt: since}}},
		{Handle: hBriefAuto, RecordedName: named(private+" another brief line", task.NameTask), AutoName: "Login fix", Kind: task.KindExecutor, Status: task.StatusWorking},
		{Handle: hUnnamed, Kind: task.KindSession, Status: task.StatusIdle},
		{Handle: hGeneral1, RecordedName: named("General", task.NameUser), Kind: task.KindSession, Status: task.StatusIdle},
		{Handle: hGeneral2, RecordedName: named("General", task.NameUser), Kind: task.KindSession, Status: task.StatusWorking},
		{Handle: hStopped, RecordedName: named("cuejack-orchestrator", task.NameUser), Kind: task.KindSession, Status: task.StatusStopped},
	}
	return service.Status{
		Revision:     "r1",
		Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: agents}}}},
		Approvals: []service.StatusApproval{
			// Escalated: the owner's, also with a live originator.
			{ID: "apr_owner", TaskID: "task_a", Agent: hExecutor, Tool: private, Summary: private + " git push", Detail: private + " detail", Escalated: true, OwnerOnly: true, AgentAnswers: true, CreatedAt: since,
				Options: []service.StatusOption{{ID: "o", Name: private, Kind: harness.OptionAllowOnce}}},
			// No one-time allow: no agent can allow it.
			{ID: "apr_always", TaskID: "task_a", Agent: hExecutor, Summary: private, OwnerOnly: true, AgentAnswers: true, CreatedAt: since,
				Options: []service.StatusOption{{ID: "o", Kind: harness.OptionAllowAlways}, {ID: "r", Kind: harness.OptionRejectOnce}}},
			// Both one-time choices and a live originator: the agent's, also
			// with a persistent choice beside them.
			{ID: "apr_agent", TaskID: "task_a", Agent: hExecutor, Summary: private, AgentAnswers: true, CreatedAt: since,
				Options: []service.StatusOption{{ID: "o", Kind: harness.OptionAllowOnce}, {ID: "r", Kind: harness.OptionRejectOnce}}},
			{ID: "apr_agent_always", TaskID: "task_a", Agent: hExecutor, Summary: private, AgentAnswers: true, CreatedAt: since,
				Options: []service.StatusOption{{ID: "a", Kind: harness.OptionAllowAlways}, {ID: "o", Kind: harness.OptionAllowOnce}, {ID: "r", Kind: harness.OptionRejectOnce}}},
		},
		Questions: []service.StatusQuestion{
			{ID: "ques_url", TaskID: "task_a", Agent: hExecutor, Mode: "url", Summary: private + " open", URL: "https://example.com/" + private, CreatedAt: since},
			{ID: "ques_escalated", TaskID: "task_a", Agent: hExecutor, Mode: "form", Summary: private, Escalated: true, CreatedAt: since},
			{ID: "ques_form", TaskID: "task_a", Agent: hExecutor, Mode: "form", Summary: private, CreatedAt: since},
		},
		Connections: []service.Connection{{Code: "K7Q-49M", Client: "ChatGPT", ClientHost: private + ".example.com", State: "waiting", CreatedAt: since}},
	}
}

var testMachine = Machine{ID: "3f2a6c1e-0000-4000-8000-000000000001", Name: "mac-mini"}

// decoded is a payload as the phone reads it.
type decoded struct {
	APS struct {
		Alert    struct{ Title, Body string }
		Sound    string
		ThreadID string `json:"thread-id"`
		Level    string `json:"interruption-level"`
		Badge    *int
	}
	CJ struct {
		V       int
		Machine string
		Kind    string
		ID      string
		Handle  string
		Open    string
	}
}

func decode(t testing.TB, raw []byte) decoded {
	t.Helper()
	var d decoded
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return d
}

// The selection is the P rows and nothing else.
func TestNeedsSelection(t *testing.T) {
	t.Parallel()
	st := fixture()
	// The agent's request with a persistent choice, its originator not
	// live: the owner's.
	lost := st.Approvals[3]
	lost.ID, lost.AgentAnswers = "apr_lost", false
	st.Approvals = append(st.Approvals, lost)
	var got []string
	for _, n := range attention.Needs(st) {
		got = append(got, itemKey(n))
	}
	want := "approval:apr_owner approval:apr_always approval:apr_lost question:ques_url question:ques_escalated resolve:task_uncertain resolve:task_brief " +
		"prompt:" + hOrchestrator + ":" + digest("p1") + " prompt:" + hOrchestrator + ":" + digest("p2") + " connection:K7Q-49M"
	if strings.Join(got, " ") != want {
		t.Fatalf("needs:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestPayloadText(t *testing.T) {
	t.Parallel()
	st := fixture()
	names := agentNames(st)
	executor := task.Nickname(hExecutor) + " · Login page: fix the form errors by field"
	want := map[string][3]string{ // item: title, body, level
		"approval:apr_owner":      {executor, "Approval waits · mac-mini", "time-sensitive"},
		"approval:apr_always":     {executor, "Approval waits · mac-mini", "time-sensitive"},
		"question:ques_url":       {executor, "Question waits · mac-mini", "time-sensitive"},
		"question:ques_escalated": {executor, "Question waits · mac-mini", "time-sensitive"},
		"resolve:task_uncertain":  {executor, "Task uncertain · mac-mini", "time-sensitive"},
		// The brief-named executor shows its nickname alone.
		"resolve:task_brief":                           {task.Nickname(hBrief), "Task uncertain · mac-mini", "time-sensitive"},
		"prompt:" + hOrchestrator + ":" + digest("p1"): {"cuejack-orchestrator", "Permission waits · mac-mini", "time-sensitive"},
		"prompt:" + hOrchestrator + ":" + digest("p2"): {"cuejack-orchestrator", "Question waits · mac-mini", "time-sensitive"},
		"connection:K7Q-49M":                           {"ChatGPT", "Wants to connect · mac-mini", "time-sensitive"},
		"reply:inp_1":                                  {"General · 000013", "Replied · mac-mini", "active"},
		"summary:2026-11-12T09":                        {"Cuejack", "3 more wait · mac-mini", "active"},
	}
	alerts := []Alert{replyAlert(task.OwnerInput{ID: "inp_1", To: hGeneral1, Text: private + " my message"}, names), summaryAlert(fixtureAt.Add(20*time.Minute), 3)}
	for _, n := range attention.Needs(st) {
		alerts = append(alerts, needAlert(n, names))
	}
	if len(alerts) != len(want) {
		t.Fatalf("%d alerts, want %d", len(alerts), len(want))
	}
	for _, a := range alerts {
		req, err := a.Encode(testMachine, deviceToken(1), task.PushProduction, fixtureAt)
		if err != nil {
			t.Fatal(a.Item, err)
		}
		d, w := decode(t, req.Payload), want[a.Item]
		if d.APS.Alert.Title != w[0] || d.APS.Alert.Body != w[1] || d.APS.Level != w[2] {
			t.Fatalf("%s: title %q body %q level %q, want %q", a.Item, d.APS.Alert.Title, d.APS.Alert.Body, d.APS.Level, w)
		}
		if strings.Contains(string(req.Payload), private) {
			t.Fatalf("%s: the payload carries item text: %s", a.Item, req.Payload)
		}
		if strings.Contains(string(req.Payload), "badge") || d.APS.Sound != "default" || d.CJ.V != 1 || d.CJ.Machine != testMachine.ID {
			t.Fatalf("%s: payload %s", a.Item, req.Payload)
		}
		// The handle is only where iOS does not show it.
		for _, shown := range []string{d.APS.Alert.Title, d.APS.Alert.Body} {
			for _, h := range []string{hOrchestrator, hExecutor, hPreview, hUnnamed, hGeneral1, hGeneral2, hBrief, hBriefAuto} {
				if strings.Contains(shown, h) {
					t.Fatalf("%s: a handle is shown: %q", a.Item, shown)
				}
			}
		}
		if a.Handle != "" && (d.CJ.Handle != a.Handle || d.APS.ThreadID != "m:"+testMachine.ID+"/a:"+a.Handle) {
			t.Fatalf("%s: routing handle %q thread %q", a.Item, d.CJ.Handle, d.APS.ThreadID)
		}
		// A prompt's id comes from outside the daemon: only its digest goes.
		if strings.Contains(string(req.Payload), `"p1"`) || strings.Contains(string(req.Payload), `"p2"`) || (a.Kind == attention.Prompt && len(d.CJ.ID) != 32) {
			t.Fatalf("%s: a prompt id left as it is: %s", a.Item, req.Payload)
		}
		if d.CJ.Kind != a.Kind || d.CJ.ID != a.ID || req.CollapseID != a.Item || len(req.CollapseID) > 64 {
			t.Fatalf("%s: cj %+v collapse %q", a.Item, d.CJ, req.CollapseID)
		}
		if req.Type != TypeAlert || req.Priority != 10 || !req.Expiration.Equal(fixtureAt.Add(24*time.Hour)) {
			t.Fatalf("%s: request %+v", a.Item, req)
		}
	}
}

func TestPushTitles(t *testing.T) {
	t.Parallel()
	names := agentNames(fixture())
	for handle, want := range map[string]string{
		hOrchestrator:       "cuejack-orchestrator", // the stopped session with the same name does not share it
		hExecutor:           task.Nickname(hExecutor) + " · Login page: fix the form errors by field",
		hPreview:            task.Nickname(hPreview), // a preview name is prompt text
		hUnnamed:            task.Nickname(hUnnamed),
		hBrief:              task.Nickname(hBrief), // a name from the brief does not go
		hBriefAuto:          "Login fix",           // the next name in the order
		hGeneral1:           "General · 000013",
		hGeneral2:           "General · 000173",
		"claude-cli-000000": task.Nickname("claude-cli-000000"), // no row in the snapshot
		"":                  "Cuejack",
	} {
		if got := names.title(handle); got != want {
			t.Fatalf("%s: title %q, want %q", handle, got, want)
		}
	}
	// A title is one line of at most 128 characters, and the payload
	// stays under Apple's bound with the longest names.
	long := fixture()
	long.Repositories[0].Workspaces[0].Agents[0].RecordedName = named(strings.Repeat("长", 300)+"\nsecond line‮", task.NameOwner)
	title := agentNames(long).title(hOrchestrator)
	if n := len([]rune(title)); n != 128 || strings.ContainsAny(title, "\n‮") {
		t.Fatalf("a long title has %d characters: %q", n, title)
	}
	a := Alert{Item: "prompt:" + strings.Repeat("h", 200) + ":p", Kind: "prompt", ID: strings.Repeat("i", 256), Handle: strings.Repeat("h", 256), Title: title, State: "Permission waits", Urgent: true}
	req, err := a.Encode(Machine{ID: testMachine.ID, Name: strings.Repeat("机", 100)}, deviceToken(1), task.PushProduction, fixtureAt)
	if err != nil || len(req.Payload) > MaxPayload || len(req.CollapseID) > 64 || !strings.HasPrefix(req.CollapseID, "h:") {
		t.Fatalf("the longest alert: %d bytes, collapse %q, %v", len(req.Payload), req.CollapseID, err)
	}
	// A client name is shown as one line.
	c := service.Connection{Code: "K7Q-49M", Client: "Chat\nGPT\x00"}
	if a := needAlert(attention.Need{Kind: attention.Connection, ID: c.Code, Connection: &c}, names); a.Title != "Chat GPT" {
		t.Fatalf("client title %q", a.Title)
	}
}
