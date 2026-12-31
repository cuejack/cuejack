package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// convFake is a pull plugin with a conversation source: its items live in
// memory, oldest first; cursors are item indexes. It counts every read.
type convFake struct{ src *convSource }

type convSource struct {
	mu      sync.Mutex
	items   []harness.ConversationItem
	waiting bool
	queue   *harness.InputQueue
	reset   bool
	detail  harness.ConversationTool
	limits  []int
	reads   atomic.Int64
}

func (convFake) Name() string       { return "conv" }
func (convFake) Kind() harness.Kind { return harness.Pull }
func (convFake) CheckAddress(raw json.RawMessage) error {
	if !bytes.Contains(raw, []byte(`"path"`)) {
		return errors.New("an address names a path")
	}
	return nil
}

func (f convFake) page(t harness.Target, from, to int) harness.ConversationPage {
	s := f.src
	p := harness.ConversationPage{Items: append([]harness.ConversationItem{}, s.items[from:to]...), WaitingOnUser: s.waiting,
		After: strconv.Itoa(len(s.items)), Poll: 20 * time.Millisecond, Queue: s.queue}
	if from > 0 {
		p.Before = strconv.Itoa(from)
	}
	var r struct {
		TurnID  string `json:"turnId"`
		Running bool   `json:"running"`
	}
	if json.Unmarshal(t.Report, &r) == nil && r.TurnID != "" {
		p.Turn = &harness.Turn{ID: r.TurnID, Running: r.Running}
	}
	return p
}

func (f convFake) Tail(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s := f.src
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = append(s.limits, q.Limit)
	if !bytes.Contains(t.Address, []byte(`"path"`)) {
		return harness.ConversationPage{Unavailable: "no path"}, nil
	}
	return f.page(t, max(len(s.items)-q.Limit, 0), len(s.items)), nil
}

func (f convFake) Before(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s := f.src
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	end, err := strconv.Atoi(q.Cursor)
	if err != nil {
		return harness.ConversationPage{}, err
	}
	return f.page(t, max(end-q.Limit, 0), end), nil
}

func (f convFake) After(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s := f.src
	s.reads.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	from, err := strconv.Atoi(q.Cursor)
	if err != nil {
		return harness.ConversationPage{}, err
	}
	if s.reset {
		p := f.page(t, max(len(s.items)-q.Limit, 0), len(s.items))
		p.Reset = true
		return p, nil
	}
	p := f.page(t, from, len(s.items))
	p.Before = ""
	return p, nil
}

func (f convFake) Item(_ context.Context, _ harness.Target, _ harness.ConversationQuery, id string) (harness.ConversationTool, bool, error) {
	f.src.reads.Add(1)
	return f.src.detail, id == "tool", nil
}

func (f convFake) add(items ...harness.ConversationItem) {
	f.src.mu.Lock()
	defer f.src.mu.Unlock()
	for _, it := range items {
		it.Order = int64(len(f.src.items))
		if it.ID == "" {
			it.ID = "i" + strconv.Itoa(len(f.src.items))
		}
		f.src.items = append(f.src.items, it)
	}
}

func convSession(t *testing.T) (*Service, convFake, string) {
	t.Helper()
	f := convFake{src: &convSource{}}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.Originator == "conv:s1" {
			return svc, f, a.Handle
		}
	}
	t.Fatal("no agent for conv:s1")
	return nil, f, ""
}

