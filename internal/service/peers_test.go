package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// peers registers pull sessions with names and lists them once, as the
// agents tool does, so their names are known.
func peers(t *testing.T, svc *Service, names *sync.Map, natives map[string]string) map[string]string {
	t.Helper()
	ctx := context.Background()
	handles := map[string]string{}
	for native, name := range natives {
		names.Store(native, name)
		if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:" + native, Waiter: "w" + native, Cwd: "/"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list.Agents {
		handles[a.NativeKey] = a.Handle
	}
	return handles
}

// send resolves to by handle or by a name on the machine; a shared name is
// refused with the candidate handles, an unknown one with what to do. The
// receipt says queued, and the recipient's notice has the A2A message.
func TestSendResolvesNames(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "review-bot", "s3": "twin", "s4": "twin"})
	r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "review-bot", Text: "hi"})
	if err != nil || r.To != h["s2"] || r.ToName != "review-bot" || r.Status != task.MessageQueued || r.Hop != 1 || r.Note != "" ||
		!strings.HasPrefix(r.Thread, "thr_") || r.Key == "" {
		t.Fatal(r, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s3"], Text: "by handle"}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "twin", Text: "x"})
	if CodeOf(err) != Conflict || !strings.Contains(err.Error(), h["s3"]+" (cwd /)") || !strings.Contains(err.Error(), h["s4"]) {
		t.Fatal(err)
	}
	if _, err = svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "nobody", Text: "x"}); CodeOf(err) != NotFound ||
		!strings.Contains(err.Error(), "agents tool") {
		t.Fatal(err)
	}
	// The pull waiter's poll goes first: the session's own pull delivers the
	// message, so the poll would not show it again.
	p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2"}, 0)
	if err != nil || len(p.Notices) != 1 || len(p.Notices[0].Message.Parts) != 0 ||
		!strings.Contains(p.Text, "Message "+r.MessageID+" from agent "+h["s1"]+" (lead)") || !strings.Contains(p.Text, "\nhi\n") {
		t.Fatal(p, err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s2"})
	if err != nil || len(n.Notices) != 1 {
		t.Fatal(n, err)
	}
	got := n.Notices[0]
	m := got.Message
	if got.Payload != task.PayloadMessage || got.TaskID != "" || got.ContextID != r.Thread || m == nil || m.Kind != "message" || m.Role != "agent" ||
		m.MessageID != r.MessageID || m.ContextID != r.Thread || len(m.Parts) != 1 || m.Parts[0].Text != "hi" ||
		m.Metadata.From != h["s1"] || m.Metadata.FromName != "lead" || m.Metadata.To != h["s2"] {
		t.Fatalf("%+v %+v", got, m)
	}
}

// Refusals say what to do: executors take no peer messages, an unknown
// delivery mode is refused, bodies over 16 KiB are refused whole, a caller
// that is not on the roster cannot be a sender, a full queue is told to
// the sender, and only the owner resets a thread.
func TestSendRefusalsSayWhatToDo(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:s1", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	agents, _, _ := store.Agents(ctx, false)
	var executor string
	for _, a := range agents {
		if a.Kind == task.KindExecutor && a.NativeKey == tk.ContextID {
			executor = a.Handle
		}
	}
	cases := []struct {
		in   SendRequest
		code Code
		want string
	}{
		{SendRequest{Originator: "pull:s1", To: executor, Text: "x"}, PermissionDenied, "is an executor. To reach it, use the id of its task in to; the tasks tool lists yours."},
		{SendRequest{Originator: "pull:s2", To: executor, Text: "x"}, PermissionDenied, "is an executor. To reach it, use the id of its task in to; the tasks tool lists yours."},
		{SendRequest{Originator: "pull:s1", To: tk.ID[:12], Text: "x"}, NotFound, "give the whole id: task_ and 32 hex digits"},
		{SendRequest{Originator: "pull:s1", To: h["s2"], Text: "x", Delivery: "later"}, InvalidArgument, "must be queue, steer or interrupt"},
		{SendRequest{Originator: "pull:s1", To: h["s2"], Text: strings.Repeat("x", task.MaxMessageBody+1)}, InvalidArgument, "The limit is 16384 bytes"},
		{SendRequest{Originator: "pull:s1", To: h["s2"], Text: "esc\x1b[0m"}, InvalidArgument, "without control characters"},
		{SendRequest{Originator: "pull:s1", To: h["s1"], Text: "x"}, InvalidArgument, "yourself"},
		{SendRequest{Originator: "pull:s1", To: h["s2"], Text: "x", ReplyTo: "msg_none"}, NotFound, "replyTo"},
		{SendRequest{Originator: "other:x", To: h["s2"], Text: "x"}, PermissionDenied, "not on the agent roster"},
		{SendRequest{Originator: "pull:s1", To: "", Text: "x"}, InvalidArgument, "Give to"},
		{SendRequest{Originator: "pull:s1", To: h["s2"], Text: "x", ReplyTo: strings.Repeat("r", 300), Key: strings.Repeat("k", 300)}, InvalidArgument,
			"key has 300 bytes. The limit is 256 bytes. replyTo has 300 bytes. The limit is 256 bytes."},
	}
	for _, c := range cases {
		if _, err := svc.Send(ctx, Agent, c.in); CodeOf(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c.in, err)
		}
	}
	for i := range task.MaxQueued {
		if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: fmt.Sprint("m", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "one more"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "100 messages that it did not read yet") {
		t.Fatal(err)
	}
}

// A send whose reply was lost is repeated by the model: without a key the
// identical request within the window returns the original receipt, and a
// repeat counts no hop. With a key, the key returns it.
func TestSendRetryReturnsTheOriginal(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	in := SendRequest{Originator: "pull:s1", To: h["s2"], Text: "multi\nline"}
	first, err := svc.Send(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := svc.Send(ctx, Agent, in)
	if err != nil || !again.Deduplicated || again.MessageID != first.MessageID || again.Key != first.Key || again.Hop != 1 {
		t.Fatal(again, err)
	}
	reply, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s2", To: h["s1"], Text: "ok", ReplyTo: first.MessageID, Key: "mine"})
	if err != nil || reply.Hop != 2 || reply.Thread != first.Thread {
		t.Fatal(reply, err)
	}
	if again, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s2", To: h["s1"], Text: "ok", ReplyTo: first.MessageID, Key: "mine"}); err != nil ||
		again.MessageID != reply.MessageID || again.Hop != 2 {
		t.Fatal(again, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s2", To: h["s1"], Text: "changed", Key: "mine"}); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
	if m, _ := store.PeerMessageByID(ctx, reply.MessageID); m.Hop != 2 {
		t.Fatal(m)
	}
}

// A message to a session that /clears stays with the old handle: the new
// session id has a new handle and never sees it; the message becomes
// undeliverable and the sender is told once, in its notices.
func TestMessageStaysWithTheOldHandleAfterClear(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "old": "worker"})
	r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "worker", Text: "for the old session"})
	if err != nil {
		t.Fatal(err)
	}
	// /clear: the Mod releases the old id and registers the new one.
	if _, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "pull:old", Waiter: "wold"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:new", Waiter: "wnew", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:new"}); err != nil || len(n.Notices) != 0 {
		t.Fatal(n, err)
	}
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["old"], Text: "again?"}); CodeOf(err) != Conflict ||
		!strings.Contains(err.Error(), "stopped") {
		t.Fatal(err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s1"})
	if err != nil || len(n.Notices) != 1 || n.Notices[0].Kind != task.NoticeUndeliverable || n.Notices[0].Message.MessageID != r.MessageID ||
		n.Notices[0].Message.Metadata.To != h["old"] || n.Notices[0].Message.Metadata.State != task.MessageUndeliverable {
		t.Fatal(n, err)
	}
}

// A retry is matched on the request as sent, before "to" resolves again:
// when the name moved to another session after the first send committed,
// the keyless and the keyed retry both return the original, and a new
// request goes to the name's new holder.
func TestRetryAfterTheNameMoved(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "worker", "s3": "other"})
	keyless := SendRequest{Originator: "pull:s1", To: "worker", Text: "do it"}
	keyed := SendRequest{Originator: "pull:s1", To: "worker", Text: "keyed", Key: "k"}
	first, err := svc.Send(ctx, Agent, keyless)
	if err != nil || first.To != h["s2"] {
		t.Fatal(first, err)
	}
	second, err := svc.Send(ctx, Agent, keyed)
	if err != nil || second.To != h["s2"] {
		t.Fatal(second, err)
	}
	// The name moves: s2 is renamed, s3 takes "worker".
	names.Store("s2", "renamed")
	names.Store("s3", "worker")
	if _, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in   SendRequest
		want SendReceipt
	}{{keyless, first}, {keyed, second}} {
		got, err := svc.Send(ctx, Agent, c.in)
		if err != nil || got.MessageID != c.want.MessageID || got.To != h["s2"] || !got.Deduplicated {
			t.Fatal(c.in, got, err)
		}
	}
	// A new request resolves the name now.
	if fresh, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "worker", Text: "a new one"}); err != nil || fresh.To != h["s3"] {
		t.Fatal(fresh, err)
	}
	// The same key with "to" written differently is other content.
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "keyed", Key: "k"}); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
}

