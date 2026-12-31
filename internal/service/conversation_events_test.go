package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

// cjHosted stands for the hosted plugin of an executor's harness: a line
// whose adapter tool name is "cj.<tool>" is a bridge call. Its other
// hosted methods are not called here.
type cjHosted struct {
	harness.Hosted
	name string
}

func (p cjHosted) Name() string { return p.name }
func (cjHosted) CuejackCall(name string) (string, bool) {
	return strings.CutPrefix(name, "cj.")
}

// cardFake draws a delegation's card as its task's id, and a notice's as pad bytes.
type cardFake struct{ pad int }

func (cardFake) Delegation(t TaskDetail) any { return t.ID }
func (c cardFake) Notice(ConversationNotice, DigestItem) (any, string) {
	return strings.Repeat("c", c.pad), "Message"
}

func TestSessionCuejackEvents(t *testing.T) {
	t.Parallel()
	f := convFake{src: &convSource{}}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	for _, native := range []string{"s1", "lead"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:" + native, Waiter: "w" + native,
			Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	handles := map[string]string{}
	list, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		handles[a.Originator] = a.Handle
	}
	svc.SetCards(cardFake{})
	// The lead gives s1 a task: s1's digest carries its assigned notice.
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "conv:lead", To: handles["conv:s1"], Brief: "look", Title: "login-form"})
	if err != nil {
		t.Fatal(err)
	}
	mine, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "ws1"}, 0)
	if err != nil || mine.Digest == "" {
		t.Fatal(mine, err)
	}
	call := func(tool, input string) harness.ConversationItem {
		return harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "mcp__x__" + tool, Cuejack: tool, Summary: input,
			Status: "completed", HasInput: true, Input: input}}
	}
	f.add(
		call("delegate", `{"name":"login-form","provider":"claude","brief":"b"}`),
		call("delegate", `{"name":"login-form-review","provider":"codex","start":"workspaceIdle","brief":"b"}`),
		call("task", `{"taskId":"`+tk.ID+`"}`),
		call("accept", `{"taskIds":["`+tk.ID+`","task_x"]}`),
		call("send", `{"to":"store-helper","text":"hi"}`),
		call("notices", `{}`),
		call("hook", `{"event":"x"}`),
		harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "d", Cuejack: "delegate", Status: "completed", Input: `{"title":"login-form","to":"x"}`, Result: `{"taskId":"` + tk.ID + `"}`}},
		harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "Read", Summary: "mcp__cuejack__task", Status: "completed"}},
		harness.ConversationItem{Kind: "user", Text: "wrapped\n" + mine.Text, Digest: mine.Digest},
		harness.ConversationItem{Kind: "user", Text: "x", Digest: "dgt_" + strings.Repeat("0", 32)},
		harness.ConversationItem{Kind: "user", Text: mine.Text},
		harness.ConversationItem{Kind: "user", Text: strings.Replace(mine.Text, "look", "look again", 1)},
	)
	c := readConv(t, svc, ConversationRequest{Handle: handles["conv:s1"]})
	want := []struct{ line, step string }{{"Delegated login-form · Claude", ""}, {"Queued login-form-review · Codex", ""}, {"Read task login-form", "task 1"}, {"Cuejack: accept", "cuejack 0"},
		{"Sent to store-helper", ""}, {"Checked notices", "notices 0"}, {"Cuejack: hook", "cuejack 0"}, {"Sent task login-form to x", ""}}
	for i, w := range want {
		it, step := c.Items[i], ""
		if it.Tool.Step != nil {
			step = it.Tool.Step.Kind + " " + strconv.Itoa(len(it.Tool.Step.On))
		}
		// A housekeeping call is a step; any other is a row with what it gave.
		if it.Tool.Summary != w.line || step != w.step || (it.Event == w.line) != (w.step == "") || (it.Call != nil) != (w.step == "") || it.Tool.Name == "" || it.Tool.Status != "completed" {
			t.Fatalf("item %d = %+v %+v %q, want %+v", i, it, it.Tool, step, w)
		}
	}
	if d := c.Items[0].Call; d.Do != "delegate" || d.TaskID != "" || d.Title != "login-form" {
		t.Fatalf("a delegation without a result = %+v", d)
	}
	if m := c.Items[4].Call; m.Do != "send" || m.Name != "store-helper" || m.Text != "hi" {
		t.Fatalf("a message sent = %+v", m)
	}
	if d := c.Items[7].Call; d.TaskID != tk.ID || d.Title != "login-form" || d.Card != any(tk.ID) || d.Name == "" || d.Name == "x" {
		t.Fatalf("a delegation = %+v", d)
	}
	c.Items = append(c.Items[:7], c.Items[8:]...)
	if it := c.Items[7]; it.Event != "" || it.Tool.Summary != "mcp__cuejack__task" {
		t.Fatalf("an unmarked call = %+v %+v", it, it.Tool)
	}
	if n := c.Items[8]; n.Kind != "user" || !strings.HasPrefix(n.Event, "Task from ") || n.Text != n.Event || n.Owner || n.Notices == nil ||
		len(n.Notices.Items) != 1 || n.Notices.Items[0].TaskID != tk.ID || n.Notices.Items[0].Title != "login-form" || n.Notices.Items[0].Text != "look" {
		t.Fatalf("notice = %+v %+v", n, n.Notices)
	}
	if n := c.Items[9]; n.Event != "Cuejack delivered notices" || n.Notices != nil {
		t.Fatalf("a notice the ledger cannot give back = %+v", n)
	}
	for _, it := range c.Items[10:] {
		if it.Event != "" || it.Notices != nil || !strings.Contains(it.Text, "(digest ") {
			t.Fatalf("a copy the user typed = %+v", it)
		}
	}
	// Acknowledged, the digest is still given back.
	ids := []string{}
	for _, n := range mine.Notices {
		ids = append(ids, n.ID)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "conv:s1", IDs: ids}); err != nil {
		t.Fatal(err)
	}
	if n := readConv(t, svc, ConversationRequest{Handle: handles["conv:s1"]}).Items[9]; n.Notices == nil || n.Notices.Items[0].TaskID != tk.ID {
		t.Fatalf("acknowledged notice = %+v", n)
	}
}