func TestSessionConversationFromItsSource(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	ctx := context.Background()
	f.add(harness.ConversationItem{Kind: "user", Text: "hello", Input: &harness.OwnerInputMark{ID: "in_1", Device: `phone "1"`}},
		harness.ConversationItem{Kind: "user", Text: "from the Mac", Input: &harness.OwnerInputMark{}},
		harness.ConversationItem{Kind: "user", Text: "typed"},
		harness.ConversationItem{Kind: "agent", Text: strings.Repeat("a", 20<<10), Cut: 5},
		harness.ConversationItem{ID: "tool", Kind: "tool", Text: "ignored", Tool: &harness.ConversationTool{Name: "Bash", Summary: strings.Repeat("s", 300),
			Status: "completed", HasInput: true, HasOutput: true}})
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if !c.Tail || c.Unavailable != "" || len(c.Items) != 5 || c.Before != "" || c.Kind != "session" {
		t.Fatalf("tail = %+v", c)
	}
	in := c.Items[0]
	if !in.Owner || in.Device != `phone "1"` || in.InputID != "in_1" || in.Text != "hello" {
		t.Fatalf("owner input = %+v", in)
	}
	if mac := c.Items[1]; !mac.Owner || mac.Device != "" || mac.Text != "from the Mac" {
		t.Fatalf("local owner input = %+v", mac)
	}
	if typed := c.Items[2]; typed.Owner || typed.InputID != "" {
		t.Fatalf("typed = %+v", typed)
	}
	if a := c.Items[3]; len(a.Text) != 16<<10 || a.Cut != 4<<10+5 {
		t.Fatalf("agent text %d cut %d", len(a.Text), a.Cut)
	}
	if tool := c.Items[4]; tool.Text != "" || tool.Tool == nil || len(tool.Tool.Summary) > 160 || !tool.Tool.Input || !tool.Tool.Output {
		t.Fatalf("tool = %+v", tool.Tool)
	}
	if c.Turn != nil || c.WaitingOnUser {
		t.Fatalf("turn before any report: %+v", c.Turn)
	}
	// The turn comes from the current waiter's report.
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1,
		Activity: json.RawMessage(`{"turnId":"turn-1","running":true}`)}); err != nil {
		t.Fatal(err)
	}
	f.src.mu.Lock()
	f.src.waiting = true
	f.src.mu.Unlock()
	c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if c.Turn == nil || c.Turn.ID != "turn-1" || !c.Turn.Running || !c.WaitingOnUser || c.Queue != nil {
		t.Fatalf("turn = %+v waiting %v", c.Turn, c.WaitingOnUser)
	}
	// A session out of Cuejack's reach carries its plugin's queue words,
	// and they are part of the live cursor's state.
	before := c.After
	f.src.mu.Lock()
	f.src.queue = &harness.InputQueue{Note: "Runs in its own process.", Pending: "Queued", Detail: "Waits for idle."}
	f.src.mu.Unlock()
	c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if c.Queue == nil || *c.Queue != *f.src.queue || c.After == before {
		t.Fatalf("queue = %+v, cursor %q then %q", c.Queue, before, c.After)
	}
	if b, _ := json.Marshal(c); !strings.Contains(string(b), `"queue":{"note":"Runs in its own process.","pending":"Queued","detail":"Waits for idle."}`) {
		t.Fatalf("encoded: %s", b)
	}
	f.src.mu.Lock()
	f.src.queue = nil
	f.src.mu.Unlock()
	// Detail is the plugin's, bounded.
	f.src.detail = harness.ConversationTool{Input: strings.Repeat("i", 5000), Output: strings.Repeat("o", 9000)}
	d, err := svc.ConversationItem(ctx, Owner, handle, "tool")
	if err != nil || len(d.Input) != 4<<10 || d.InputCut != 5000-4<<10 || len(d.Output) != 8<<10 || d.OutputCut != 9000-8<<10 {
		t.Fatalf("detail = %d %d %d %d %v", len(d.Input), d.InputCut, len(d.Output), d.OutputCut, err)
	}
	if _, err := svc.ConversationItem(ctx, Owner, handle, "i0"); CodeOf(err) != NotFound {
		t.Fatalf("no detail: %v", err)
	}
	// An address the plugin refuses is left out; the waiter registers.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s2", Waiter: "w", Address: json.RawMessage(`{"x":1}`)}); err != nil {
		t.Fatalf("bad address: %v", err)
	}
	list, _, _ := svc.store.Agents(ctx, false)
	for _, a := range list {
		if a.Originator == "conv:s2" && string(a.Address) != "{}" {
			t.Fatalf("a refused address was recorded: %s", a.Address)
		}
	}
}