// modesFake is a pull plugin like Claude's that takes steer and interrupt.
type modesFake struct{ pullFake }

func (modesFake) Modes() []string { return []string{task.DeliverySteer, task.DeliveryInterrupt} }

// report records what a pull session's driver reports of its turn.
func report(t *testing.T, svc *Service, native string, seq int64, activity string) {
	t.Helper()
	if _, err := svc.Observe(context.Background(), Agent, ObserveRequest{Originator: "pull:" + native, Waiter: "w" + native, Seq: seq,
		Activity: json.RawMessage(activity)}); err != nil {
		t.Fatal(err)
	}
}

// A steer or interrupt binds to the turn the recipient's plugin reports
// running; with no running turn, or a plugin that cannot take the mode, the
// message falls back to queue, and the result says which mode is used.
func TestSendModesBindToTheRunningTurn(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "busy": "", "idle": ""})
	report(t, svc, "busy", 1, `{"turnId":"turn-7","running":true,"prompt":"work"}`)
	report(t, svc, "idle", 1, `{"turnId":"turn-1","running":false,"ended":"end_turn"}`)
	steer, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["busy"], Text: "into the turn", Delivery: task.DeliverySteer})
	if err != nil || steer.Delivery != task.DeliverySteer || !strings.Contains(steer.DeliveryNote, "Bound to the turn that runs now") {
		t.Fatal(steer, err)
	}
	intr, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["busy"], Text: "stop", Delivery: task.DeliveryInterrupt})
	if err != nil || intr.Delivery != task.DeliveryInterrupt || !strings.Contains(intr.DeliveryNote, "Cuejack ends that turn") {
		t.Fatal(intr, err)
	}
	// An interrupt in flight is pending; an unresolved send is resolving.
	if m, _ := store.PeerMessageByID(ctx, intr.MessageID); m.Control != task.ControlPending {
		t.Fatalf("interrupt in flight = %+v", m)
	}
	idle, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["idle"], Text: "x", Delivery: task.DeliveryInterrupt})
	if err != nil || idle.Delivery != task.DeliveryQueue || !strings.Contains(idle.DeliveryNote, "no turn running") {
		t.Fatal(idle, err)
	}
	// A repeat returns the original with its mode; an omitted delivery is
	// steer, so it repeats the same request.
	if again, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["busy"], Text: "into the turn"}); err != nil ||
		!again.Deduplicated || again.MessageID != steer.MessageID || again.Delivery != task.DeliverySteer {
		t.Fatal(again, err)
	}
	// The default steers into the running turn, and queues for an idle agent.
	def, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["busy"], Text: "by default"})
	if err != nil || def.Delivery != task.DeliverySteer || def.Deduplicated {
		t.Fatal(def, err)
	}
	if q, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["idle"], Text: "by default"}); err != nil ||
		q.Delivery != task.DeliveryQueue || !strings.Contains(q.DeliveryNote, "no turn running") {
		t.Fatal(q, err)
	}
	if q, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["busy"], Text: "wait", Delivery: task.DeliveryQueue}); err != nil ||
		q.Delivery != task.DeliveryQueue {
		t.Fatal(q, err)
	}
	// A plugin without the modes: queue.
	plain, _ := openRoster(t, pullFake{names: names})
	hp := peers(t, plain, names, map[string]string{"s1": "", "busy": ""})
	report(t, plain, "busy", 1, `{"turnId":"turn-7","running":true}`)
	q, err := plain.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: hp["busy"], Text: "x", Delivery: task.DeliverySteer})
	if err != nil || q.Delivery != task.DeliveryQueue || !strings.Contains(q.DeliveryNote, "cannot take steer messages") {
		t.Fatal(q, err)
	}
}

