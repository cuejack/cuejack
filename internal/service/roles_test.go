package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// linkFake is the conv pull plugin that also finds continuations in a
// table the test writes (parent native id -> child native id), reads
// conversations, and opens prompts. It records the native session of every
// conversation read.
type linkFake struct {
	convFake
	mu    *sync.Mutex
	links map[string]string
	reads *[]string
}

func newLinkFake() linkFake {
	return linkFake{convFake: convFake{src: &convSource{}}, mu: &sync.Mutex{}, links: map[string]string{}, reads: &[]string{}}
}

func (f linkFake) ContinuedFrom(_ context.Context, child harness.Target) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(string(child.Address), "unreadable") {
		return "", false, nil
	}
	parent := ""
	for p, c := range f.links {
		if c == child.Native {
			if parent != "" {
				return "", false, nil
			}
			parent = p
		}
	}
	return parent, parent != "", nil
}

func (f linkFake) link(parent, child string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links[parent] = child
}

func (f linkFake) Tail(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	f.mu.Lock()
	*f.reads = append(*f.reads, t.Native+" "+string(t.Address))
	f.mu.Unlock()
	return f.convFake.Tail(ctx, t, q)
}

func (linkFake) RunPromptHook(context.Context, harness.HookIO, harness.PromptLink) error { return nil }

func register(t *testing.T, svc *Service, session, waiter string) (Liveness, error) {
	t.Helper()
	native := strings.TrimPrefix(session, "conv:")
	return svc.RegisterWaiter(context.Background(), Agent, WaiterRequest{Originator: session, Waiter: waiter,
		Address: json.RawMessage(`{"path":"/p/` + native + `.jsonl"}`)})
}

// A chain binds C to A's role.
func TestRoleBindingFollowsContinuation(t *testing.T) {
	t.Parallel()
	f := newLinkFake()
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if l, err := register(t, svc, "conv:a", "wa"); err != nil || l.Originator != "conv:a" {
		t.Fatal(l, err)
	}
	agents, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(agents) != 1 {
		t.Fatal(agents, err)
	}
	handle := agents[0].Handle
	sender, err := svc.sender(ctx, "conv:a")
	if err != nil || sender.Handle != handle {
		t.Fatal(sender, err)
	}

	f.link("a", "b")
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:a" || !l.Live {
		t.Fatal(l, err)
	}
	if role, err := svc.ResolveCaller(ctx, "conv:b"); err != nil || role != "conv:a" {
		t.Fatal(role, err)
	}
	if l, err := svc.Liveness(ctx, Agent, "conv:a"); err != nil || !l.Live {
		t.Fatal(l, err)
	}
	// The first session's call and registration are refused, with the pointer.
	if _, err := svc.ResolveCaller(ctx, "conv:a"); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "continued in session b") {
		t.Fatal(err)
	}
	if _, err := register(t, svc, "conv:a", "wa2"); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	// Its stale waiter gets the existing conflict.
	if _, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wa"}, 0); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
	if _, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wb"}, 0); err != nil {
		t.Fatal(err)
	}
	// The prompt hook of B opens under the role.
	if out, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:b", Prompt: permissionPrompt("p1")}); err != nil || out.Originator != "conv:a" {
		t.Fatal(out, err)
	}
	if _, err := svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: "conv:a", Prompt: permissionPrompt("p2")}); CodeOf(err) != PermissionDenied {
		t.Fatal("the retired session opened a prompt", err)
	}
	// The roster keeps the role's handle, now naming B; federation and local
	// sends name the same sender.
	if agents, _ := store.AgentsOf(ctx, "conv:a"); len(agents) != 1 || agents[0].Handle != handle {
		t.Fatal(agents)
	}
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || !slices.ContainsFunc(list.Agents, func(v AgentView) bool { return v.Handle == handle && v.NativeKey == "b" && v.Originator == "conv:a" }) {
		t.Fatal(list.Agents, err)
	}
	if sender, err := svc.sender(ctx, "conv:a"); err != nil || sender.Handle != handle || sender.Originator != "conv:a" {
		t.Fatal(sender, err)
	}
	if _, native, ok := svc.nativeOf(ctx, "conv:a"); !ok || native != "b" {
		t.Fatal(native, ok)
	}
	// The open conversation view of the handle reads B's record.
	readConv(t, svc, ConversationRequest{Handle: handle, Epoch: "e"})
	if reads := *f.reads; len(reads) == 0 || reads[len(reads)-1] != `b {"path":"/p/b.jsonl"}` {
		t.Fatal(reads)
	}

	// A -> B -> C: C serves A's role; B is refused with the pointer to C.
	f.link("b", "c")
	if l, err := register(t, svc, "conv:c", "wc"); err != nil || l.Originator != "conv:a" {
		t.Fatal(l, err)
	}
	for _, retired := range []string{"conv:a", "conv:b"} {
		if _, err := svc.ResolveCaller(ctx, retired); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "continued in session c") {
			t.Fatal(retired, err)
		}
	}
	if _, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "conv:a", Waiter: "wb"}, 0); CodeOf(err) != Conflict {
		t.Fatal(err)
	}
	if agents, _ := store.AgentsOf(ctx, "conv:a"); len(agents) != 1 || agents[0].Handle != handle {
		t.Fatal(agents)
	}
	if _, native, _ := svc.nativeOf(ctx, "conv:a"); native != "c" {
		t.Fatal(native)
	}
}