// A title or kind that looks like a bridge call (a shell command so
// named) is in the lines too.
func TestExecutorCuejackEvents(t *testing.T) {
	t.Parallel()
	svc, s := openRoster(t, cjHosted{Hosted: claude.Plugin{}, name: "claude"})
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	line := func(id, name, kind, title, status string) task.Observation {
		return mustEntry(task.ObsActivity, "tool", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: id, Name: name, Kind: kind, Title: title,
			Status: status, Input: `{"outcome":"succeeded"}`}})
	}
	ses.add(
		line("c1", "cj.task_done", "other", "cj.task_done", "completed"),
		line("c2", "cj.send", "other", "", "failed"),
		line("c3", "", "execute", "cj.send", "completed"),
		line("c4", "Bash", "execute", "cj.send", "completed"),
	)
	c := readConv(t, svc, ConversationRequest{Handle: executorHandle(t, s, tk.ContextID)})
	var events []string
	var failed bool
	for _, it := range c.Items {
		if it.Kind == "tool" {
			step := ""
			if it.Tool.Step != nil {
				step = " (" + it.Tool.Step.Kind + ")"
			}
			events = append(events, it.Event+step)
			failed = failed || it.Event == "Sent a message" && it.Tool.Error
		}
	}
	if strings.Join(events, "|") != " (cuejack)|Sent a message| (run)| (run)" || !failed {
		t.Fatalf("events = %q, a failed call stays failed: %v", events, failed)
	}
}