// workingFake shows every session but s1 as working, whatever its report
// says, as a plugin can (a thread status read apart from its turns); "nil"
// has no activity.
type workingFake struct{ modesFake }

func (f workingFake) Observe(ctx context.Context, p *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := f.modesFake.Observe(ctx, p, targets, activity)
	for native, o := range out {
		if native == "s1" {
			continue
		}
		o.Status = task.StatusWorking
		if native == "nil" {
			o.Activity = nil
		}
		out[native] = o
	}
	return out
}

// An agent that shows as working with no turn to bind (no activity, no
// running turn, an ended one, no turn id, one too long) queues a steer or
// interrupt; why claims no running turn and no delivery time.
func TestWorkingWithoutTurnIDQueues(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, workingFake{modesFake{pullFake{names: names}}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "nil": "", "stopped": "", "ended": "", "noid": "", "long": ""})
	report(t, svc, "nil", 1, `{"turnId":"turn-1","running":true}`)
	report(t, svc, "stopped", 1, `{"turnId":"turn-1","running":false}`)
	report(t, svc, "ended", 1, `{"turnId":"turn-1","running":false,"ended":"completed"}`)
	report(t, svc, "noid", 1, `{"running":true,"prompt":"work"}`)
	report(t, svc, "long", 1, `{"turnId":"`+strings.Repeat("t", 257)+`","running":true}`)
	for _, to := range []string{"nil", "stopped", "ended", "noid", "long"} {
		for _, mode := range []string{task.DeliverySteer, task.DeliveryInterrupt} {
			r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h[to], Text: to + mode, Delivery: mode})
			if err != nil || r.Delivery != task.DeliveryQueue ||
				!strings.Contains(r.DeliveryNote, "showed as working, but Cuejack could not send the message into a running turn, so it is queued.") {
				t.Fatal(to, mode, r, err)
			}
			for _, claim := range []string{"no turn running", "idle", "ends", "when", "its running turn"} {
				if strings.Contains(r.DeliveryNote, claim) {
					t.Fatalf("%s %s: note %q claims %q", to, mode, r.DeliveryNote, claim)
				}
			}
		}
	}
}