func TestRoleBindingNeedsAVerifiedLink(t *testing.T) {
	t.Parallel()
	f := newLinkFake()
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	// Missing, wrong and unreadable links: the session is its own role.
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:b" {
		t.Fatal(l, err)
	}
	f.link("a", "other")
	if l, err := register(t, svc, "conv:c", "wc"); err != nil || l.Originator != "conv:c" {
		t.Fatal(l, err)
	}
	f.link("a", "u")
	if l, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "conv:u", Waiter: "wu",
		Address: json.RawMessage(`{"path":"/p/unreadable"}`)}); err != nil || l.Originator != "conv:u" {
		t.Fatal(l, err)
	}
	// A marker found after the first registration: B registered as its own
	// role, so it is never linked; offer/claim stays.
	f.link("a", "b")
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:b" {
		t.Fatal(l, err)
	}
	if b, _ := store.SessionRole(ctx, "conv:b"); b.State != "" {
		t.Fatal(b)
	}
	// Two parents naming one child: no link.
	f.link("a", "d")
	f.link("x", "d")
	if l, err := register(t, svc, "conv:d", "wd"); err != nil || l.Originator != "conv:d" {
		t.Fatal(l, err)
	}
}

// The Claude Mod tells a retired session's refusal from other refusals by its
// first words; both sides use the same text.
func TestContinuedRefusalMatchesTheMod(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../integrations/claude-code/plugin/hooks/logic.js")
	if err != nil || !strings.Contains(string(b), "export const CONTINUED_REFUSAL = '"+continuedRefusal+"'") {
		t.Fatal("logic.js does not match continuedRefusal", err)
	}
}

// A re-registration of A that is overtaken, while it prepares, by the link A ->
// B.
type barrierFake struct {
	linkFake
	enter, release chan struct{}
	armed          *bool
}

func (f barrierFake) CheckAddress(a json.RawMessage) error {
	if *f.armed && strings.Contains(string(a), "/p/a.jsonl") {
		*f.armed = false
		close(f.enter)
		<-f.release
	}
	return f.linkFake.CheckAddress(a)
}

func TestRoleBindingRetiredRegistrationRace(t *testing.T) {
	t.Parallel()
	armed := false
	f := barrierFake{linkFake: newLinkFake(), enter: make(chan struct{}), release: make(chan struct{}), armed: &armed}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	f.link("a", "b")
	armed = true
	done := make(chan error, 1)
	go func() { _, err := register(t, svc, "conv:a", "wa2"); done <- err }()
	<-f.enter
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	close(f.release)
	if err := <-done; CodeOf(err) != PermissionDenied {
		t.Fatal("the overtaken registration was not refused", err)
	}
	must(t, store.CheckWaiter(ctx, "conv:a", "wb"), nil)
	if agents, _ := store.AgentsOf(ctx, "conv:a"); len(agents) != 1 {
		t.Fatal(agents)
	}
}

// A live conversation read that started under A, then the link A -> B.
type viewFake struct {
	linkFake
	first, next chan struct{}
	started     *bool
}

func (f viewFake) After(ctx context.Context, tgt harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	if !*f.started {
		*f.started = true
		close(f.first)
		<-f.next
	}
	if !strings.Contains(string(tgt.Address), "/p/"+tgt.Native+".jsonl") {
		return harness.ConversationPage{Unavailable: "native/address mismatch: " + tgt.Native + " " + string(tgt.Address)}, nil
	}
	return f.convFake.After(ctx, tgt, q)
}

