package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func (b *promptBook) get(originator, id string) (*openPrompt, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked(time.Now())
	op, ok := b.open[originator][id]
	return op, ok
}

// promptHookFake is convFake whose sessions' hooks open prompts.
type promptHookFake struct{ convFake }

func (promptHookFake) RunPromptHook(context.Context, harness.HookIO, harness.PromptLink) error {
	return nil
}

func promptSession(t *testing.T) (*Service, string) {
	t.Helper()
	svc, store := openRoster(t, promptHookFake{convFake{src: &convSource{}}})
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
			return svc, a.Handle
		}
	}
	t.Fatal("no agent")
	return nil, ""
}

func permissionPrompt(id string) harness.Prompt {
	return harness.Prompt{ID: id, Kind: harness.PermissionPrompt, Title: "Bash: touch a.txt\x07", Options: []harness.PromptOption{
		{ID: "allow", Label: "Allow once", Kind: harness.OptionAllowOnce}, {ID: "deny", Label: "Deny", Kind: harness.OptionRejectOnce}}}
}

func statusAgentOf(t *testing.T, svc *Service, handle string) (StatusAgent, Status) {
	t.Helper()
	st, err := svc.Status(context.Background(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Handle == handle {
					return a, st
				}
			}
		}
	}
	t.Fatalf("no agent %s in the status", handle)
	return StatusAgent{}, st
}

func TestOpenPromptNeedsARegisteredHookSession(t *testing.T) {
	t.Parallel()
	svc, _ := promptSession(t)
	ctx := context.Background()
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:other", Prompt: permissionPrompt("p1")}); CodeOf(err) != NotFound {
		t.Fatalf("unregistered session: %v", err)
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "codex:t1", Prompt: permissionPrompt("p1")}); CodeOf(err) != InvalidArgument {
		t.Fatalf("plugin without prompt hooks: %v", err)
	}
	for _, bad := range []harness.Prompt{{ID: "", Kind: harness.PermissionPrompt}, {ID: "a b", Kind: harness.PermissionPrompt}, {ID: "p", Kind: "other"}} {
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: bad}); CodeOf(err) != InvalidArgument {
			t.Fatalf("bad prompt %+v: %v", bad, err)
		}
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); CodeOf(err) != Conflict {
		t.Fatalf("same id again: %v", err)
	}
	if _, err := svc.AnswerPrompt(ctx, Agent, PromptAnswerRequest{}); CodeOf(err) != PermissionDenied {
		t.Fatalf("agent answer: %v", err)
	}
	if _, err := svc.WaitPrompt(ctx, Agent, PromptRef{Originator: "conv:s1", PromptID: "p1"}, time.Minute); CodeOf(err) != InvalidArgument {
		t.Fatalf("long wait: %v", err)
	}
}