// stoppedFake shows the session "stopped" as idle with a reason: messages do
// not wake it.
type stoppedFake struct{ modesFake }

func (f stoppedFake) Observe(ctx context.Context, p *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := f.modesFake.Observe(ctx, p, targets, activity)
	if o, ok := out["stopped"]; ok && (o.Activity == nil || !o.Activity.Running) {
		out["stopped"] = harness.Observation{Status: task.StatusIdle, Why: "Stopped by hand."}
	}
	return out
}

// A sender learns that its message does not wake the recipient, in every mode.
func TestSendSaysThatAStoppedSessionWaits(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, stoppedFake{modesFake{pullFake{names: names}}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "stopped": "", "idle": ""})
	report(t, svc, "idle", 1, `{"turnId":"turn-1","running":false}`)
	notes := map[string]string{}
	for _, mode := range []string{"", task.DeliveryQueue, task.DeliverySteer, task.DeliveryInterrupt} {
		r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["stopped"], Text: "x" + mode, Delivery: mode, Key: "k" + mode})
		if err != nil || r.Delivery != task.DeliveryQueue || !strings.Contains(r.DeliveryNote, "was idle, but messages did not wake it. Its status said: Stopped by hand.") {
			t.Fatal(mode, r, err)
		}
		notes[mode] = r.DeliveryNote
	}
	if a, err := svc.Agent(ctx, Agent, AgentRequest{AgentsRequest: AgentsRequest{Scope: ScopeMachine}, Agent: h["stopped"]}); err != nil || a.Status != task.StatusIdle || a.Why != "Stopped by hand." {
		t.Fatal(a.AgentView, err)
	}
	// An exact repeat returns what was recorded, also after the session went on.
	report(t, svc, "stopped", 1, `{"turnId":"turn-2","running":true}`)
	for mode, note := range notes {
		r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["stopped"], Text: "x" + mode, Delivery: mode, Key: "k" + mode})
		if err != nil || !r.Deduplicated || r.DeliveryNote != note {
			t.Errorf("%q repeat %q, first %q (%v)", mode, r.DeliveryNote, note, err)
		}
	}
	if r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["idle"], Text: "x", Delivery: task.DeliveryQueue}); err != nil || strings.Contains(r.DeliveryNote, "did not wake") {
		t.Fatal(r, err)
	}
}