func TestRoleBindingOpenViewFollows(t *testing.T) {
	t.Parallel()
	started := false
	f := viewFake{linkFake: newLinkFake(), first: make(chan struct{}), next: make(chan struct{}), started: &started}
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	agents, _ := store.AgentsOf(ctx, "conv:a")
	h := agents[0].Handle
	initial, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: h})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		c   Conversation
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, err := svc.Conversation(ctx, Owner, ConversationRequest{Handle: h, After: initial.After, Wait: time.Second})
		done <- result{c, err}
	}()
	<-f.first
	f.link("a", "b")
	if _, err := register(t, svc, "conv:b", "wb"); err != nil {
		t.Fatal(err)
	}
	close(f.next)
	got := <-done
	if got.err != nil || got.c.Unavailable != "" || !got.c.Reset {
		t.Fatalf("the live view did not follow the binding: %+v %v", got.c, got.err)
	}
	if reads := *f.reads; reads[len(reads)-1] != `b {"path":"/p/b.jsonl"}` {
		t.Fatal(reads)
	}
}

func TestCheckCallerNeedsTheFirstRegistration(t *testing.T) {
	t.Parallel()
	f := newLinkFake()
	svc, store := openRoster(t, f)
	ctx := context.Background()
	refused := func(who, want string) {
		t.Helper()
		var e *Error
		if err := svc.CheckCaller(ctx, who); !errors.As(err, &e) || e.Code != InvalidArgument || !strings.Contains(e.Message, want) {
			t.Fatalf("%s: %v", who, err)
		}
	}
	for _, who := range []string{"me", "link:x", "joined:h"} {
		if err := svc.CheckCaller(ctx, who); err != nil {
			t.Fatal(who, err)
		}
	}
	refused("conv:a", "it can be used only after that session registered")
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckCaller(ctx, "conv:a"); err != nil {
		t.Fatal(err)
	}
	// B continues A: before B registers, B's key is refused; B's first
	// registration links it, and its key then points to the role.
	f.link("a", "b")
	refused("conv:b", "only after that session registered")
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:a" {
		t.Fatal(l, err)
	}
	refused("conv:b", `serves the role "conv:a"`)
	// C registered as its own role and is accepted; a marker found later never
	// links it, so accepted work stays under its role.
	if _, err := register(t, svc, "conv:c", "wc"); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckCaller(ctx, "conv:c"); err != nil {
		t.Fatal(err)
	}
	f.link("b", "c")
	if l, err := register(t, svc, "conv:c", "wc2"); err != nil || l.Originator != "conv:c" {
		t.Fatal(l, err)
	}
	if b, _ := store.SessionRole(ctx, "conv:c"); b.State != "" {
		t.Fatal(b)
	}
}

// A joined session names its handle as the originator, as `cuejack schedule
// create --originator HANDLE` did.
func TestScheduleOfAJoinedSessionNeedsItsOriginator(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, hookFake{})
	svc.SetClock(func() time.Time { return s0 })
	ctx := context.Background()
	j := join(t, svc, "c1")
	err := svc.CheckCaller(ctx, j.Handle)
	if CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), `Its originator is "`+j.Originator+`"`) {
		t.Fatalf("handle %s as the originator: %v", j.Handle, err)
	}
	if err := svc.CheckCaller(ctx, j.Originator); err != nil {
		t.Fatal(err)
	}
	// A plugin session's handle: the refusal names the role its roster
	// entry records, not a value built from the handle.
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "hooked:s1", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	mine, _ := store.AgentsOf(ctx, "hooked:s1")
	if len(mine) != 1 {
		t.Fatal(mine)
	}
	err = svc.CheckCaller(ctx, mine[0].Handle)
	if CodeOf(err) != InvalidArgument || !strings.HasSuffix(err.Error(), `Its originator is "hooked:s1": give that`) {
		t.Fatalf("plugin handle %s: %v", mine[0].Handle, err)
	}
	// An executor's handle has no originator: a plain refusal.
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: j.Originator, Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}); err != nil {
		t.Fatal(err)
	}
	roster, _, err := store.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	executors := 0
	for _, a := range roster {
		if a.Kind != task.KindExecutor {
			continue
		}
		executors++
		if err := svc.CheckCaller(ctx, a.Handle); CodeOf(err) != InvalidArgument || !strings.HasSuffix(err.Error(), `: "`+a.Handle+`" is a handle, not an originator`) {
			t.Fatalf("executor handle %s: %v", a.Handle, err)
		}
	}
	if executors != 1 {
		t.Fatal(roster)
	}
	v, err := svc.CreateSchedule(ctx, Agent, ScheduleRequest{Name: "nightly", Originator: j.Originator, Cron: "0 3 * * *", Zone: "UTC",
		Delegate: &ScheduleTemplate{Profile: "fake", Brief: "run the gate", Cwd: t.TempDir(), Worktree: new(bool)}})
	if err != nil || v.Route != j.Originator {
		t.Fatalf("%+v %v", v, err)
	}
	if err := svc.EvaluateSchedules(ctx, s0.Add(18*time.Hour)); err != nil {
		t.Fatal(err)
	}
	o := occurrences(t, svc, v.ID)
	if len(o) != 1 || o[0].TaskID == "" {
		t.Fatal(o)
	}
	session := WithJoined(ctx, BindRequest{Handle: j.Handle, Connection: "c1"})
	tk, err := svc.Task(session, Agent, o[0].TaskID, TaskQuery{Originator: j.Originator})
	if err != nil {
		t.Fatal("the session cannot read its run:", err)
	}
	finish(t, store, tk.Task, "succeeded")
	n, err := svc.Notices(session, Agent, NoticesRequest{Originator: j.Originator})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range n.Notices {
		if x.TaskID == tk.ID && x.Outcome == "succeeded" {
			return
		}
	}
	t.Fatalf("no result notice of %s: %+v", tk.ID, n.Notices)
}

