package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	planview "github.com/cuejack/cuejack/internal/plan"
	"github.com/cuejack/cuejack/internal/task"
)

// executorHandle is the roster handle of a context's executor.
func executorHandle(t *testing.T, s *task.Store, contextID string) string {
	t.Helper()
	list, _, err := s.Agents(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == task.KindExecutor && a.NativeKey == contextID {
			return a.Handle
		}
	}
	t.Fatal("no executor for", contextID)
	return ""
}

func msg(text string, cont bool) task.Observation {
	return mustEntry(task.ObsActivity, "message: "+host.OneLine(text, 40), host.Entry{Kind: "message", Text: text, Cont: cont})
}

func toolLine(id, title, status, input, output string) task.Observation {
	return mustEntry(task.ObsActivity, "tool: "+title, host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: id, Kind: "execute", Title: title,
		Status: status, Input: input, Output: output}})
}

func mustEntry(kind, line string, e host.Entry) task.Observation {
	raw, err := host.EncodeEntry(e)
	if err != nil {
		panic(err)
	}
	return task.Observation{Kind: kind, Line: line, Entry: raw}
}

func readConv(t *testing.T, svc *Service, in ConversationRequest) Conversation {
	t.Helper()
	c, err := svc.Conversation(context.Background(), Owner, in)
	if err != nil {
		t.Fatalf("conversation %+v: %v", in, err)
	}
	return c
}

func kinds(items []ConversationItem) string {
	var b []string
	for _, it := range items {
		b = append(b, it.Kind)
	}
	return strings.Join(b, " ")
}