// A poll of a driver whose harness refuses notices counts them, hands none
// over and returns at once only for another count; a steer whose turn ended is
// handed over still, so it can wait as queue. The next plain poll has them all.
func TestARefusedPollCountsTheNotices(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	poll := func(refused bool, known int, wait time.Duration) Poll {
		t.Helper()
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2", Refused: refused, Waiting: known}, wait)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	send := func(text, mode string) SendReceipt {
		t.Helper()
		r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: text, Delivery: mode})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	send("one", task.DeliveryQueue)
	if p := poll(true, 0, 30*time.Second); p.Waiting != 1 || len(p.Notices) != 0 || p.Digest != "" || p.Text != "" {
		t.Fatalf("%+v", p)
	}
	report(t, svc, "s2", 1, `{"turnId":"turn-7","running":true}`)
	s := send("two", task.DeliverySteer)
	if p := poll(true, 1, 0); p.Control == nil || p.Control.MessageID != s.MessageID {
		t.Fatalf("%+v", p)
	}
	if _, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2", MessageID: s.MessageID, Outcome: task.ControlStale}); err != nil {
		t.Fatal(err)
	}
	i := send("three", task.DeliveryInterrupt)
	for _, outcome := range []string{task.ControlSending, task.ControlEnded} {
		if _, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2", MessageID: i.MessageID, Outcome: outcome}); err != nil {
			t.Fatal(err)
		}
	}
	if p := poll(true, 1, 30*time.Second); p.Waiting != 3 || p.Control != nil || len(p.Notices) != 0 {
		t.Fatalf("%+v", p)
	}
	if p := poll(false, 0, 0); p.Waiting != 0 || p.Control == nil || !strings.Contains(p.Text, "three") {
		t.Fatalf("%+v", p)
	}
}