// The agent's digest read is an identity entry: a linked session names its
// own key and reads its role's digest; the retired session reads nothing.
func TestDigestReadResolvesTheCallersRole(t *testing.T) {
	t.Parallel()
	f := newLinkFake()
	svc, store := openRoster(t, f)
	ctx := context.Background()
	if _, err := register(t, svc, "conv:a", "wa"); err != nil {
		t.Fatal(err)
	}
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "conv:a", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	ses := started(t, store, tk)
	ses.add(task.Observation{Kind: task.ObsReport, AttemptID: ses.att, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "Done."}},
		task.Observation{Kind: task.ObsTurnEnd})
	f.link("a", "b")
	if l, err := register(t, svc, "conv:b", "wb"); err != nil || l.Originator != "conv:a" {
		t.Fatal(l, err)
	}
	d, err := store.BeginDigest(ctx, "conv:a", "conv", task.DigestOptions{Fit: func(n []task.Notice) int { return len(n) }})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	if v, err := svc.Digest(ctx, Agent, "conv:b", d.ID); err != nil || v.Originator != "conv:a" || len(v.Items) == 0 {
		t.Fatal(v, err)
	}
	if _, err := svc.Digest(ctx, Agent, "conv:a", d.ID); CodeOf(err) != PermissionDenied {
		t.Fatal("the retired session read its role's digest", err)
	}
	if _, err := svc.Digest(ctx, Agent, "conv:c", d.ID); CodeOf(err) != NotFound {
		t.Fatal("another session read the digest", err)
	}
}

// The session of a command's shell: its role while it runs, a refusal once it
// continued or ended, since a shell can outlive its session, and nobody for one
// that Cuejack does not know.
func TestCallerIsTheSessionOfAShell(t *testing.T) {
	t.Parallel()
	f := newLinkFake()
	svc, store := openRoster(t, f)
	ctx := context.Background()
	f.link("a", "b")
	for _, id := range []string{"a", "b", "c"} {
		if _, err := register(t, svc, "conv:"+id, "w"+id); err != nil {
			t.Fatal(err)
		}
	}
	mine, err := store.AgentsOf(ctx, "conv:a")
	if err != nil || len(mine) != 1 {
		t.Fatal(mine, err)
	}
	if err := store.SetAgentName(ctx, mine[0].Handle, "planner", task.NameUser); err != nil {
		t.Fatal(err)
	}
	for session, want := range map[string]Caller{
		"conv:b":       {Originator: "conv:a", Handle: mine[0].Handle, Name: "planner"},
		"conv:unknown": {},
	} {
		if got, err := svc.Caller(ctx, Agent, session); err != nil || got != want {
			t.Fatalf("%s: %+v %v, want %+v", session, got, err, want)
		}
	}
	if _, err := svc.Caller(ctx, Agent, "conv:a"); CodeOf(err) != PermissionDenied || !strings.Contains(err.Error(), "continued in session b") {
		t.Fatal(err)
	}
	if got, err := svc.Caller(ctx, Agent, "conv:c"); err != nil || got.Originator != "conv:c" {
		t.Fatal(got, err)
	}
	if out, err := svc.ReleaseWaiter(ctx, Agent, WaiterRequest{Originator: "conv:c", Waiter: "wc"}); err != nil || !out["released"] {
		t.Fatal(out, err)
	}
	if got, err := svc.Caller(ctx, Agent, "conv:c"); CodeOf(err) != Conflict || !strings.Contains(err.Error(), `"conv:c", ended; give --owner or --originator`) {
		t.Fatal(got, err)
	}
}