func TestCuejackEventAgentNames(t *testing.T) {
	t.Parallel()
	f := convFake{src: &convSource{}}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	for _, native := range []string{"s1", "lead"} {
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:" + native, Waiter: "w" + native,
			Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	handles := map[string]string{}
	list, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		handles[a.Originator] = a.Handle
	}
	lead := handles["conv:lead"]
	if err := store.SetAgentName(ctx, lead, "cuejack-lead", task.NameOwner); err != nil {
		t.Fatal(err)
	}
	remote := "claude-cli-000017@mbp"
	m, _, err := store.Send(ctx, task.SendIn{Sender: handles["conv:s1"], To: remote, Recipient: remote, Key: "k1", Body: "hi",
		Remote: &task.RemoteParty{Dir: task.RemoteTo, Machine: "mbp", Handle: remote, Name: "billing-orchestrator"}})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool, input, result string) harness.ConversationItem {
		return harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "mcp__x__" + tool, Cuejack: tool,
			Status: "completed", HasInput: true, Input: input, Result: result}}
	}
	f.add(
		// The same name resolved to two machines, the older call first.
		call("send", `{"to":"worker","text":"a"}`, `{"messageId":"msg_a","to":"claude-cli-abcdef@desk","toName":"worker"}`),
		call("send", `{"to":"worker","text":"b"}`, `{"messageId":"msg_b","to":"claude-cli-abcdef@mbp","toName":"worker"}`),
		call("send", `{"to":"lead","text":"c"}`, `{"messageId":"msg_c","to":"`+lead+`","toName":"cuejack-lead"}`),
		// No name in the result: the message by id.
		call("send", `{"to":"`+remote+`","text":"d"}`, `{"messageId":"`+m.ID+`","to":"`+remote+`"}`),
		// No result: a local handle by the roster, a name or another
		// machine's handle as written.
		call("send", `{"to":"`+lead+`","text":"e"}`, ""),
		call("send", `{"to":"worker","text":"f"}`, ""),
		call("send", `{"to":"`+remote+`","text":"g"}`, "not json"),
		call("delegate", `{"to":"lead","title":"Look"}`, `{"taskId":"task_1","assignee":"`+lead+`"}`),
		call("agents", `{"agent":"`+remote+`"}`, `{"handle":"`+remote+`","name":"billing-orchestrator","machine":"mbp"}`),
		call("agents", `{"agent":"`+remote+`"}`, `{"handle":"`+remote+`","name":"`+remote+`","machine":"mbp"}`),
	)
	c := readConv(t, svc, ConversationRequest{Handle: handles["conv:s1"]})
	want := []string{"Sent to worker · desk", "Sent to worker · mbp", "Sent to cuejack-lead", "Sent to billing-orchestrator · mbp",
		"Sent to cuejack-lead", "Sent to worker", "Sent to " + remote,
		"Sent task Look to cuejack-lead", "Read agent billing-orchestrator · mbp", "Read agent " + remote}
	for i, w := range want {
		if got := c.Items[i].Tool.Summary; got != w {
			t.Errorf("item %d = %q, want %q", i, got, w)
		}
	}
}