// A poll hands a steer or interrupt message to the session's driver alone,
// with its bound turn, never with the queue messages beside it. The
// driver's reports are fenced by its waiter; a stale steer falls back to
// queue and joins the next queue digest; an interrupt that ended its turn
// comes back alone to be shown at idle.
func TestPollHandsControlsAlone(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	report(t, svc, "s2", 1, `{"turnId":"turn-7","running":true}`)
	q, _ := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "queued body", Delivery: task.DeliveryQueue})
	s, _ := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "steer body", Delivery: task.DeliverySteer})
	poll := func() Poll {
		t.Helper()
		p, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := poll()
	if p.Control == nil || p.Control.Mode != task.DeliverySteer || p.Control.TurnID != "turn-7" || p.Control.MessageID != s.MessageID ||
		len(p.Notices) != 1 || !strings.Contains(p.Text, "steer body") || strings.Contains(p.Text, "queued body") {
		t.Fatalf("%+v", p)
	}
	// A newer waiter fences the old one's reports.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2b", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2", MessageID: s.MessageID, Outcome: task.ControlStale}); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
	if _, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s1", Waiter: "ws1", MessageID: s.MessageID, Outcome: task.ControlStale}); CodeOf(err) != NotFound {
		t.Fatal("another session's message", err)
	}
	r, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2b", MessageID: s.MessageID, Outcome: task.ControlStale})
	if err != nil || !r["recorded"] {
		t.Fatal(r, err)
	}
	p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2b"}, 0)
	if p.Control != nil || len(p.Notices) != 2 || !strings.Contains(p.Text, "queued body") || !strings.Contains(p.Text, "steer body") {
		t.Fatalf("%+v", p)
	}
	if err := store.Ack(ctx, "pull:s2", task.Refs([]string{p.Notices[0].ID, p.Notices[1].ID})); err != nil {
		t.Fatal(err)
	}
	_ = q
	// Interrupt: sending, then ended; the message comes back alone. The
	// new waiter reports the turn (the old one's report is not its).
	if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "pull:s2", Waiter: "ws2b", Seq: 1,
		Activity: json.RawMessage(`{"turnId":"turn-8","running":true}`)}); err != nil {
		t.Fatal(err)
	}
	i, _ := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "stop now", Delivery: task.DeliveryInterrupt})
	p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2b"}, 0)
	if p.Control == nil || p.Control.Mode != task.DeliveryInterrupt || p.Control.State != task.ControlPending {
		t.Fatalf("%+v", p)
	}
	for _, outcome := range []string{task.ControlSending, task.ControlEnded} {
		if r, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2b", MessageID: i.MessageID, Outcome: outcome}); err != nil || !r["recorded"] {
			t.Fatal(outcome, r, err)
		}
	}
	if r, _ := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2b", MessageID: i.MessageID, Outcome: task.ControlStale}); r["recorded"] {
		t.Fatal("an ended interrupt went stale")
	}
	p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2b"}, 0)
	if p.Control == nil || p.Control.State != task.ControlEnded || len(p.Notices) != 1 || !strings.Contains(p.Text, "Only that turn ended") {
		t.Fatalf("%+v", p)
	}
	if err := store.Ack(ctx, "pull:s2", task.Refs([]string{p.Notices[0].ID})); err != nil {
		t.Fatal(err)
	}
	// An interrupt whose outcome nobody reported stays sending: each poll
	// hands it over alone, for the same turn, before the queue. Once its
	// turn is gone it waits as queue, and its ack ends it.
	i, _ = svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "unknown stop", Delivery: task.DeliveryInterrupt, Key: "stop-1"})
	if _, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "later body", Delivery: task.DeliveryQueue}); err != nil {
		t.Fatal(err)
	}
	waiter := "ws2b"
	report := func(outcome string) {
		t.Helper()
		if r, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: waiter, MessageID: i.MessageID, Outcome: outcome}); err != nil || !r["recorded"] {
			t.Fatal(outcome, r, err)
		}
	}
	// The sender's repeat never says that the turn ended: a report of stale
	// does not say why.
	repeat := func(want string) {
		t.Helper()
		r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "unknown stop", Delivery: task.DeliveryInterrupt, Key: "stop-1"})
		if err != nil || !r.Deduplicated || r.MessageID != i.MessageID || !strings.Contains(r.DeliveryNote, want) || strings.Contains(r.DeliveryNote, "ended") {
			t.Fatalf("%+v %v", r, err)
		}
	}
	for n := range 2 {
		if n == 1 { // a reload between the tries: a new waiter
			if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: "ws2c", Cwd: "/"}); err != nil {
				t.Fatal(err)
			}
			waiter = "ws2c"
		}
		report(task.ControlSending)
		repeat("Cuejack ends that turn, then delivers")
		p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: waiter}, 0)
		if p.Control == nil || p.Control.MessageID != i.MessageID || p.Control.State != task.ControlSending || p.Control.TurnID != "turn-8" ||
			len(p.Notices) != 1 || strings.Contains(p.Text, "later body") {
			t.Fatalf("%+v", p)
		}
	}
	report(task.ControlStale)
	repeat("did not go into its bound turn, so it is queued")
	p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: waiter}, 0)
	if p.Control != nil || len(p.Notices) != 2 || strings.Count(p.Text, "unknown stop") != 1 || !strings.Contains(p.Text, "later body") {
		t.Fatalf("%+v", p)
	}
	if err := store.Ack(ctx, "pull:s2", task.Refs([]string{p.Notices[0].ID, p.Notices[1].ID})); err != nil {
		t.Fatal(err)
	}
	if p, _ = svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:s2", Waiter: waiter}, 0); p.Control != nil || len(p.Notices) != 0 {
		t.Fatalf("shown again: %+v", p)
	}
}