func TestConversationItems(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	handle := executorHandle(t, s, tk.ContextID)
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow"}})
	ask := mustEntry(task.ObsApproval, "permission requested: Write", host.Entry{Kind: "permission", Tool: &host.EntryTool{Title: "Write a.go"}})
	ask.Approval = &task.ObservedApproval{HostID: "h1", Options: options}
	longTitle := strings.Repeat("t", 300)
	ses.add(
		mustEntry(task.ObsPrompt, "prompt", host.Entry{Kind: "turn", Text: task.TurnHead(tk.ID, tk.ContextID) + "\nBrief: Fix the bug", Turn: 1}),
		mustEntry(task.ObsActivity, "thought", host.Entry{Kind: "thought", Text: strings.Repeat("h", 3<<10)}),
		mustEntry(task.ObsActivity, "thought", host.Entry{Kind: "thought", Text: strings.Repeat("h", 3<<10), Cont: true}),
		msg("Hel", false), msg("lo", true),
		toolLine("c1", longTitle, "pending", "command: ls", ""),
		msg("Next", false),
		toolLine("c1", "", "completed", "", "a.go"),
		toolLine("c2", "Edit", "failed", "", ""),
		ask,
		mustEntry(task.ObsTurnEnd, "turn ended", host.Entry{Kind: "turn_end", Stop: "end_turn"}),
		mustEntry(task.ObsIdle, "idle", host.Entry{Kind: "idle"}),
		mustEntry(task.ObsTurnEnd, "turn ended", host.Entry{Kind: "turn_end", Stop: "cancelled"}),
		task.Observation{Kind: task.ObsActivity, Line: "an old line"},
		mustEntry(task.ObsActivity, "plan updated", host.Entry{Kind: "plan", Plan: []host.PlanItem{{Content: "Look", Status: "completed"}, {Content: "Fix", Status: "in_progress"}}}),
	)
	rep := mustEntry(task.ObsReport, "report", host.Entry{Kind: "report", Report: &host.EntryReport{Outcome: "succeeded", Summary: "done"}})
	rep.AttemptID, rep.Report = ses.att, &task.ObservedReport{Outcome: "succeeded", Summary: "done"}
	ses.add(rep)
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	// The test session's own prompt line (no entry) is a note first.
	if got := kinds(c.Items); got != "note user thinking agent tool agent tool approval note note plan report" || !c.Tail || c.Before != "" || c.After == "" {
		b, _ := json.Marshal(c)
		t.Fatalf("items = %s\n%s", got, b)
	}
	it := c.Items
	if it[1].Text != "Brief: Fix the bug" || it[1].Brief != tk.Brief || it[1].TaskID != tk.ID || len(it[2].Text) != convThinkingLimit || it[2].Cut != 6<<10-convThinkingLimit || it[3].Text != "Hello" {
		t.Fatalf("text items = %+v", it[1:4])
	}
	tool := it[4].Tool
	if tool == nil || tool.Status != "completed" || tool.Error || !tool.Input || !tool.Output || len(tool.Summary) != convSummaryLimit || tool.Name != "execute" ||
		it[4].ID != it[4].ID || it[5].Text != "Next" || !it[6].Tool.Error {
		t.Fatalf("tool items = %+v %+v", it[4], tool)
	}
	if it[7].ApprovalID == "" || it[7].State != "pending" || it[7].Text != "Write a.go" {
		t.Fatalf("approval = %+v", it[7])
	}
	if it[8].Text != "Turn ended: cancelled" || it[9].Text != "an old line" || len(it[10].Plan) != 2 || it[10].Plan[1].Status != "in_progress" || it[10].Text != "" ||
		it[11].State != "succeeded" || it[11].Text != "done" || it[11].TaskID != tk.ID || it[11].AttemptID != ses.att {
		t.Fatalf("notes = %+v", it[8:])
	}
	// The test's harness has no plugin: the step is what the agent's own ACP
	// kind says, with nothing about which files.
	if s := tool.Step; s == nil || s.Kind != "run" || s.On != nil {
		t.Fatalf("step = %+v", s)
	}
	// The decision folds into its approval, which a live read sends again
	// with the decision.
	if _, err := svc.Decide(ctx, Owner, it[7].ApprovalID, DecideRequest{Option: "allow", Reason: "fine"}); err != nil {
		t.Fatal(err)
	}
	answer := mustEntry(task.ObsApprovalDecided, "permission answered: allow", host.Entry{Kind: "decision", Answer: "allow", By: "link"})
	answer.Approval = &task.ObservedApproval{HostID: "h1", Outcome: "selected", OptionID: "allow", By: "link"}
	ses.add(answer)
	live := readConv(t, svc, ConversationRequest{Handle: handle, After: c.After})
	if len(live.Items) != 1 || live.Items[0].ID != it[7].ID || live.Items[0].Decision != "allow" || live.Items[0].DecidedBy != "owner" || live.Tail {
		t.Fatalf("decision delta = %+v", live)
	}
	// Agent text keeps 16 KiB.
	ses.add(msg(strings.Repeat("a", 10<<10), false), msg(strings.Repeat("b", 10<<10), true))
	live = readConv(t, svc, ConversationRequest{Handle: handle, After: live.After})
	if len(live.Items) != 1 || len(live.Items[0].Text) != convTextLimit || live.Items[0].Cut != 20<<10-convTextLimit {
		t.Fatalf("long text = %d items, cut %v", len(live.Items), live.Items)
	}
}