func TestAnswerReachesTheHook(t *testing.T) {
	t.Parallel()
	svc, handle := promptSession(t)
	var log bytes.Buffer
	svc.SetLog(&log)
	ctx := context.Background()
	before, _ := statusAgentOf(t, svc, handle)
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); err != nil {
		t.Fatal(err)
	}
	a, st := statusAgentOf(t, svc, handle)
	if a.Status != task.StatusWaitingOnUser || len(a.Prompts) != 1 || a.Prompts[0].Title != "Bash: touch a.txt" || a.Why != "Bash: touch a.txt" ||
		st.Attention.Prompts != 1 || before.Status == task.StatusWaitingOnUser {
		t.Fatalf("status agent = %+v attention %+v", a, st.Attention)
	}
	c := readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if len(c.Prompts) != 1 || c.Prompts[0].ID != "p1" {
		t.Fatalf("conversation prompts = %+v", c.Prompts)
	}
	// A choice the prompt does not offer is refused before the hook sees it.
	if _, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "p1", Choice: harness.PromptChoice{Option: "always"}}); CodeOf(err) != InvalidArgument {
		t.Fatalf("bad option: %v", err)
	}
	got := make(chan PromptWait, 1)
	go func() {
		w, err := svc.WaitPrompt(ctx, Agent, PromptRef{Originator: "conv:s1", PromptID: "p1"}, 5*time.Second)
		if err != nil {
			t.Error(err)
		}
		got <- w
		// The hook wrote the decision, then reports it.
		if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef{"conv:s1", "p1"}, harness.HookEmitted}); err != nil {
			t.Error(err)
		}
	}()
	r, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "p1", Choice: harness.PromptChoice{Option: "allow"}, DeviceID: "dev_1"})
	if err != nil || r.Outcome != PromptAnswered {
		t.Fatalf("answer = %+v %v", r, err)
	}
	if w := <-got; !w.Answered || w.Choice == nil || w.Choice.Option != "allow" {
		t.Fatalf("wait = %+v", w)
	}
	if !strings.Contains(log.String(), `prompt answered: session `+handle+` prompt "p1" choice "allow" device dev_1`) {
		t.Fatalf("log = %q", log.String())
	}
	if a, st := statusAgentOf(t, svc, handle); len(a.Prompts) != 0 || st.Attention.Prompts != 0 || a.PromptsRevision <= c.PromptsRevision || c.PromptsRevision == 0 {
		t.Fatalf("answered prompt still shown: %+v (revision %d after %d)", a.Prompts, a.PromptsRevision, c.PromptsRevision)
	}
	// The prompt is gone: a second answer is settled, and the log has one line.
	if r, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "p1", Choice: harness.PromptChoice{Option: "deny"}}); err != nil || r.Outcome != PromptSettled {
		t.Fatalf("second answer = %+v %v", r, err)
	}
	if strings.Count(log.String(), "\n") != 1 {
		t.Fatalf("log = %q", log.String())
	}
}

func TestSettledAndTerminalPrompts(t *testing.T) {
	t.Parallel()
	svc, handle := promptSession(t)
	ctx := context.Background()
	answer := func(id string) (PromptResult, error) {
		return svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: id, Choice: harness.PromptChoice{Option: "allow"}})
	}
	for _, id := range []string{"p1", "p3"} {
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt(id)}); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef{"conv:s1", "p1"}, harness.HookSettled}); err != nil || !out["closed"] {
		t.Fatalf("close = %v %v", out, err)
	}
	if r, err := answer("p1"); err != nil || r.Outcome != PromptSettled {
		t.Fatalf("answer after close = %+v %v", r, err)
	}
	if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef: PromptRef{"conv:s1", "p3"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"p3", "never"} {
		if _, err := answer(id); CodeOf(err) != NotFound {
			t.Fatalf("answer to %s: %v", id, err)
		}
	}
	if _, err := answer(""); CodeOf(err) != InvalidArgument {
		t.Fatalf("empty promptId: %v", err)
	}
	plan := harness.Prompt{ID: "p2", Kind: harness.PermissionPrompt, Title: "Plan ready for review", Note: harness.InTerminal}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: plan}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "p2", Choice: harness.PromptChoice{Option: "allow"}}); CodeOf(err) != PermissionDenied {
		t.Fatalf("terminal-only prompt: %v", err)
	}
	if a, _ := statusAgentOf(t, svc, handle); a.Status != task.StatusWaitingOnUser || len(a.Prompts) != 1 || a.Prompts[0].Note != harness.InTerminal {
		t.Fatalf("a terminal-only prompt still shows: %+v", a)
	}
	// A wait on a closed prompt says it is not open, so the hook stops.
	svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef: PromptRef{Originator: "conv:s1", PromptID: "p2"}})
	if _, err := svc.WaitPrompt(ctx, Agent, PromptRef{Originator: "conv:s1", PromptID: "p2"}, 0); CodeOf(err) != NotFound {
		t.Fatalf("wait on a closed prompt: %v", err)
	}
}