func TestUndeliverableNoteNamesTheEndedPairing(t *testing.T) {
	t.Parallel()
	m := task.PeerMessage{ID: "msg_1", Remote: task.RemoteTo, Machine: "mbp", State: task.MessageUndeliverable, DeliveryNote: task.PairingEndedNote("mbp")}
	if got := wirePeerMessage(task.NoticeUndeliverable, m, false, nil, true).Metadata.Note; got != task.PairingEndedNote("mbp") {
		t.Fatalf("%q", got)
	}
	m.DeliveryNote = "Machine mbp binds it to its running turn, else queues it."
	if got := wirePeerMessage(task.NoticeUndeliverable, m, false, nil, true).Metadata.Note; got != "" {
		t.Fatalf("%q", got)
	}
}

// The wire says how a message ended, as the digest's text does.
func TestNoticeSaysHowItsMessageEnded(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, state, want, entry string }{
		{task.NoticeUndeliverable, task.MessageUndeliverable, task.MessageNotAcknowledged, "- Not acknowledged: "},
		{task.NoticeUndeliverable, task.MessageRefused, task.MessageNotDelivered, "- Not sent: "},
		{task.NoticeMessage, task.MessageQueued, "", "- Message msg_1"},
		{task.NoticeDropped, "", task.MessageNotDelivered, "- dropped"},
		{task.NoticeResult, "", "", "- result"},
	} {
		n := task.Notice{ID: "ntc_1", Kind: c.kind, TaskID: "t1"}
		if c.state != "" {
			n.TaskID, n.Message = "", &task.PeerMessage{ID: "msg_1", From: "a", To: "b", State: c.state}
		}
		text := delivery.Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_1", Notices: []task.Notice{n}}))
		if got := wireNotice(n, true).MessageEnd; got != c.want || !strings.Contains(text, c.entry) {
			t.Errorf("%s %s = %q in\n%s", c.kind, c.state, got, text)
		}
	}
}

func TestPollNamesPreviewedNotices(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, modesFake{pullFake{names: names}})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	report(t, svc, "s2", 1, `{"turnId":"turn-7","running":true}`)
	svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "queued body", Delivery: task.DeliveryQueue})
	svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "steer body", Delivery: task.DeliverySteer})
	at := time.Date(2026, 11, 15, 9, 12, 3, 0, time.UTC)
	w := WaiterRequest{Originator: "pull:s2", Waiter: "ws2"}
	p, err := svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Control == nil || len(p.Notices) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	steer := p.Notices[0].ID
	w.Previewed = []PreviewMark{{ID: steer, At: at}, {ID: "ntc_other", At: at}}
	p, err = svc.Poll(ctx, Agent, w, 0)
	const head = "Cuejack: these notices were also in an early preview. If you acted on one then, do not do it again.\n- message "
	if err != nil || !strings.HasPrefix(p.Text, head+steer) || !strings.Contains(p.Text, "(preview at 09:12:03 UTC)\n\nCuejack: 1 notice(s).") ||
		strings.Contains(p.Text, "ntc_other") {
		t.Fatalf("%q %v", p.Text, err)
	}
	if _, err := svc.DeliveryReport(ctx, Agent, DeliveryReportRequest{Originator: "pull:s2", Waiter: "ws2", MessageID: p.Control.MessageID, Outcome: task.ControlStale}); err != nil {
		t.Fatal(err)
	}
	p, err = svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Control != nil || len(p.Notices) != 2 || strings.Count(p.Text, "(preview at ") != 1 || !strings.HasPrefix(p.Text, head+steer) {
		t.Fatalf("%q %v", p.Text, err)
	}
	w.Previewed = make([]PreviewMark, delivery.MaxPreviewed+1)
	if _, err := svc.Poll(ctx, Agent, w, 0); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
}