// TestExecutorConversationLeavesOutWordlessThoughts: they take no place of a
// page and answer no live read; one that gets words shows under its first
// line's id.
func TestExecutorConversationLeavesOutWordlessThoughts(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	handle := executorHandle(t, s, tk.ContextID)
	thought := func(text string, cont bool) task.Observation {
		return mustEntry(task.ObsActivity, "thought", host.Entry{Kind: "thought", Text: text, Cont: cont})
	}
	ses.add(toolLine("c1", "a", "completed", "x", ""), thought("\n", false), toolLine("c2", "b", "completed", "x", ""))
	for range ConversationItems + 10 {
		ses.add(thought(" ", false))
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	if got := kinds(c.Items); got != "note tool tool" || c.Before != "" {
		t.Fatalf("items = %s, before %q", got, c.Before)
	}
	ses.add(thought("\n", false))
	live := readConv(t, svc, ConversationRequest{Handle: handle, After: c.After})
	if len(live.Items) != 0 {
		t.Fatalf("live = %+v", live.Items)
	}
	ses.add(thought("words", true))
	live = readConv(t, svc, ConversationRequest{Handle: handle, After: live.After})
	tail := readConv(t, svc, ConversationRequest{Handle: handle})
	if len(live.Items) != 1 || live.Items[0].Text != "\nwords" || live.Items[0].ID != tail.Items[len(tail.Items)-1].ID {
		t.Fatalf("live = %+v, tail %s", live.Items, kinds(tail.Items))
	}
}

// TestConversationReportsNameTheirAttempts: a late report of an earlier attempt
// of the task and the report of its next one say the same, and each names its
// own attempt.
func TestConversationReportsNameTheirAttempts(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	first := ses.att
	ses.add(task.Observation{Kind: task.ObsTurnEnd, Line: "turn ended"}, task.Observation{Kind: task.ObsIdle, Line: "idle"})
	if _, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "o", Key: "m1", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	if ses.att == first {
		t.Fatal("no second attempt")
	}
	for _, att := range []string{first, ses.att} {
		rep := mustEntry(task.ObsReport, "report", host.Entry{Kind: "report", Report: &host.EntryReport{Outcome: "succeeded", Summary: "Done.", Late: att == first}})
		rep.AttemptID, rep.Report = att, &task.ObservedReport{Outcome: "succeeded", Summary: "Done.", Late: att == first}
		ses.add(rep)
	}
	var got []string
	for _, it := range readConv(t, svc, ConversationRequest{Handle: executorHandle(t, s, tk.ContextID)}).Items {
		if it.Kind == "report" {
			got = append(got, it.AttemptID)
		}
	}
	if len(got) != 2 || got[0] != first || got[1] != ses.att {
		t.Fatalf("reports of %q, want %q and %q", got, first, ses.att)
	}
}

// TestConversationPlanIsNotCounted: the timeline keeps at most 50 steps of a
// plan and not its size; the item has the kept steps with their cuts, and no
// count.
func TestConversationPlanIsNotCounted(t *testing.T) {
	t.Parallel()
	steps := make([]planview.Item, 51)
	for i := range steps {
		steps[i] = planview.Item{Content: "x", Status: "completed", Priority: "medium"}
	}
	steps[0].Content, steps[50].Status = strings.Repeat("x", 301), "pending"
	p := planview.Bound(steps)
	data, _ := json.Marshal(map[string]any{"kind": "plan", "plan": p})
	entry, ok, err := host.TranscriptEntry(host.Record{Type: host.RecActivity, Data: data})
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	raw, _ := json.Marshal(entry)
	got := buildItems(task.ConversationAttempt{}, []task.ConversationLine{{Sequence: 1, Entry: string(raw)}})[0].item
	sent, _ := json.Marshal(got)
	if len(got.Plan) != 50 || got.Plan[0].TextCut != 1 || strings.Contains(string(sent), "total") {
		t.Fatalf("plan item = %s", sent)
	}
}

// TestConversationMessageTurnHasNoBrief: a turn of messages carries no brief,
// and its text starts with the message, not with ids.
func TestConversationMessageTurnHasNoBrief(t *testing.T) {
	t.Parallel()
	head := task.TurnHead("task_1", "ctx_1")
	lines := []task.ConversationLine{{Sequence: 1, TaskID: "task_1", Entry: string(mustEntry(task.ObsPrompt, "prompt", host.Entry{Kind: "turn", Text: head + "\nMessage from the caller: go on"}).Entry)},
		{Sequence: 2, TaskID: "task_1", Entry: string(mustEntry(task.ObsPrompt, "prompt", host.Entry{Kind: "turn", Text: "Cuejack task: task_2\nanother text"}).Entry)}}
	got := buildItems(task.ConversationAttempt{ID: "att_1", ContextID: "ctx_1", TaskID: "task_1", Count: 2}, lines)
	if len(got) != 2 || got[0].item.Text != "Message from the caller: go on" || got[0].item.Brief != "" || got[1].item.Text != "Cuejack task: task_2\nanother text" {
		t.Fatalf("items = %+v", got)
	}
}

func TestConversationPaging(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	first := delegate(t, svc, "o", "k")
	ses := started(t, s, first)
	handle := executorHandle(t, s, first.ContextID)
	// 260 lines in the first attempt: retention keeps 200.
	var obs []task.Observation
	for i := range 65 {
		id := fmt.Sprintf("call%d", i)
		// A part continues only the line right before it (the host ends a
		// message at any other update).
		obs = append(obs, toolLine(id, "run", "pending", "x", ""), msg(fmt.Sprintf("m%d ", i), false), msg(fmt.Sprintf("more%d", i), true),
			toolLine(id, "", "completed", "", "out"))
	}
	ses.add(obs...)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}, Line: "report"},
		task.Observation{Kind: task.ObsTurnEnd, Line: "turn ended"})
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "o", Brief: "more", ContextID: first.ContextID}); err != nil {
		t.Fatal(err)
	}
	ses.next()
	// Large items in the second attempt: the byte bound ends pages first.
	for i := range 30 {
		ses.add(msg(fmt.Sprintf("big%d ", i)+strings.Repeat("\x01", 8<<10-16), false))
	}
	pageOK := func(c Conversation) {
		t.Helper()
		var b bytes.Buffer
		if err := EncodeJSON(&b, c); err != nil {
			t.Fatal(err)
		}
		if len(c.Items) == 0 || len(c.Items) > ConversationItems || b.Len() > conversationPageBytes {
			t.Fatalf("page of %d items, %d bytes", len(c.Items), b.Len())
		}
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	pageOK(c)
	seen := map[string]bool{}
	var all []ConversationItem
	take := func(items []ConversationItem) {
		for _, it := range items {
			if seen[it.ID] {
				t.Fatalf("item %s repeated", it.ID)
			}
			seen[it.ID] = true
		}
		all = append(append([]ConversationItem{}, items...), all...)
	}
	take(c.Items)
	pages := 1
	for before := c.Before; before != ""; pages++ {
		p := readConv(t, svc, ConversationRequest{Handle: handle, Before: before})
		pageOK(p)
		if p.Items[len(p.Items)-1].Order >= all[0].Order {
			t.Fatalf("page %d is not older", pages)
		}
		take(p.Items)
		before = p.Before
	}
	// The whole history built at once is the same list.
	var want []ConversationItem
	attempts, err := s.ConversationAttempts(ctx, first.ContextID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(attempts) - 1; i >= 0; i-- {
		lines, err := s.AttemptLines(ctx, attempts[i].ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range buildItems(attempts[i], lines) {
			svc.executorEvents(ctx, "").line(&b.item) // as a page does: the step's kind
			want = append(want, b.item)
		}
	}
	gotJSON, _ := json.Marshal(all)
	wantJSON, _ := json.Marshal(want)
	if !bytes.Equal(gotJSON, wantJSON) || pages < 7 {
		t.Fatalf("paged %d items in %d pages, want %d", len(all), pages, len(want))
	}
	if all[0].Kind != "note" || all[0].Text != "Older history of this task is not kept." {
		t.Fatalf("first item = %+v", all[0])
	}
	// A page that ends at a full attempt's first line still has its note
	// before it.
	if p := readConv(t, svc, ConversationRequest{Handle: handle, Before: convCursor("b", all[1].Order)}); len(p.Items) != 1 || p.Items[0].ID != all[0].ID || p.Before != "" {
		t.Fatalf("the page before the first line = %+v", p.Items)
	}
	// The tail is built from lines up to the head it read: a later line is
	// the next live read's.
	if items, _, err := svc.convPage(ctx, nil, first.ContextID, 0, (all[len(all)-2].Order)/2, 0, task.ActivityDeleted{}); err != nil || items[len(items)-1].ID != all[len(all)-2].ID {
		t.Fatalf("a tail up to a head = %+v %v", items[len(items)-1], err)
	}
	// Each tool is one item with its final status; each message's parts are
	// joined.
	tools, joined := 0, 0
	for _, it := range all {
		if it.Kind == "tool" {
			tools++
			if it.Tool.Status != "completed" && it.Order > all[1].Order {
				t.Fatalf("tool %+v", it)
			}
		}
		if it.Kind == "agent" && strings.Contains(it.Text, " more") {
			joined++
		}
	}
	if tools < 45 || joined < 45 {
		t.Fatalf("tools %d, joined messages %d", tools, joined)
	}

	// Forward: live reads from the tail's cursor see each new item once and
	// an extended message as the same item, whole.
	ses.add(msg("tail", false))
	c = readConv(t, svc, ConversationRequest{Handle: handle})
	ses.add(msg(" end", true), toolLine("n1", "new", "pending", "", ""))
	live := readConv(t, svc, ConversationRequest{Handle: handle, After: c.After})
	last := c.Items[len(c.Items)-1]
	if len(live.Items) != 2 || live.Items[0].ID != last.ID || live.Items[0].Text != "tail end" || live.Items[1].Kind != "tool" ||
		live.Items[1].Order <= last.Order {
		t.Fatalf("live = %+v", live.Items)
	}
	again := readConv(t, svc, ConversationRequest{Handle: handle, After: live.After})
	if len(again.Items) != 0 || again.After != live.After {
		t.Fatalf("an idle read = %+v", again)
	}
}

func TestConversationLiveWaitAndReset(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, s := open(t)
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	handle := executorHandle(t, s, tk.ContextID)
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	landed := make(chan struct{})
	go func() {
		defer close(landed)
		time.Sleep(300 * time.Millisecond)
		ses.add(msg("late", false))
	}()
	began := time.Now()
	live := readConv(t, svc, ConversationRequest{Handle: handle, After: c.After, Wait: 10 * time.Second})
	<-landed
	if len(live.Items) != 1 || live.Items[0].Text != "late" || time.Since(began) > 5*time.Second {
		t.Fatalf("waited read = %+v after %s", live, time.Since(began))
	}
	// 70 new items: one page cannot hold them.
	for i := range 70 {
		ses.add(msg(fmt.Sprint(i), false))
	}
	reset := readConv(t, svc, ConversationRequest{Handle: handle, After: live.After})
	if !reset.Reset || !reset.Tail || len(reset.Items) != ConversationItems || reset.Items[len(reset.Items)-1].Text != "69" || reset.Before == "" {
		t.Fatalf("reset = %d items %+v", len(reset.Items), reset.Reset)
	}
	// Retention drops lines the reader never saw: a fresh tail, even when
	// the lines kept make one item.
	ses.add(msg("start", false))
	cursor := readConv(t, svc, ConversationRequest{Handle: handle}).After
	parts := make([]task.Observation, task.ActivityRetention)
	for i := range parts {
		parts[i] = msg("x", true)
	}
	ses.add(parts...)
	if again := readConv(t, svc, ConversationRequest{Handle: handle, After: cursor}); !again.Reset {
		t.Fatalf("a dropped line did not reset: %d items", len(again.Items))
	}
	for _, bad := range []ConversationRequest{
		{Handle: handle, After: "a1"}, {Handle: handle, After: "b1.0123456789abcdef"}, {Handle: handle, Before: "a5"},
		{Handle: handle, Before: "b1", After: c.After}, {Handle: handle, Wait: time.Minute},
	} {
		if _, err := svc.Conversation(context.Background(), Owner, bad); CodeOf(err) != InvalidArgument {
			t.Fatalf("%+v: %v", bad, err)
		}
	}
}

func TestConversationAccessAndDetail(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	handle := executorHandle(t, s, tk.ContextID)
	if _, err := svc.Conversation(ctx, Agent, ConversationRequest{Handle: handle}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent read: %v", err)
	}
	if _, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: "nobody"}); CodeOf(err) != NotFound {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := s.RegisterAgent(ctx, task.AgentRegistration{Harness: "stub", Surface: "cli", NativeKey: "n1", Address: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, _ := s.Agents(ctx, true)
	for _, a := range list {
		if a.Kind != task.KindSession {
			continue
		}
		c := readConv(t, svc, ConversationRequest{Handle: a.Handle})
		if c.Unavailable != ConversationUnavailable || len(c.Items) != 0 || c.After != "" {
			t.Fatalf("session = %+v", c)
		}
	}
	out := strings.Repeat("o", 6<<10)
	ses.add(toolLine("c1", "run", "pending", "command: make", out), msg("between", false),
		mustEntry(task.ObsActivity, "tool", host.Entry{Kind: "tool", Tool: &host.EntryTool{ID: "c1", Output: "é" + strings.Repeat("p", 4<<10), OutputCont: true, OutputCut: 7}}))
	c := readConv(t, svc, ConversationRequest{Handle: handle})
	var toolID, msgID string
	for _, it := range c.Items {
		if it.Kind == "tool" {
			toolID = it.ID
		}
		if it.Kind == "agent" {
			msgID = it.ID
		}
	}
	d, err := svc.ConversationItem(ctx, Owner, handle, toolID)
	full := len(out) + len("é") + 4<<10
	if err != nil || d.Input != "command: make" || len(d.Output) > convOutputLimit || !strings.HasSuffix(d.Output, "ppp") ||
		d.OutputCut != full-len(d.Output)+7 {
		t.Fatalf("detail = %d bytes, cut %d, %v", len(d.Output), d.OutputCut, err)
	}
	for _, id := range []string{msgID, "s999999", "x1", ""} {
		if _, err := svc.ConversationItem(ctx, Owner, handle, id); CodeOf(err) != NotFound {
			t.Fatalf("detail %q: %v", id, err)
		}
	}
	if _, err := svc.ConversationItem(ctx, Agent, handle, toolID); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent detail: %v", err)
	}
}

// fill adds n separate agent messages.
func (ses *session) fill(n int) {
	obs := make([]task.Observation, n)
	for i := range obs {
		obs[i] = msg(fmt.Sprint("f", i), false)
	}
	ses.add(obs...)
}

// A followed attempt whose retention drops a line after the cursor resets
// the live read: a tool whose first line was dropped would get another id,
// and a message's later parts would become another item.
func TestConversationRetentionResets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(*session) // leaves 200 kept lines, the first the item's
		next  task.Observation
	}{
		{"tool", func(ses *session) {
			ses.add(toolLine("c1", "run", "pending", "x", ""))
			ses.fill(98)
			ses.add(toolLine("c1", "", "in_progress", "", "part"))
			ses.fill(100)
		}, toolLine("c1", "", "completed", "", "partdone")},
		{"message", func(ses *session) {
			ses.add(msg("start", false))
			parts := make([]task.Observation, 199)
			for i := range parts {
				parts[i] = msg("x", true)
			}
			ses.add(parts...)
		}, msg("y", true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, s := open(t)
			tk := delegate(t, svc, "o", "k")
			ses := started(t, s, tk)
			handle := executorHandle(t, s, tk.ContextID)
			tc.setup(ses) // the prompt line is dropped: the item's line is first
			ctx := context.Background()
			at, _ := s.ConversationAttempts(ctx, tk.ContextID, 0, 1)
			lines, _ := s.AttemptLines(ctx, at[0].ID, 0)
			if at[0].Count != task.ActivityRetention || !strings.Contains(lines[0].Text, "run") && !strings.Contains(lines[0].Text, "start") {
				t.Fatalf("setup: %d lines, first %q", at[0].Count, lines[0].Text)
			}
			c := readConv(t, svc, ConversationRequest{Handle: handle})
			ses.add(tc.next)
			live := readConv(t, svc, ConversationRequest{Handle: handle, After: c.After})
			if !live.Reset || !live.Tail {
				t.Fatalf("live = reset %v, %d items", live.Reset, len(live.Items))
			}
			// Lines in an attempt below 200 drop nothing: no reset.
			svc2, s2 := open(t)
			tk2 := delegate(t, svc2, "o", "k")
			ses2 := started(t, s2, tk2)
			ses2.fill(10)
			h2 := executorHandle(t, s2, tk2.ContextID)
			c2 := readConv(t, svc2, ConversationRequest{Handle: h2})
			ses2.add(tc.next)
			if l := readConv(t, svc2, ConversationRequest{Handle: h2, After: c2.After}); l.Reset || len(l.Items) != 1 {
				t.Fatalf("a short attempt = %+v", l)
			}
		})
	}
}