func TestPromptLeaseAndUntakenAnswer(t *testing.T) {
	t.Parallel()
	svc, handle := promptSession(t)
	ctx := context.Background()
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); err != nil {
		t.Fatal(err)
	}
	rev := svc.prompts.rev.load()
	svc.prompts.mu.Lock()
	svc.prompts.open["conv:s1"]["p1"].idle = time.Now().Add(-promptLease - time.Second)
	svc.prompts.mu.Unlock()
	if a, _ := statusAgentOf(t, svc, handle); len(a.Prompts) != 0 || svc.prompts.rev.load() == rev {
		t.Fatalf("an expired prompt still shows: %+v", a.Prompts)
	}
	// An answer that a wait does not take within promptTake is taken back.
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p2")}); err != nil {
		t.Fatal(err)
	}
	op, _ := svc.prompts.get("conv:s1", "p2")
	outcome, err := svc.handPromptWithin(op, harness.PromptChoice{Option: "allow"}, 20*time.Millisecond)
	if CodeOf(err) != Unavailable || outcome != "" || len(op.choice) != 0 {
		t.Fatalf("untaken answer = %q %v", outcome, err)
	}
	if _, open := svc.prompts.get("conv:s1", "p2"); !open {
		t.Fatal("an untaken answer closed the prompt")
	}
}

// promptFake is a Prompter: its watch opens one prompt and holds it until
// the test ends the watch; Answer returns what the test sets.
type promptFake struct {
	convFake
	mu       sync.Mutex
	watches  int
	release  chan struct{}
	answered []harness.PromptChoice
	answer   error
}

func (f *promptFake) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusWaitingOnUser}
	}
	return out
}

func (f *promptFake) WatchPrompts(ctx context.Context, t harness.Target, sink harness.PromptSink) error {
	f.mu.Lock()
	f.watches++
	f.mu.Unlock()
	sink.Open(permissionPrompt("req-0"))
	sink.Open(permissionPrompt("req-9"))
	select {
	case <-f.release:
	case <-ctx.Done():
	}
	return nil
}

func (f *promptFake) Answer(_ context.Context, _ harness.Target, _ harness.Prompt, c harness.PromptChoice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, c)
	return f.answer
}

func TestPrompterWatchAndAnswer(t *testing.T) {
	t.Parallel()
	f := &promptFake{convFake: convFake{src: &convSource{}}, release: make(chan struct{})}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, _ := store.Agents(ctx, false)
	var handle string
	for _, a := range list {
		if a.Originator == "conv:s1" {
			handle = a.Handle
		}
	}
	statusAgentOf(t, svc, handle)
	deadline := time.Now().Add(5 * time.Second)
	for p, _ := svc.prompts.list("conv:s1"); len(p) == 0 && time.Now().Before(deadline); p, _ = svc.prompts.list("conv:s1") {
		time.Sleep(5 * time.Millisecond)
	}
	statusAgentOf(t, svc, handle)
	f.mu.Lock()
	watches := f.watches
	f.mu.Unlock()
	if a, _ := statusAgentOf(t, svc, handle); len(a.Prompts) != 2 || watches != 1 {
		t.Fatalf("prompts %+v after %d watches", a.Prompts, watches)
	}
	f.answer = harness.ErrSettled
	if r, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "req-0", Choice: harness.PromptChoice{Option: "deny"}}); err != nil || r.Outcome != PromptSettled {
		t.Fatalf("settled answer = %+v %v", r, err)
	}
	sink := &promptSink{b: &svc.prompts, originator: "conv:s1"}
	sink.Open(permissionPrompt("req-1"))
	f.answer = errors.New("socket closed")
	if _, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "req-1", Choice: harness.PromptChoice{Option: "allow"}}); CodeOf(err) != Unavailable {
		t.Fatalf("unknown outcome: %v", err)
	}
	f.answer = nil
	if r, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "req-1", Choice: harness.PromptChoice{Option: "allow"}}); err != nil || r.Outcome != PromptAnswered {
		t.Fatalf("answer = %+v %v", r, err)
	}
	close(f.release)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		svc.prompts.mu.Lock()
		_, still := svc.prompts.open["conv:s1"]["req-9"]
		running := svc.prompts.watching["conv:s1"]
		svc.prompts.mu.Unlock()
		if !still && !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the watch's prompt stayed after it returned")
}

func closeWith(t *testing.T, svc *Service, id, outcome string) {
	t.Helper()
	if _, err := svc.ClosePrompt(context.Background(), Agent, PromptClose{PromptRef{"conv:s1", id}, outcome}); err != nil {
		t.Fatal(err)
	}
}