// One session with an entry per surface: the peer's reply to its steer goes to
// one handle and its own sends come from the other. The reply Cuejack offers
// it is accepted, whichever entry is current; a key gives the same message
// again, and a stranger's replyTo is refused.
func TestOfferedReplyAcrossTheSessionsHandles(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"desktop registered last", "cli forgotten, then a poll", "cli registered again"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			names := &sync.Map{}
			svc, store := openRoster(t, modesFake{pullFake{names: names}})
			h := peers(t, svc, names, map[string]string{"lead": "lead", "p1": "worker", "x": "stranger"})
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			w := WaiterRequest{Originator: "pull:lead", Waiter: "desktop", Surface: "desktop", Cwd: "/"}
			_, err := svc.RegisterWaiter(ctx, Agent, w)
			must(err)
			switch mode {
			case "cli forgotten, then a poll":
				_, err = svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: h["lead"], Reason: "closed terminal"})
				must(err)
				_, err = svc.Poll(ctx, Agent, w, 0)
				must(err)
			case "cli registered again":
				w.Surface, w.Waiter = "cli", "again"
				_, err = svc.RegisterWaiter(ctx, Agent, w)
				must(err)
			}
			offered := func(w WaiterRequest) SendRequest {
				t.Helper()
				p, err := svc.Poll(ctx, Agent, w, 0)
				must(err)
				if len(p.Notices) != 1 || p.Notices[0].Message == nil || p.Notices[0].Message.Metadata.Reply == nil {
					t.Fatalf("no offered reply: %+v", p.Notices)
				}
				r := p.Notices[0].Message.Metadata.Reply.Arguments
				return SendRequest{Originator: w.Originator, To: r.To, ReplyTo: r.ReplyTo}
			}
			peer := WaiterRequest{Originator: "pull:p1", Waiter: "wp1"}
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "pull:lead", To: "worker", Brief: "review it"})
			must(err)
			p, err := svc.Poll(ctx, Agent, peer, 0)
			must(err)
			_, err = svc.Ack(ctx, Agent, AckRequest{Originator: "pull:p1", Refs: []NoticeRef{{ID: p.Notices[0].ID, TurnID: "turn-a"}}})
			must(err)
			report(t, svc, "p1", 1, `{"turnId":"turn-a","running":true}`)
			if m, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "into the turn"}); err != nil || m.Delivery != task.DeliverySteer {
				t.Fatal(m, err)
			}
			ask := offered(peer)
			ask.Text = "which one?"
			asked, err := svc.Send(ctx, Agent, ask)
			must(err)

			answer := offered(w)
			answer.Text, answer.Key = "first", "k"
			first, err := svc.Send(ctx, Agent, answer)
			if err != nil || first.Thread != asked.Thread || first.Hop != asked.Hop+1 {
				t.Fatalf("the offered reply = %+v %v, want thread %s", first, err, asked.Thread)
			}
			again, err := svc.Send(ctx, Agent, answer)
			if err != nil || again.MessageID != first.MessageID || !again.Deduplicated {
				t.Fatalf("the retry = %+v %v, want %s", again, err, first.MessageID)
			}
			if m, err := store.PeerMessageByID(ctx, first.MessageID); err != nil || m.From != h["lead"] {
				t.Fatalf("the sender moved: %+v %v", m, err)
			}
			answer.Originator, answer.Key = "pull:x", ""
			if _, err := svc.Send(ctx, Agent, answer); CodeOf(err) != NotFound || !strings.Contains(err.Error(), "replyTo must be the id of a message that you sent or received.") {
				t.Fatal("a stranger's reply:", err)
			}
		})
	}
}

// A repeat of a send says what its status means: the agent got the message,
// then acknowledged it. The first answer says how it goes.
func TestSendRetrySaysWhatTheStatusMeans(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, _ := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "", "s2": ""})
	send := func(status, note string) {
		t.Helper()
		if r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: h["s2"], Text: "x", Key: "k"}); err != nil || r.Status != status || !strings.Contains(r.DeliveryNote, note) {
			t.Fatalf("%+v %v, want %s: %s", r, err, status, note)
		}
	}
	send(task.MessageQueued, "queued")
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s2"})
	if err != nil || len(n.Notices) != 1 {
		t.Fatal(n, err)
	}
	send(task.MessageDelivered, "did not acknowledge it yet")
	if _, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s2", Ack: []string{n.Notices[0].ID}}); err != nil {
		t.Fatal(err)
	}
	send(task.MessageAcked, "got the message and acknowledged it")
}