// The lines of the tools and notices that the session tests do not reach.
func TestCuejackEventLines(t *testing.T) {
	t.Parallel()
	oneTask := "task_" + strings.Repeat("1", 32)
	name := func(id string) string { return map[string]string{"t1": "login-form", oneTask: "login-form"}[id] }
	in := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, c := range []struct {
		tool, input, want string
	}{
		{"delegate", `{"to":"helper","title":"Look"}`, "Sent task Look to helper"},
		{"delegate", `{"profile":"claude-impl","brief":"x"}`, "Delegated a task · claude-impl"},
		{"delegate", `{"name":"n","provider":"gemini"}`, "Delegated n · Gemini"},
		{"delegate", `{"name":"` + strings.Repeat("n", 80) + `"}`, "Delegated " + strings.Repeat("n", 45) + "…"},
		{"send", `{"to":"` + oneTask + `","text":"go"}`, "Messaged login-form"},
		{"send", `{"to":"helper","text":"go"}`, "Sent to helper"},
		{"send", `{"to":"` + oneTask + `","mode":"x"}`, "Changed the settings of login-form"}, // an old call of message
		{"cancel", `{"taskId":"t1"}`, "Canceled login-form"},
		{"claim", `{"taskIds":["t1"]}`, "Claimed login-form"},
		{"respond", `{"approvalId":"a","option":"o"}`, "Answered a permission request"},
		{"respond", `{"questionId":"q","escalate":true}`, "Gave a request to the owner"},
		{"agents", `{"agent":"lead"}`, "Read agent lead"},
		{"report", `{"outcome":"declined"}`, "Reported · declined"},
		{"providers", `{}`, "Listed providers"},
		{"ask", `{"question":"A or B?"}`, "Asked its originator"},
		{"task", ``, "Read a task"},
	} {
		var m map[string]any
		if c.input != "" {
			m = in(c.input)
		}
		if got := toolEvent(c.tool, m, name, label); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.tool, c.input, got, c.want)
		}
	}
	for _, c := range []struct {
		n    task.Notice
		want string
	}{
		{task.Notice{Kind: task.NoticeResult, TaskID: "t1", Outcome: "succeeded"}, "login-form reported · succeeded"},
		{task.Notice{Kind: task.NoticeIdle, TaskID: "t1"}, "login-form stopped without a report"},
		{task.Notice{Kind: task.NoticeQuestion, TaskID: "t1"}, "login-form asks a question"},
		{task.Notice{Kind: task.NoticeMessage, Message: &task.PeerMessage{From: "h", FromName: task.RecordedName{Name: "lead", Source: task.NameUser}}}, "Message from lead"},
		{task.Notice{Kind: task.NoticeMessage, Message: &task.PeerMessage{From: "schedule:sch_1", Schedule: "sch_1", ScheduleName: "later"}}, "Message from schedule later"},
		{task.Notice{Kind: task.NoticeSchedule, Detail: "Schedule 'later' missed the run."}, "Schedule 'later' missed the run."},
		{task.Notice{Kind: task.NoticeSchedule}, "Cuejack notice · schedule"},
		{task.Notice{Kind: task.NoticeDropped, TaskID: "t1"}, "Message to an agent was not delivered"},
		{task.Notice{Kind: task.NoticeUndeliverable, Message: &task.PeerMessage{From: "me", To: "h", ToName: task.RecordedName{Name: "lead", Source: task.NameUser}}}, "Message to lead was not acknowledged. It may have been read."},
		{task.Notice{Kind: task.NoticeUndeliverable, Message: &task.PeerMessage{From: "me", To: "h", ToName: task.RecordedName{Name: "lead", Source: task.NameUser}, State: task.MessageRefused}}, "Message to lead was not delivered"},
		{task.Notice{Kind: task.NoticeUndeliverable}, "Message to an agent was not acknowledged. It may have been read."},
	} {
		if got := noticeEvent(c.n, name); got != c.want {
			t.Errorf("%+v = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestHarnessNoticeItems(t *testing.T) {
	t.Parallel()
	f := convFake{src: &convSource{}}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "ws1",
		Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, err := store.Agents(ctx, false)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	full := "<task-notification>\n<summary>Agent \"x\" finished</summary>\n</task-notification>"
	f.add(
		harness.ConversationItem{Kind: "user", Text: full, Notice: "Agent \"x\"\nfinished"},
		harness.ConversationItem{Kind: "user", Text: full},
	)
	c := readConv(t, svc, ConversationRequest{Handle: list[0].Handle})
	if n := c.Items[0]; n.Kind != "notice" || n.Event != `Agent "x" finished` || n.Text != full || n.Owner || n.TaskID != "" {
		t.Fatalf("notice = %+v", n)
	}
	if u := c.Items[1]; u.Kind != "user" || u.Event != "" || u.Text != full {
		t.Fatalf("the user's text = %+v", u)
	}
}

// A digest over the bound keeps the newest notices and says how many it left
// out; one notice alone loses text and says how much.
func TestConversationNoticesAreBounded(t *testing.T) {
	t.Parallel()
	out := ConversationNotices{Omitted: 1}
	for i := range 6 {
		out.Items = append(out.Items, ConversationNotice{ID: strconv.Itoa(i), Text: strings.Repeat("\n<", 6000)})
	}
	fitNotices(&out)
	if size := itemSize(out); size > DigestViewBytes || len(out.Items) != 3 || out.Omitted != 4 || out.Items[2].ID != "5" || out.Items[2].Cut != 0 {
		t.Fatalf("%d bytes, %d notices, %d omitted", size, len(out.Items), out.Omitted)
	}
	text := strings.Repeat("\x01", convTextLimit)
	one := ConversationNotices{Items: []ConversationNotice{{Text: text}}}
	fitNotices(&one)
	if n := one.Items[0]; itemSize(one) > DigestViewBytes || n.Cut == 0 || n.Cut+len(n.Text) != len(text) {
		t.Fatalf("%d bytes, %d of text, %d cut", itemSize(one), len(n.Text), n.Cut)
	}
}

// The bounds are of what is sent: a digest whose text was near its bound, and a
// page of such digests, with a card on each notice.
func TestConversationBoundsCountTheCards(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	svc.SetCards(cardFake{pad: 400})
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:lead", Waiter: "wl", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "conv:lead", To: handle, Text: strconv.Itoa(i) + strings.Repeat("x", 950), Key: "k" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	mine, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1"}, 0)
	if err != nil || mine.Digest == "" {
		t.Fatal(mine, err)
	}
	n, ok, err := svc.sessionEvents(ctx, "conv:s1").digest(mine.Digest)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if size := itemSize(n); size > DigestViewBytes || n.Omitted == 0 || n.Omitted+len(n.Items) != len(mine.Notices) || n.Items[len(n.Items)-1].ID != mine.Notices[len(mine.Notices)-1].ID {
		t.Fatalf("%d bytes, %d shown and %d omitted of %d", size, len(n.Items), n.Omitted, len(mine.Notices))
	}
	for range 6 {
		f.add(harness.ConversationItem{Kind: "user", Text: "x", Digest: mine.Digest})
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if size := itemSize(c); size > conversationPageBytes || len(c.Items) == 0 || c.Before != "p"+strconv.Itoa(6-len(c.Items)) || c.Items[0].Notices.Items[0].Card == nil {
		t.Fatalf("%d bytes, %d items, before %q", size, len(c.Items), c.Before)
	}
}

// A housekeeping call says what its own result says of each item.
func TestCuejackStepsCountTheResult(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	for _, c := range []struct{ tool, input, result, line, step string }{
		{"accept", `{"taskIds":["a","b"]}`, `{"tasks":[{"taskId":"a","outcome":"accepted"},{"taskId":"b","error":"task not found"}]}`, "Accepted 1 of 2 tasks", "accept 1 1"},
		{"accept", `{"taskIds":["a","b"]}`, `{"tasks":[{"taskId":"a","outcome":"accepted"},{"taskId":"b","outcome":"accepted"}]}`, "Accepted 2 tasks", "accept 2 0"},
		{"accept", `{"taskIds":["b"]}`, `{"tasks":[{"taskId":"b","error":"task not found"}]}`, "Accepted 0 of 1 tasks", "cuejack 0 1"},
		{"accept", `{"taskIds":["a","b"]}`, "", "Cuejack: accept", "cuejack 0 0"},
		{"accept", `{"taskIds":["a"]}`, `{"tasks":[{"taskId":"a"}]}`, "Cuejack: accept", "cuejack 0 0"},
		{"accept", `{"taskIds":["a"]}`, `{"tasks":[{"taskId":"a","error":{"code":"x"}}]}`, "Cuejack: accept", "cuejack 0 0"},
		{"cancel", `{"taskId":"a"}`, `{"taskId":"a"}`, "Cuejack: cancel", "cuejack 0 0"},
		{"respond", `{"approvalId":"p","optionId":"o"}`, `{"approvalId":"p"}`, "Cuejack: respond", "cuejack 0 0"},
		{"claim", `{"taskIds":["a"]}`, `{"claimed":[{"taskId":"a","routeVersion":2,"moved":1}]}`, "Claimed a", "claim 1 0"},
		{"claim", `{"taskIds":["a"]}`, `{"claimed":`, "Cuejack: claim", "cuejack 0 0"},
		{"cancel", `{"taskId":"a"}`, `{"taskId":"a","state":"working","cancelRequested":true}`, "Canceled a", "cancel 1 0"},
		{"respond", `{"approvalId":"p","optionId":"o"}`, `{"approvalId":"p","taskId":"a","state":"pending","decision":"o"}`, "Answered a permission request", "respond 1 0"},
		{"respond", `{"approvalId":"p","escalate":true}`, `{"approvalId":"p","taskId":"a","state":"pending","escalated":true}`, "Gave a request to the owner", "escalate 1 0"},
		{"respond", `{"questionId":"q","content":{}}`, `{"questionId":"q","taskId":"a","state":"pending","refusal":"no"}`, "Cuejack: respond", "cuejack 0 1"},
		{"respond", `{"questionId":"q","escalate":true}`, "", "Cuejack: respond", "cuejack 0 0"},
		{"no_reply_needed", `{"note":"Sent back\nwith the fault"}`, "Noted.", "Sent back with the fault", "quiet 0 0"},
		{"no_reply_needed", `{"note":"` + strings.Repeat("改", 200) + `"}`, "Noted.", strings.Repeat("改", 200), "quiet 0 0"},
		{"no_reply_needed", `{}`, "Noted.", "", "quiet 0 0"},
		{"no_reply_needed", `{"note":"Merging"}`, "", "Cuejack: no_reply_needed", "cuejack 0 0"},
	} {
		f.add(harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "x", Cuejack: c.tool, Status: "completed", Input: c.input, Result: c.result}})
		items := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items
		got := items[len(items)-1].Tool
		if step := fmt.Sprintf("%s %d %d", got.Step.Kind, len(got.Step.On), got.Step.Failed); got.Summary != c.line || step != c.step {
			t.Errorf("%s %s = %q, %s", c.tool, c.result, got.Summary, step)
		}
	}
}