func TestSessionConversationPagesAndBounds(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	for i := range 150 {
		f.add(harness.ConversationItem{Kind: "agent", Text: "m" + strconv.Itoa(i)})
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if len(c.Items) != 60 || c.Items[0].Text != "m90" || c.Before == "" {
		t.Fatalf("tail %d %q", len(c.Items), c.Before)
	}
	all := c.Items
	for c.Before != "" {
		c = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", Before: c.Before})
		all = append(c.Items, all...)
	}
	if len(all) != 150 || all[0].Text != "m0" {
		t.Fatalf("all = %d", len(all))
	}
	// Big items: the page is read again with as many as fit.
	svc2, f2, handle2 := convSession(t)
	for i := range 60 {
		f2.add(harness.ConversationItem{Kind: "agent", Text: strconv.Itoa(i) + strings.Repeat("x", 16<<10)})
	}
	c = readConv(t, svc2, ConversationRequest{Handle: handle2, Epoch: "e"})
	var b bytes.Buffer
	_ = EncodeJSON(&b, c)
	f2.src.mu.Lock()
	limits := f2.src.limits
	f2.src.mu.Unlock()
	if b.Len() > conversationPageBytes || len(c.Items) < 10 || c.Before != "p"+strconv.Itoa(60-len(c.Items)) || len(limits) != 2 || limits[1] != len(c.Items) {
		t.Fatalf("bounded page: %d bytes, %d items, before %q, limits %v", b.Len(), len(c.Items), c.Before, limits)
	}
	_ = f
}

// TestSessionConversationLeavesOutWordlessThoughts: a page of nothing but
// thoughts without words is empty and still has its older cursor, every
// cursor stays exact, and the live tail and the older pages give the others
// the same ids and order.
func TestSessionConversationLeavesOutWordlessThoughts(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	read := func(in ConversationRequest) Conversation {
		in.Handle, in.Epoch = handle, "e"
		return readConv(t, svc, in)
	}
	thought := func(text string) harness.ConversationItem {
		return harness.ConversationItem{Kind: "thinking", Text: text}
	}
	tool := harness.ConversationItem{Kind: "tool", Tool: &harness.ConversationTool{Name: "Bash"}}
	f.add(harness.ConversationItem{Kind: "user", Text: "go"}, thought(""), tool, thought(" \n\t"), tool, thought("words"),
		harness.ConversationItem{Kind: "thinking", Cut: 9}, harness.ConversationItem{Kind: "agent"})
	want := []string{"i0", "i2", "i4", "i5", "i6", "i7"}
	first := read(ConversationRequest{})
	if got := itemIDs(first.Items); !slices.Equal(got, want) || first.Items[3].Text != "words" {
		t.Fatalf("tail = %v, want %v", got, want)
	}
	// A turn in which only such thoughts came: the turn shows, no item, and a
	// thought alone does not end the wait.
	if _, err := svc.Observe(context.Background(), Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"turnId":"t1","running":true}`)}); err != nil {
		t.Fatal(err)
	}
	for range 130 {
		f.add(thought(""))
	}
	live := read(ConversationRequest{After: first.After})
	if len(live.Items) != 0 || live.Turn == nil || !live.Turn.Running {
		t.Fatalf("live = %v %+v", itemIDs(live.Items), live.Turn)
	}
	type answer struct {
		c   Conversation
		err error
	}
	done := make(chan answer, 1)
	go func() {
		c, err := svc.Conversation(context.Background(), Owner, ConversationRequest{Handle: handle, Epoch: "e", After: live.After, Wait: MaxConversationWait})
		done <- answer{c, err}
	}()
	f.add(thought(""))
	// The first source read from here sees the thought; a second one says
	// that the first gave no answer.
	for n := f.src.reads.Load(); f.src.reads.Load() < n+2; {
		select {
		case a := <-done:
			t.Fatalf("the thought ended the live read: %v %v", itemIDs(a.c.Items), a.err)
		case <-time.After(time.Millisecond):
		}
	}
	f.add(tool)
	a := <-done
	if live = a.c; a.err != nil || !slices.Equal(itemIDs(live.Items), []string{"i139"}) {
		t.Fatalf("live = %v %v", itemIDs(live.Items), a.err)
	}
	// A fresh read: the same items by id and order, over pages with none.
	c := read(ConversationRequest{})
	all, empty := c.Items, 0
	for c.Before != "" {
		c = read(ConversationRequest{Before: c.Before})
		if len(c.Items) == 0 {
			empty++
		}
		all = append(c.Items, all...)
	}
	held := append(first.Items, live.Items...)
	got, _ := json.Marshal(all)
	if h, _ := json.Marshal(held); !bytes.Equal(got, h) || empty != 1 {
		t.Fatalf("%d empty pages, paged %s\nheld %s", empty, got, h)
	}
}

func itemIDs(items []ConversationItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestSessionConversationLive(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	svc, f, handle := convSession(t)
	f.add(harness.ConversationItem{Kind: "user", Text: "one"})
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	// Nothing new: the wait ends empty, with a cursor.
	live := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: c.After, Wait: 100 * time.Millisecond})
	if len(live.Items) != 0 || live.After == "" || live.Tail {
		t.Fatalf("empty live = %+v", live)
	}
	go func() {
		time.Sleep(80 * time.Millisecond)
		f.add(harness.ConversationItem{Kind: "agent", Text: "two"})
	}()
	start := time.Now()
	live = readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: live.After, Wait: 5 * time.Second})
	if len(live.Items) != 1 || live.Items[0].Text != "two" || time.Since(start) > 3*time.Second {
		t.Fatalf("live = %+v", live.Items)
	}
	// A turn that starts answers at once.
	go func() {
		time.Sleep(80 * time.Millisecond)
		svc.Observe(context.Background(), Agent, ObserveRequest{Originator: "conv:s1", Waiter: "w1", Seq: 1, Activity: json.RawMessage(`{"turnId":"t2","running":true}`)})
	}()
	turn := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: live.After, Wait: 5 * time.Second})
	if len(turn.Items) != 0 || turn.Turn == nil || turn.Turn.ID != "t2" {
		t.Fatalf("turn change = %+v", turn)
	}
	// A reset gives a fresh tail.
	f.src.mu.Lock()
	f.src.reset = true
	f.src.mu.Unlock()
	reset := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e", After: turn.After, Wait: time.Second})
	if !reset.Tail || !reset.Reset || len(reset.Items) != 2 {
		t.Fatalf("reset = %+v", reset)
	}
	if _, err := svc.Conversation(context.Background(), Owner, ConversationRequest{Handle: handle, After: "a1." + strings.Repeat("0", 16) + ".0"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("an executor cursor: %v", err)
	}
}

func TestSessionConversationReadsOnlyWhileOpen(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	f.add(harness.ConversationItem{Kind: "user", Text: "one"})
	if _, err := svc.Status(context.Background(), Owner, StatusRequest{}); err != nil {
		t.Fatal(err)
	}
	if n := f.src.reads.Load(); n != 0 {
		t.Fatalf("the status read the conversation %d times", n)
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: handle, Epoch: "e", After: c.After, Wait: 30 * time.Second})
		done <- err
	}()
	// The live read polls while its device stays.
	for deadline := time.Now().Add(5 * time.Second); f.src.reads.Load() < 3; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the live read polled %d times", f.src.reads.Load())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the live read did not end with its device")
	}
	n := f.src.reads.Load()
	time.Sleep(150 * time.Millisecond)
	if after := f.src.reads.Load(); after != n {
		t.Fatalf("reads went on after the device left: %d then %d", n, after)
	}
}

func TestQuestionItems(t *testing.T) {
	t.Parallel()
	svc, f, handle := convSession(t)
	var qs []harness.ConversationQuestion
	for i := range 10 {
		qs = append(qs, harness.ConversationQuestion{Text: strings.Repeat("q", 2000), Answer: strconv.Itoa(i)})
	}
	qs[0] = harness.ConversationQuestion{Text: "Go?", Answer: "Yes, now\nline 2" + strings.Repeat("t", 3000)}
	f.add(harness.ConversationItem{ID: "ask", Kind: "tool", Tool: &harness.ConversationTool{Name: "AskUserQuestion", Status: "completed",
		Questions: qs, AnsweredAt: "2026-10-29T10:06:00Z"}},
		harness.ConversationItem{ID: "bash", Kind: "tool", Tool: &harness.ConversationTool{Name: "Bash", Status: "completed", AnsweredAt: "x"}})
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	ask := c.Items[0].Tool
	got := ask.Questions
	if len(got) != 8 || got[0].Text != "Go?" || len(got[0].Answer) != 2<<10 || got[0].Answer[:15] != "Yes, now\nline 2" ||
		ask.AnsweredAt != "2026-10-29T10:06:00Z" {
		t.Fatalf("questions = %+v %q", got[0], ask.AnsweredAt)
	}
	if len(got[1].Text) != 1<<10 || got[1].Answer != "1" {
		t.Fatalf("bounds = %d %q", len(got[1].Text), got[1].Answer)
	}
	if b := c.Items[1].Tool; b.Questions != nil || b.AnsweredAt != "" {
		t.Fatalf("an ordinary tool has questions: %+v", b)
	}
}

func TestStoppedSessionHistoryAndSend(t *testing.T) {
	t.Parallel()
	svc, f, h := convSession(t)
	ctx := t.Context()
	f.add(harness.ConversationItem{Kind: "user", Text: "Earlier prompt"}, harness.ConversationItem{Kind: "agent", Text: "Earlier answer"})
	if err := svc.store.SetAgentName(ctx, h, "My conversation", task.NameOwner); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.store.ReleaseWaiter(ctx, "conv:s1", "w1"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	list, err := svc.Agents(ctx, Agent, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Status != "stopped" || list.Agents[0].Name != "My conversation" || list.Agents[0].Why != StoppedReason || !strings.Contains(list.Agents[0].DeliveryDetail, "refuses new messages") {
		t.Fatal(list, err)
	}
	page := readConv(t, svc, ConversationRequest{Handle: h})
	if len(page.Items) != 2 || page.Items[1].Text != "Earlier answer" {
		t.Fatal(page)
	}
	if _, err := svc.Join(ctx, Agent, JoinRequest{Client: "fixture", Surface: SurfaceGeneric, Connection: "mcp-sender", Key: "sender", Name: "sender"}); err != nil {
		t.Fatal(err)
	}
	sender, _, err := svc.store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	origin := sender[len(sender)-1].Originator
	for _, mode := range []string{task.DeliveryQueue, task.DeliverySteer, task.DeliveryInterrupt} {
		_, err := svc.Send(ctx, Agent, SendRequest{Originator: origin, To: h, Text: "hello", Delivery: mode})
		if CodeOf(err) != Conflict || !strings.Contains(err.Error(), "stopped") || !strings.Contains(err.Error(), "Nothing was queued") {
			t.Fatal(mode, err)
		}
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: h, Text: "hello", Key: "input"}); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "stopped") {
		t.Fatal(err)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: h, Reason: " "}); CodeOf(err) != InvalidArgument {
		t.Fatal("a supplied blank reason is not an omitted reason", err)
	}
	forgotten, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: h})
	if err != nil || forgotten.ForgetReason != stoppedForgetReason {
		t.Fatal(forgotten, err)
	}
	if again, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: h}); err != nil || again.ForgotAt != forgotten.ForgotAt || again.ForgetReason != forgotten.ForgetReason {
		t.Fatal(again, err)
	}
	if list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil || len(list.Agents) != 1 {
		t.Fatal(list, err)
	}
	// Forget hides the row, not its source or history.
	if page := readConv(t, svc, ConversationRequest{Handle: h}); len(page.Items) != 2 {
		t.Fatal(page)
	}
}