// The 256 KiB bound holds for the page as sent, items, array and envelope
// together: items whose own sizes sum to exactly the bound do not all fit.
func TestConversationEncodedPageBound(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	ses := started(t, s, tk)
	handle := executorHandle(t, s, tk.ContextID)
	// cursors[i] is the live cursor before message i.
	var cursors []string
	for i := range 41 {
		cursors = append(cursors, readConv(t, svc, ConversationRequest{Handle: handle}).After)
		text := "z"
		if i < 40 {
			text = strings.Repeat("a", 8<<10)
		}
		ses.add(msg(text, false))
	}
	items := func() []ConversationItem {
		at, err := s.ConversationAttempts(ctx, tk.ContextID, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		lines, err := s.AttemptLines(ctx, at[0].ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		var out []ConversationItem
		for _, b := range buildItems(at[0], lines) {
			out = append(out, b.item)
		}
		return out
	}
	// Size the newest item so that the newest m+1 items' own sizes sum to
	// exactly the bound.
	all := items()
	last := itemSize(all[len(all)-1])
	sum, m := 0, 0
	for i := len(all) - 2; sum+itemSize(all[i])+last <= conversationPageBytes; i-- {
		sum += itemSize(all[i])
		m++
	}
	extra := conversationPageBytes - sum - last
	ses.add(msg(strings.Repeat("b", extra), true))
	all = items()
	exact := 0
	for _, it := range all[len(all)-m-1:] {
		exact += itemSize(it)
	}
	if exact != conversationPageBytes {
		t.Fatalf("setup: %d", exact)
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "0123456789abcdef"})
	var b bytes.Buffer
	if err := EncodeJSON(&b, c); err != nil {
		t.Fatal(err)
	}
	if b.Len() > conversationPageBytes || len(c.Items) != m {
		t.Fatalf("page of %d items, %d bytes as sent; %d items sum to the bound", len(c.Items), b.Len(), m+1)
	}
	// A live read whose changed items sum to the bound resets.
	l := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "0123456789abcdef", After: cursors[len(all)-m-2]})
	b.Reset()
	if err := EncodeJSON(&b, l); err != nil || !l.Reset || b.Len() > conversationPageBytes {
		t.Fatalf("live page: reset %v, %d items, %d bytes", l.Reset, len(l.Items), b.Len())
	}
	// The same holds for the page before a cursor.
	p := readConv(t, svc, ConversationRequest{Handle: handle, Before: convCursor("b", all[len(all)-1].Order+1)})
	b.Reset()
	if err := EncodeJSON(&b, p); err != nil || b.Len() > conversationPageBytes || len(p.Items) != m {
		t.Fatalf("before page of %d items, %d bytes", len(p.Items), b.Len())
	}
}