// A message has its agent's name and no way to the task, and another machine's
// task is not looked up here, even under an id that is here too. A call of the
// tool message in an old transcript shows as a send to its task.
func TestOnlyADelegationHereHasATask(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	svc.SetCards(cardFake{})
	tk, err := svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: "conv:s1", Profile: "fake", Cwd: t.TempDir(), Brief: "look", Title: "login-form"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool, input, result string) harness.ConversationItem {
		return harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "x", Cuejack: tool, Status: "completed", Input: input, Result: result}}
	}
	f.add(call("delegate", `{"title":"x"}`, `{"taskId":"`+tk.ID+`"}`), call("message", `{"taskId":"`+tk.ID+`","text":"go"}`, "{}"),
		call("delegate", `{"title":"Elsewhere"}`, `{"taskId":"`+tk.ID+`","machine":"desk"}`), call("send", `{"to":"`+tk.ID+`","text":"go"}`, "{}"))
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"}).Items
	here, message, there := c[0].Call, c[1].Call, c[2].Call
	if here.TaskID != tk.ID || here.Card == nil || here.Name == "" || here.Title != "login-form" {
		t.Errorf("here = %+v", here)
	}
	if message.TaskID != "" || message.Card != nil || message.Name != here.Name || message.Text != "go" {
		t.Errorf("a message = %+v", message)
	}
	if sent := c[3].Call; *sent != *message || sent.Do != "send" || c[3].Event != c[1].Event {
		t.Errorf("a send = %+v, an old message = %+v", sent, message)
	}
	if there.TaskID != "" || there.Card != nil || there.Name != "" || there.Title != "Elsewhere" {
		t.Errorf("another machine's = %+v", there)
	}
}

func TestSeveritiesAreCounted(t *testing.T) {
	t.Parallel()
	if got := severities([]outputs.Finding{{Severity: "P2"}, {Severity: "P1"}, {Severity: "P2"}, {Severity: "P3"}}); len(got) != 3 || got[0] != (SeverityCount{"P1", 1}) || got[1] != (SeverityCount{"P2", 2}) {
		t.Fatal(got)
	}
}