func TestAnswerFollowsTheHookReport(t *testing.T) {
	t.Parallel()
	svc, handle := promptSession(t)
	ctx := context.Background()
	ref := func(id string) PromptRef { return PromptRef{Originator: "conv:s1", PromptID: id} }
	answer := func(id string) (PromptResult, error) {
		return svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: id, Choice: harness.PromptChoice{Option: "allow"}})
	}
	open := func(id string) {
		t.Helper()
		if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt(id)}); err != nil {
			t.Fatal(err)
		}
	}
	open("lost")
	// The wait's answer is lost after the daemon dequeued it: the hook's
	// next wait gets the same choice, then it reports emitted.
	done := make(chan PromptResult, 1)
	go func() { r, _ := answer("lost"); done <- r }()
	if w, err := svc.WaitPrompt(ctx, Agent, ref("lost"), 5*time.Second); err != nil || !w.Answered {
		t.Fatalf("first wait = %+v %v", w, err)
	}
	if w, err := svc.WaitPrompt(ctx, Agent, ref("lost"), 0); err != nil || !w.Answered || w.Choice.Option != "allow" {
		t.Fatalf("repeated wait = %+v %v", w, err)
	}
	if _, err := answer("lost"); CodeOf(err) != Conflict {
		t.Fatalf("a second answer while one is given: %v", err)
	}
	closeWith(t, svc, "lost", harness.HookEmitted)
	if r := <-done; r.Outcome != PromptAnswered {
		t.Fatalf("lost then emitted = %+v", r)
	}
	open("gone")
	// The hook ends after it took the choice: unknown, and the prompt
	// stays (handed) until the hook closes it or its lease ends.
	op, _ := svc.prompts.get("conv:s1", "gone")
	go func() { svc.WaitPrompt(ctx, Agent, ref("gone"), 5*time.Second) }()
	// The hook's wait is in place before the answer comes, so the take
	// window covers only the hand-over.
	testenv.Eventually(t, "the hook's wait", 10*time.Second, func() bool {
		svc.prompts.mu.Lock()
		defer svc.prompts.mu.Unlock()
		return op.waits == 1
	})
	if outcome, err := svc.handPromptWithin(op, harness.PromptChoice{Option: "allow"}, 200*time.Millisecond); err != nil || outcome != PromptUnknown {
		t.Fatalf("hook gone = %q %v", outcome, err)
	}
	if _, open := svc.prompts.get("conv:s1", "gone"); !open {
		t.Fatal("an unconfirmed answer closed the prompt")
	}
	if _, err := answer("gone"); CodeOf(err) != Conflict {
		t.Fatalf("answer to a handed prompt: %v", err)
	}
	svc.prompts.mu.Lock()
	op.idle = time.Now().Add(-promptLease - time.Second)
	svc.prompts.mu.Unlock()
	if _, open := svc.prompts.get("conv:s1", "gone"); open {
		t.Fatal("a handed prompt outlived its lease")
	}
	open("settled")
	// The terminal settles between the wait and the output: settled.
	go func() { r, _ := answer("settled"); done <- r }()
	if w, err := svc.WaitPrompt(ctx, Agent, ref("settled"), 5*time.Second); err != nil || !w.Answered {
		t.Fatalf("wait = %+v %v", w, err)
	}
	closeWith(t, svc, "settled", harness.HookSettled)
	if r := <-done; r.Outcome != PromptSettled {
		t.Fatalf("settled after the wait = %+v", r)
	}
	// emitted needs a handed choice; an unknown outcome is refused.
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("x")}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{ref("x"), harness.HookEmitted}); CodeOf(err) != Conflict {
		t.Fatalf("emitted without a choice: %v", err)
	}
	if _, err := svc.ClosePrompt(ctx, Agent, PromptClose{ref("x"), "done"}); CodeOf(err) != InvalidArgument {
		t.Fatalf("bad outcome: %v", err)
	}
}

// A Codex-like form: a required and an optional field, submit, decline, cancel.
func TestFormPromptThroughTheOwnerPath(t *testing.T) {
	t.Parallel()
	f := &promptFake{convFake: convFake{src: &convSource{}}, release: make(chan struct{})}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: json.RawMessage(`{"path":"/t"}`)}); err != nil {
		t.Fatal(err)
	}
	list, _, _ := store.Agents(ctx, false)
	var handle string
	for _, a := range list {
		if a.Originator == "conv:s1" {
			handle = a.Handle
		}
	}
	form := harness.Prompt{ID: "req-7", Kind: harness.QuestionPrompt, Title: "Deploy settings", Questions: []harness.PromptQuestion{
		{Text: "Region?", Options: []harness.PromptLabel{{Label: "eu"}, {Label: "us"}}},
		{Text: "Note", Options: []harness.PromptLabel{}, Other: true, Optional: true, Secret: true},
	}, Actions: []harness.PromptOption{{ID: "accept", Label: "Submit", Kind: harness.ActionSubmit},
		{ID: "decline", Label: "Decline", Kind: harness.ActionDecline}, {ID: "cancel", Label: "Cancel", Kind: harness.ActionCancel}}}
	sink := &promptSink{b: &svc.prompts, originator: "conv:s1"}
	for i, c := range []struct {
		choice harness.PromptChoice
		ok     bool
	}{
		{harness.PromptChoice{Action: "accept", Answers: []harness.PromptAnswer{{Labels: []string{"eu"}}, {}}}, true},
		{harness.PromptChoice{Action: "decline"}, true},
		{harness.PromptChoice{Action: "cancel"}, true},
		{harness.PromptChoice{Action: "accept", Answers: []harness.PromptAnswer{{}, {Text: "x"}}}, false},
		{harness.PromptChoice{Answers: []harness.PromptAnswer{{Labels: []string{"eu"}}, {}}}, false},
		{harness.PromptChoice{Action: "decline", Answers: []harness.PromptAnswer{{Labels: []string{"eu"}}, {}}}, false},
	} {
		sink.Open(form)
		if op, _ := svc.prompts.get("conv:s1", "req-7"); op.p.Questions[0].Secret || !op.p.Questions[1].Secret {
			t.Fatalf("secret not kept: %+v", op.p.Questions)
		}
		r, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "req-7", Choice: c.choice})
		if c.ok != (err == nil && r.Outcome == PromptAnswered) {
			t.Fatalf("case %d: %+v %v", i, r, err)
		}
		if _, open := svc.prompts.get("conv:s1", "req-7"); c.ok == open {
			t.Fatalf("case %d: open %v", i, open)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answered) != 3 || f.answered[0].Action != "accept" || len(f.answered[0].Answers) != 2 || f.answered[1].Action != "decline" ||
		f.answered[2].Action != "cancel" {
		t.Fatalf("the plugin got %+v", f.answered)
	}
}

// Also when no other removal pruned the evidence since.
func TestClosedEvidenceExpires(t *testing.T) {
	t.Parallel()
	svc, handle := promptSession(t)
	ctx := context.Background()
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:s1", Prompt: permissionPrompt("p1")}); err != nil {
		t.Fatal(err)
	}
	closeWith(t, svc, "p1", harness.HookSettled)
	svc.prompts.mu.Lock()
	c := svc.prompts.closed["conv:s1/p1"]
	c.at = time.Now().Add(-closedKeep - time.Second)
	svc.prompts.closed["conv:s1/p1"] = c
	svc.prompts.mu.Unlock()
	if _, err := svc.AnswerPrompt(ctx, Owner, PromptAnswerRequest{Handle: handle, PromptID: "p1", Choice: harness.PromptChoice{Option: "allow"}}); CodeOf(err) != NotFound {
		t.Fatalf("old evidence counted: %v", err)
	}
}

func TestChoiceLine(t *testing.T) {
	t.Parallel()
	c := harness.PromptChoice{Action: "accept", Answers: []harness.PromptAnswer{{Labels: []string{"Cheese", "Basil"}}, {Text: "secret"}, {}, {Labels: []string{""}}}}
	if got := choiceLine(c); got != `action "accept" [["Cheese" "Basil"]; text(6 bytes); omitted; omitted]` {
		t.Fatalf("choiceLine = %s", got)
	}
	if got := choiceLine(harness.PromptChoice{Action: "decline"}); got != `action "decline"` {
		t.Fatalf("choiceLine = %s", got)
	}
}
