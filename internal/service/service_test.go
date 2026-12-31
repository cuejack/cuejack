package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

var fixtureProfile = host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
	Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}

// openFresh opens a copy of a fresh ledger with task.Open.
func openFresh(t *testing.T) *task.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func open(t *testing.T) (*Service, *task.Store) {
	t.Helper()
	s := openFresh(t)
	plugins, err := newRegistry(stubPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	return New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins), s
}

// stubPlugin is a pull plugin that accepts addresses holding "ok".
type stubPlugin struct{}

func (stubPlugin) Name() string       { return "stub" }
func (stubPlugin) Kind() harness.Kind { return harness.Pull }
func (stubPlugin) CheckAddress(a json.RawMessage) error {
	if !strings.Contains(string(a), `"ok"`) {
		return fmt.Errorf("stub addresses hold ok")
	}
	return nil
}

// delegate runs without a worktree: these tests cover authority and views.
func delegate(t *testing.T, svc *Service, who, key string) Task {
	t.Helper()
	out, err := svc.Delegate(context.Background(), Agent, DelegateRequest{Originator: who, Key: key, Profile: "fake", Brief: "fixture", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// askApproval puts a pending approval for the task into the ledger, as the
// executor driver would after importing a host journal.
func askApproval(t *testing.T, s *task.Store, tk Task) string {
	t.Helper()
	ctx := context.Background()
	c, _ := s.Context(ctx, tk.ContextID)
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"},
		{"optionId": "always", "kind": "allow_always"}, {"optionId": "never", "kind": "reject_always"},
		{"optionId": "unknown"}, {"optionId": "reject", "kind": "reject_once"}})
	err = s.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", ToolCall: json.RawMessage(`{"kind":"execute"}`), Options: options}}})
	if err != nil {
		t.Fatal(err)
	}
	// Read by the task's id: the approval may be past the list's first page.
	r, err := s.MemberRequestsOf(ctx, []string{tk.ID})
	if err != nil || len(r.Approvals) == 0 {
		t.Fatal("no approval for", tk.ID, err)
	}
	return r.Approvals[0].ID
}

func TestOwnerOnlyOperationsRejectAgents(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "one")
	zero := int64(0)
	ownerOnly := map[string]func(Role) error{
		"settings change": func(r Role) error {
			_, err := svc.UpdateSettings(ctx, r, SettingsPatch{Revision: &zero, NestedDelegation: new(true)})
			return err
		},
		"resolve": func(r Role) error {
			_, err := svc.Resolve(ctx, r, tk.ID, ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "verified"})
			return err
		},
		"events": func(r Role) error {
			_, err := svc.Events(ctx, r, "", 0)
			return err
		},
		"originators": func(r Role) error {
			_, err := svc.Originators(ctx, r, "", "")
			return err
		},
		"release digest": func(r Role) error {
			_, err := svc.ReleaseDigest(ctx, r, "dgt_missing", ReleaseDigestRequest{Reason: "checked"})
			return err
		},
		"create grant": func(r Role) error {
			_, err := svc.CreateGrant(ctx, r, GrantRequest{Name: "probe"})
			return err
		},
		"list grants": func(r Role) error {
			_, err := svc.Grants(ctx, r)
			return err
		},
		"revoke grant": func(r Role) error {
			_, err := svc.RevokeGrant(ctx, r, "grant_missing")
			return err
		},
	}
	for name, op := range ownerOnly {
		for _, role := range []Role{Agent, 0} {
			if err := op(role); CodeOf(err) != PermissionDenied {
				t.Fatalf("%s as %v: %v", name, role, err)
			}
		}
	}
	// Rejection precedes any write.
	if settings, err := store.Settings(ctx); err != nil || settings.Revision != 0 || settings.NestedDelegation {
		t.Fatalf("agent changed settings: %+v %v", settings, err)
	}
	for name, op := range ownerOnly {
		if err := op(Owner); CodeOf(err) == PermissionDenied {
			t.Fatalf("%s denied to owner: %v", name, err)
		}
	}
	// Agent operations remain available to the owner.
	if _, err := svc.Delegate(ctx, Owner, DelegateRequest{Originator: "owner", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Tasks(ctx, 0, TasksQuery{Originator: "o"}); CodeOf(err) != PermissionDenied {
		t.Fatal("unknown role read the ledger", err)
	}
}

// The agent socket sees and acts on its originator's tasks only; the owner
// sees all of them.
func TestOriginatorScoping(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	mine := delegate(t, svc, "me", "k")
	delegate(t, svc, "you", "k")
	if list, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me"}); err != nil || len(list.Tasks) != 1 || list.Tasks[0].ID != mine.ID {
		t.Fatalf("tasks = %+v %v", list, err)
	}
	if list, err := svc.Tasks(ctx, Owner, TasksQuery{}); err != nil || len(list.Tasks) != 2 {
		t.Fatalf("owner tasks = %d %v", len(list.Tasks), err)
	}
	if _, err := svc.Tasks(ctx, Agent, TasksQuery{}); CodeOf(err) != InvalidArgument {
		t.Fatal("an agent listed without an originator", err)
	}
	for name, op := range map[string]func() error{
		"task": func() error { _, err := svc.Task(ctx, Agent, mine.ID, TaskQuery{Originator: "you"}); return err },
		"cancel": func() error {
			_, err := svc.Cancel(ctx, Agent, mine.ID, CancelRequest{Originator: "you", Reason: "r"})
			return err
		},
		"message": func() error {
			_, err := svc.Message(ctx, Agent, mine.ID, MessageRequest{Originator: "you", Text: "t"})
			return err
		},
		"close": func() error {
			_, err := svc.Close(ctx, Agent, mine.ContextID, OriginatorRequest{Originator: "you"})
			return err
		},
		"retry in another's context": func() error {
			_, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "you", Brief: "b", ContextID: mine.ContextID})
			return err
		},
	} {
		if err := op(); CodeOf(err) != NotFound {
			t.Fatalf("%s across originators: %v", name, err)
		}
	}
	// A key minted by the service is returned, so the caller can repeat.
	again, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: mine.Key, Profile: "fake", Brief: "fixture", Cwd: mine.Cwd, Worktree: new(bool)})
	if err != nil || again.ID != mine.ID {
		t.Fatal("repeat with the returned key", err)
	}
	// A profile never restricts: without owner limits any value is accepted
	// here, and the session checks what it offers.
	if c, err := svc.Adjust(ctx, Agent, mine.ContextID, AdjustRequest{Originator: "me", Model: "huge"}); err != nil || c.Adjust.Model != "huge" {
		t.Fatal("adjust without owner limits", c, err)
	}
	// A steer to a task whose brief has not run is queued, saying why.
	if m, err := svc.Message(ctx, Agent, mine.ID, MessageRequest{Originator: "me", Text: "t", Delivery: "steer"}); err != nil ||
		m.Delivery != task.DeliveryQueue || !strings.Contains(m.DeliveryNote, "goes with its brief in its first turn") {
		t.Fatal("steer on a busy task", m, err)
	}
	if _, err := svc.Close(ctx, Agent, mine.ContextID, OriginatorRequest{Originator: "me"}); CodeOf(err) != Conflict {
		t.Fatal("close with an active task", err)
	}
}

func TestApprovalHumanAuthorityComesFromRole(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	id := askApproval(t, store, tk)
	if _, err := svc.Decide(ctx, Agent, id, DecideRequest{Option: "allow", Reason: "r"}); CodeOf(err) != InvalidArgument {
		t.Fatal("agent decision without an originator", err)
	}
	if _, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "o", Escalate: true, Reason: "for a human"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "o", Option: "allow", Reason: "r"}); CodeOf(err) != PermissionDenied {
		t.Fatal("agent decided an escalated approval", err)
	}
	if _, err := svc.Decide(ctx, Owner, id, DecideRequest{Escalate: true, Reason: "r"}); CodeOf(err) != InvalidArgument {
		t.Fatal("the owner escalated", err)
	}
	// The owner role alone makes the decision human; an originator field is ignored.
	// It may pick a persistent option.
	out, err := svc.Decide(ctx, Owner, id, DecideRequest{Originator: "someone", Option: "always", Reason: "human"})
	if err != nil || out.DecidedBy != "owner" || out.Decision != "always" {
		t.Fatalf("owner decision = %+v %v", out, err)
	}
}

// An agent picks only one-time options; its view marks
// the others ownerOnly, and the owner's view is the executor's verbatim.
func TestAgentDecisionsAreOneTimeOnly(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	id := askApproval(t, store, delegate(t, svc, "o", "k"))
	for _, option := range []string{"always", "never", "unknown"} {
		_, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "o", Option: option, Reason: "r"})
		var se *Error
		if !errors.As(err, &se) || se.Code != PermissionDenied || !strings.Contains(se.Message, "owner-only") {
			t.Fatalf("agent picked %s: %v", option, err)
		}
	}
	agent, err := svc.Approval(ctx, Agent, "o", id)
	if err != nil {
		t.Fatal(err)
	}
	var options []map[string]any
	if err := json.Unmarshal(agent.Options, &options); err != nil || len(options) != 5 {
		t.Fatalf("agent options = %s %v", agent.Options, err)
	}
	for _, o := range options {
		want := o["optionId"] != "allow" && o["optionId"] != "reject"
		if (o["ownerOnly"] == true) != want {
			t.Fatalf("option %v: ownerOnly should be %v", o, want)
		}
	}
	owner, err := svc.Approval(ctx, Owner, "", id)
	if err != nil || strings.Contains(string(owner.Options), "ownerOnly") {
		t.Fatalf("owner options = %s %v", owner.Options, err)
	}
	out, err := svc.Decide(ctx, Agent, id, DecideRequest{Originator: "o", Option: "reject", Reason: "r"})
	if err != nil || out.Decision != "reject" || out.DecidedBy != "agent" {
		t.Fatalf("one-time decision = %+v %v", out, err)
	}
}

func TestErrorCodes(t *testing.T) {
	t.Parallel()
	m := messages{invalid: "specific invalid"}
	for _, test := range []struct {
		err     error
		code    Code
		message string
	}{
		{task.ErrInvalid, InvalidArgument, "specific invalid"},
		{task.ErrNotFound, NotFound, "not found"},
		{task.ErrConflict, Conflict, "request conflicts with current state; read it again before retrying"},
		{task.ErrDenied, PermissionDenied, "permission denied"},
		{task.ErrBusy, Conflict, ""},
		{context.Canceled, Unavailable, ""},
		{errors.New("sqlite: disk I/O error at /private/path"), Internal, "internal service error"},
	} {
		err := translate(test.err, m)
		var e *Error
		if !errors.As(err, &e) || e.Code != test.code || (test.message != "" && e.Message != test.message) {
			t.Fatalf("%v -> %v", test.err, err)
		}
	}
	if translate(nil, m) != nil || CodeOf(errors.New("plain")) != Internal {
		t.Fatal("nil or plain error")
	}
}

// Agent-socket output never carries a session's originator binding:
// views are scoped to the caller and omit the field; the owner sees it.
func TestAgentViewsOmitOriginatorBindings(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	me, you := "codex:thread-ME-0001", "claude:session-YOU-0002"
	mine, theirs := delegate(t, svc, me, "k"), delegate(t, svc, you, "k")
	myApproval, theirApproval := askApproval(t, store, mine), askApproval(t, store, theirs)
	var outputs []any
	add := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, v)
	}
	add(svc.Tasks(ctx, Agent, TasksQuery{Originator: me}))
	add(svc.Task(ctx, Agent, mine.ID, TaskQuery{Originator: me}))
	add(svc.Approvals(ctx, Agent, me, "", true))
	add(svc.Approval(ctx, Agent, me, myApproval))
	add(svc.Notices(ctx, Agent, NoticesRequest{Originator: me}))
	add(svc.Delegate(ctx, Agent, DelegateRequest{Originator: me, Brief: "more", ContextID: mine.ContextID, ReferenceTaskIDs: []string{mine.ID}}))
	add(svc.Decide(ctx, Agent, myApproval, DecideRequest{Originator: me, Option: "allow", Reason: "ok"}))
	add(svc.Cancel(ctx, Agent, mine.ID, CancelRequest{Originator: me, Reason: "stop"}))
	for _, v := range outputs {
		b, _ := json.Marshal(v)
		for _, leak := range []string{you, me, `"originator"`, "threadId", "thread-", "session-"} {
			if strings.Contains(string(b), leak) {
				t.Fatalf("agent output contains %q: %s", leak, b)
			}
		}
	}
	// Another session's records stay unreachable from the agent socket.
	if _, err := svc.Approval(ctx, Agent, me, theirApproval); CodeOf(err) != NotFound {
		t.Fatal("read another originator's approval", err)
	}
	all, err := svc.Tasks(ctx, Owner, TasksQuery{All: true})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(all)
	if !strings.Contains(string(b), me) || !strings.Contains(string(b), you) {
		t.Fatalf("owner view lacks bindings: %s", b)
	}
	if a, _ := svc.Approval(ctx, Owner, "", theirApproval); a.Originator != you {
		t.Fatal("owner approval view lacks its originator")
	}
}

// An earlier attempt's late report is readable in full on its attempt, while
// the task stays with its current attempt; the task's own report
// is not repeated on its attempt.
func TestAttemptReportsAreReadable(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "o", "k")
	c, _ := s.Context(ctx, tk.ContextID)
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	compose := func(task.Framing) string { return "b" }
	a, _ := s.NextAttempt(ctx, c.SessionID, compose)
	if err := s.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsTurnEnd, Turn: 1}, {Kind: task.ObsIdle, AttemptID: a.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "o", Text: "go on"}); err != nil {
		t.Fatal(err)
	}
	b, _ := s.NextAttempt(ctx, c.SessionID, compose)
	late := &task.ObservedReport{Outcome: "succeeded", Summary: "late but complete", Branch: "fix/x", Commits: []string{"c1"},
		Checks: []string{"make test"}, Questions: []string{"ship?"}, Late: true}
	if err := s.Import(ctx, c.SessionID, 3, 5, []task.Observation{{Kind: task.ObsPrompt, AttemptID: b.ID, Turn: 2},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: late}}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o"})
	if err != nil {
		t.Fatal(err)
	}
	if d.State != task.Working || d.AttemptID != b.ID || d.Report != nil {
		t.Fatalf("the late report changed the task: %+v", d.Task)
	}
	r := d.Attempts[0].Report
	if r == nil || r.Summary != "late but complete" || r.Branch != "fix/x" || r.Commits[0] != "c1" || r.Checks[0] != "make test" || r.Questions[0] != "ship?" || !r.Late {
		t.Fatalf("attempt report = %+v", r)
	}
	if d.Attempts[1].Report != nil {
		t.Fatal("the current attempt shows another's report")
	}
	// The task's own report shows once, on the task.
	if err := s.Import(ctx, c.SessionID, 5, 6, []task.Observation{{Kind: task.ObsReport, AttemptID: b.ID,
		Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}}); err != nil {
		t.Fatal(err)
	}
	if d, err = svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "o"}); err != nil || d.Report == nil || d.Report.AttemptID != b.ID ||
		d.Attempts[1].Report != nil || d.Attempts[0].Report == nil {
		t.Fatalf("task = %+v %+v %v", d.Report, d.Attempts, err)
	}
}

// Lists page with opaque cursors past 100 entries. The default task view is
// open tasks; all includes the rest. 101 tasks are the fewest that cross
// the page of 100.
func TestListsPageWithCursors(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	var ids []string
	const n = 101
	for i := range n {
		ids = append(ids, delegate(t, svc, "me", fmt.Sprintf("k%d", i)).ID)
	}
	delegate(t, svc, "you", "theirs")
	pages := func(q TasksQuery) (got []string, n int) {
		t.Helper()
		for {
			page, err := svc.Tasks(ctx, Agent, q)
			if err != nil {
				t.Fatal(err)
			}
			n++
			for _, tk := range page.Tasks {
				got = append(got, tk.ID)
			}
			if page.NextCursor == "" {
				return got, n
			}
			if size := cmp.Or(q.Limit, 100); len(page.Tasks) != size {
				t.Fatalf("a page of %d before the last, want %d", len(page.Tasks), size)
			}
			q.Cursor = page.NextCursor
		}
	}
	if got, p := pages(TasksQuery{Originator: "me"}); !slices.Equal(got, ids) || p != 2 {
		t.Fatalf("%d pages, %d tasks", p, len(got))
	}
	// A canceled task without a report leaves the default view, not all.
	if _, err := svc.Cancel(ctx, Agent, ids[0], CancelRequest{Originator: "me", Reason: "r"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := pages(TasksQuery{Originator: "me"}); len(got) != n-1 || slices.Contains(got, ids[0]) {
		t.Fatalf("open view has %d tasks", len(got))
	}
	// all lists newest first; a task created between pages does not move the
	// pages that follow.
	allFirst, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me", All: true})
	if err != nil || len(allFirst.Tasks) != 100 || allFirst.Tasks[0].ID != ids[n-1] || allFirst.Tasks[99].ID != ids[n-100] {
		t.Fatalf("first page of all = %d tasks %v", len(allFirst.Tasks), err)
	}
	later := delegate(t, svc, "me", "later")
	rest, _ := pages(TasksQuery{Originator: "me", All: true, Cursor: allFirst.NextCursor})
	want := slices.Clone(ids[:n-100])
	slices.Reverse(want)
	if !slices.Equal(rest, want) {
		t.Fatalf("the pages after the first = %d tasks", len(rest))
	}
	if got, _ := pages(TasksQuery{Originator: "me", All: true}); len(got) != n+1 || got[0] != later.ID || got[n] != ids[0] {
		t.Fatalf("all has %d tasks", len(got))
	}
	// A smaller page pages the same tasks; a limit past 100 or
	// with the branches view is refused.
	if got, p := pages(TasksQuery{Originator: "me", All: true, Limit: 20}); len(got) != n+1 || got[0] != later.ID || p != (n+1+19)/20 {
		t.Fatalf("all in pages of 20: %d pages, %d tasks", p, len(got))
	}
	for _, q := range []TasksQuery{{Originator: "me", Limit: 101}, {Originator: "me", Limit: -1}, {Originator: "me", View: ViewBranches, Limit: 20}} {
		if _, err := svc.Tasks(ctx, Agent, q); CodeOf(err) != InvalidArgument {
			t.Fatalf("limit %d view %q: %v", q.Limit, q.View, err)
		}
	}
	// A cursor of one view is refused by the other.
	if _, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me", Cursor: allFirst.NextCursor}); CodeOf(err) != InvalidArgument {
		t.Fatalf("an all cursor in the open view: %v", err)
	}
	for _, bad := range []string{"x", "t-1", "a5", "t"} {
		if _, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me", Cursor: bad}); CodeOf(err) != InvalidArgument {
			t.Fatalf("cursor %q: %v", bad, err)
		}
	}

	// 101 approvals in one turn page the same way.
	tk := delegate(t, svc, "me", "asks")
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow"}})
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}
	for i := range 101 {
		obs = append(obs, task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: fmt.Sprintf("apr_%d", i), Options: options}})
	}
	if err := store.Import(ctx, c.SessionID, 0, int64(len(obs)), obs); err != nil {
		t.Fatal(err)
	}
	first, err := svc.Approvals(ctx, Agent, "me", "", false)
	if err != nil || len(first.Approvals) != 100 || first.NextCursor == "" {
		t.Fatalf("first page: %d %q %v", len(first.Approvals), first.NextCursor, err)
	}
	second, err := svc.Approvals(ctx, Agent, "me", first.NextCursor, false)
	if err != nil || len(second.Approvals) != 1 || second.NextCursor != "" || second.Approvals[0].ID == first.Approvals[99].ID {
		t.Fatalf("second page: %+v %v", second, err)
	}
	if _, err := svc.Approvals(ctx, Agent, "me", "t5", false); CodeOf(err) != InvalidArgument {
		t.Fatal("a task cursor paged approvals", err)
	}
}

// Without a key, the service answers an identical delegate or message of the
// same originator within KeylessWindow with the original, marked; a key of the
// caller's own is always new work.
func TestKeylessRequestsAreDeduplicated(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	work := t.TempDir()
	in := DelegateRequest{Originator: "me", Profile: "fake", Brief: "once", Cwd: work, Worktree: new(bool)}
	first, err := svc.Delegate(ctx, Agent, in)
	if err != nil || first.Deduplicated || first.Key == "" {
		t.Fatal(first, err)
	}
	again, err := svc.Delegate(ctx, Agent, in)
	if err != nil || !again.Deduplicated || again.ID != first.ID || again.Key != first.Key {
		t.Fatalf("lost reply repeated: %+v %v", again, err)
	}
	in.Key = "new-key"
	if other, err := svc.Delegate(ctx, Agent, in); err != nil || other.Deduplicated || other.ID == first.ID {
		t.Fatalf("an explicit new key: %+v %v", other, err)
	}
	m := MessageRequest{Originator: "me", Text: "more"}
	sent, err := svc.Message(ctx, Agent, first.ID, m)
	if err != nil || sent.Deduplicated || sent.Key == "" {
		t.Fatal(sent, err)
	}
	if again, err := svc.Message(ctx, Agent, first.ID, m); err != nil || !again.Deduplicated || again.ID != sent.ID || again.Key != sent.Key {
		t.Fatalf("lost message reply repeated: %+v %v", again, err)
	}
	m.Key = "mine"
	if other, err := svc.Message(ctx, Agent, first.ID, m); err != nil || other.Deduplicated || other.ID == sent.ID {
		t.Fatalf("an explicit new message key: %+v %v", other, err)
	}
}

// A refused message says its cause and what to do: an ended task names the
// delegate that continues it; a reused key, how to recover; an unknown task
// id, that a task from before /bg or a fork needs a claim.
func TestMessageConflictsSayTheirCause(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "k")
	if _, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "me", Key: "m", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "me", Key: "m", Text: "two"})
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != Conflict || !strings.HasPrefix(e.Message, "The key was used for a different message.") {
		t.Fatal("reused key", err)
	}
	_, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "you", Text: "t"})
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != NotFound || !strings.Contains(e.Message, "claim it first") {
		t.Fatal("another's task", err)
	}
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "me", Reason: "r"}); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "me", Text: "more"})
	want := "The task ended. To continue, delegate with contextId \"" + tk.ContextID + "\" and referenceTaskIds [\"" + tk.ID + "\"]."
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != Conflict || e.Message != want {
		t.Fatalf("ended task: %v, want %s", err, want)
	}
}

func TestTaskListNamesTheApprovalToDecide(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "me", "k")
	c, _ := s.Context(ctx, tk.ContextID)
	s.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}
	const escalated = 101
	for i := range escalated + 1 {
		obs = append(obs, task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: fmt.Sprintf("apr_%d", i), Options: options}})
	}
	if err := s.Import(ctx, c.SessionID, 0, int64(len(obs)), obs); err != nil {
		t.Fatal(err)
	}
	var all []task.Approval
	for after := int64(0); ; {
		page, more, err := s.Approvals(ctx, "", after, false)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page...)
		if !more {
			break
		}
		after = page[len(page)-1].Sequence
	}
	if len(all) != escalated+1 {
		t.Fatalf("%d approvals", len(all))
	}
	for _, x := range all[:escalated] {
		if _, err := svc.Decide(ctx, Agent, x.ID, DecideRequest{Originator: "me", Escalate: true, Reason: "owner"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "me"})
	if err != nil || len(list.Tasks) != 1 || list.Tasks[0].Reason != task.ReasonApproval || list.Tasks[0].ApprovalID != all[escalated].ID {
		t.Fatalf("tasks = %+v %v, want approval %s", list.Tasks, err, all[escalated].ID)
	}
}

// Claim moves the originator role and versions notice routing so a stale ack
// is rejected; registration needs the plugin of the originator's prefix.
func TestClaimAndRegistration(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	tk := delegate(t, svc, "stub:old", "k")
	askApproval(t, store, tk)
	before := mustNotices(t, svc, "stub:old")
	if len(before) != 1 || before[0].RouteVersion != 1 {
		t.Fatal(before)
	}
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "stub:new", TaskIDs: []string{"tsk_none"}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	c, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "stub:new", TaskIDs: []string{tk.ID}})
	if err != nil || len(c.Claimed) != 1 || c.Claimed[0].RouteVersion != 2 || c.Claimed[0].Moved != 1 {
		t.Fatal(c, err)
	}
	after := mustNotices(t, svc, "stub:new")
	if len(after) != 1 || after[0].ID != before[0].ID || after[0].RouteVersion != 2 {
		t.Fatal(after)
	}
	// A late ack carrying the old version is rejected and acknowledges nothing.
	stale := AckRequest{Originator: "stub:new", Refs: []NoticeRef{{ID: before[0].ID, RouteVersion: 1}}}
	if _, err := svc.Ack(ctx, Agent, stale); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "claimed") {
		t.Fatal(err)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "stub:old", IDs: []string{before[0].ID}}); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	if n := mustNotices(t, svc, "stub:new"); len(n) != 1 {
		t.Fatal("a rejected ack acknowledged", n)
	}
	// The role moved: the former holder no longer reads or decides; the
	// claimer does, and agent views still name no originator.
	if _, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "stub:old"}); CodeOf(err) != NotFound {
		t.Fatal("the former holder still reads the task", err)
	}
	if got, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "stub:new"}); err != nil || got.Originator != "" {
		t.Fatal(got, err)
	}
	if page, err := svc.Approvals(ctx, Agent, "stub:new", "", false); err != nil || len(page.Approvals) != 1 {
		t.Fatal("the claimer does not see the approval", page, err)
	}
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "stub:old", Reason: "x"}); CodeOf(err) != NotFound {
		t.Fatal("the former holder canceled", err)
	}
	if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "stub:new", Reason: "x"}); err != nil {
		t.Fatal("the claimer cannot cancel", err)
	}

	// Registration.
	if _, err := svc.RegisterOriginator(ctx, Agent, RegisterRequest{Originator: "plain", Address: json.RawMessage(`{"ok":1}`)}); CodeOf(err) != InvalidArgument {
		t.Fatal("registered an originator without a plugin", err)
	}
	if _, err := svc.RegisterOriginator(ctx, Agent, RegisterRequest{Originator: "stub:new", Address: json.RawMessage(`{"bad":1}`)}); CodeOf(err) != InvalidArgument ||
		!strings.Contains(err.Error(), "stub addresses hold ok") {
		t.Fatal(err)
	}
	r, err := svc.RegisterOriginator(ctx, Agent, RegisterRequest{Originator: "stub:new", Address: json.RawMessage(`{"ok":1}`)})
	if err != nil || r.Originator != "" || r.Kind != "pull" {
		t.Fatalf("agent registration view = %+v, %v", r, err)
	}
	page, err := svc.Originators(ctx, Owner, "stub", "")
	if err != nil || len(page.Originators) != 1 || page.Originators[0].Originator != "stub:new" {
		t.Fatalf("owner list = %+v, %v", page, err)
	}
	if _, err := svc.Originators(ctx, Owner, "nope", ""); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	zero := int64(0)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &zero, Originators: map[string]bool{"nope": false}}); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}
	on := true
	s, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &zero, Originators: map[string]bool{"stub": false}, NestedDelegation: &on})
	if err != nil || s.Originators["stub"] || !s.NestedDelegation {
		t.Fatal(s, err)
	}
}

func mustNotices(t *testing.T, svc *Service, who string) []Notice {
	t.Helper()
	n, err := svc.Notices(context.Background(), Agent, NoticesRequest{Originator: who})
	if err != nil {
		t.Fatal(err)
	}
	return n.Notices
}

// A pull waiter registers, polls its session's digest with the harness-neutral
// text, is told when a newer load or a release replaced it, and makes the
// session live only while it polls; offers need the current waiter.
func TestWaiterPollAndLiveness(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	w := WaiterRequest{Originator: "stub:s1", Waiter: "w1"}
	if l, err := svc.Liveness(ctx, Agent, "stub:s1"); err != nil || l.Live || !strings.Contains(l.Reason, "ever registered") {
		t.Fatal(l, err)
	}
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "plain", Waiter: "w"}); CodeOf(err) != InvalidArgument {
		t.Fatal("registered a waiter without a pull plugin", err)
	}
	if _, err := svc.Poll(ctx, Agent, w, 0); CodeOf(err) != NotFound {
		t.Fatal("polled before registering", err)
	}
	if l, err := svc.RegisterWaiter(ctx, Agent, w); err != nil || !l.Live {
		t.Fatal(l, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || len(p.Notices) != 0 || p.Text != "" {
		t.Fatal(p, err)
	}
	tk := delegate(t, svc, "stub:s1", "k")
	askApproval(t, store, tk)
	p, err := svc.Poll(ctx, Agent, w, time.Second)
	if err != nil || len(p.Notices) != 1 || p.Digest == "" || !strings.Contains(p.Text, tk.ID) || !strings.Contains(p.Text, p.Digest) ||
		strings.Contains(p.Text, "stub:s1") {
		t.Fatal(p, err)
	}
	// Polling never acknowledges; the waiter acks with the versions it read.
	if again, _ := svc.Poll(ctx, Agent, w, 0); again.Digest != p.Digest {
		t.Fatal("the digest id is not deterministic", again)
	}
	if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: "stub:s1", Refs: []NoticeRef{{ID: p.Notices[0].ID, RouteVersion: p.Notices[0].RouteVersion}}}); err != nil {
		t.Fatal(err)
	}
	// Disabled delivery holds the notice and says why.
	askApproval(t, store, delegate(t, svc, "stub:s1", "k2"))
	zero := int64(0)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &zero, Originators: map[string]bool{"stub": false}}); err != nil {
		t.Fatal(err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || len(p.Notices) != 0 || !strings.Contains(p.Held, "disabled") {
		t.Fatal(p, err)
	}
	// A newer load supersedes the waiter, even mid-wait.
	done := make(chan error, 1)
	var reads atomic.Int32
	svc.pollRead = func() { reads.Add(1) }
	go func() { _, err := svc.Poll(ctx, Agent, w, 5*time.Second); done <- err }()
	testenv.Eventually(t, "the poll's first read", 10*time.Second, func() bool { return reads.Load() > 0 })
	w2 := WaiterRequest{Originator: "stub:s1", Waiter: "w2"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w2); err != nil {
		t.Fatal(err)
	}
	if err := <-done; CodeOf(err) != Conflict {
		t.Fatal("superseded waiter was not told", err)
	}
	if _, err := svc.Offers(ctx, Agent, w); CodeOf(err) != Conflict {
		t.Fatal("a superseded waiter read offers", err)
	}
	if o, err := svc.Offers(ctx, Agent, w2); err != nil || len(o.Tasks) != 0 {
		t.Fatal(o, err)
	}
	// Release ends liveness and makes the next poll register again.
	if r, err := svc.ReleaseWaiter(ctx, Agent, w2); err != nil || !r["released"] {
		t.Fatal(r, err)
	}
	if l, _ := svc.Liveness(ctx, Agent, "stub:s1"); l.Live || !strings.Contains(l.Reason, "released") {
		t.Fatal(l)
	}
	if _, err := svc.Poll(ctx, Agent, w2, 0); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	page, err := svc.Originators(ctx, Owner, "stub", "")
	if err != nil || len(page.Originators) != 1 || page.Originators[0].Live || page.Originators[0].ReleasedAt == "" {
		t.Fatal(page, err)
	}
	// The first load saw not found; a third load registers before its
	// reclaim, which is a conflict and keeps the third. After a release
	// the reclaim registers.
	if _, err := svc.Poll(ctx, Agent, w, 0); CodeOf(err) != NotFound {
		t.Fatal(err)
	}
	w3 := WaiterRequest{Originator: "stub:s1", Waiter: "w3"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w3); err != nil {
		t.Fatal(err)
	}
	reclaim := WaiterRequest{Originator: "stub:s1", Waiter: "w1", Reclaim: true}
	if _, err := svc.RegisterWaiter(ctx, Agent, reclaim); CodeOf(err) != Conflict {
		t.Fatal("a reclaim replaced a newer load", err)
	}
	if _, err := svc.Poll(ctx, Agent, w3, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReleaseWaiter(ctx, Agent, w3); err != nil {
		t.Fatal(err)
	}
	if l, err := svc.RegisterWaiter(ctx, Agent, reclaim); err != nil || !l.Live {
		t.Fatal(l, err)
	}
}

// A result the originator already accepted is acknowledged, not delivered,
// by a pull waiter's poll and by the notices tool alike. The settling is by
// the notice's own result: a late report of an older attempt is an update
// the originator has not accepted, so it still comes.
func TestAcceptedResultIsNotPulled(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	const who = "stub:s1"
	w := WaiterRequest{Originator: who, Waiter: "w1"}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	compose := func(task.Framing) string { return "b" }
	// finish reports on a task's first attempt; late leaves that report to
	// arrive after a second attempt, which then reports too.
	finish := func(key string, late bool) Task {
		tk := delegate(t, svc, who, key)
		c, _ := s.Context(ctx, tk.ContextID)
		s.SetIncarnation(ctx, c.SessionID, "inc_test")
		a, _ := s.NextAttempt(ctx, c.SessionID, compose)
		done := func(id string) task.Observation {
			return task.Observation{Kind: task.ObsReport, AttemptID: id, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done " + id}}
		}
		obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}, done(a.ID)}
		if late {
			obs = obs[:1]
			obs = append(obs, task.Observation{Kind: task.ObsTurnEnd, Turn: 1}, task.Observation{Kind: task.ObsIdle, AttemptID: a.ID})
		}
		if err := s.Import(ctx, c.SessionID, 0, int64(len(obs)), obs); err != nil {
			t.Fatal(err)
		}
		if late {
			if _, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: who, Text: "go on"}); err != nil {
				t.Fatal(err)
			}
			b, _ := s.NextAttempt(ctx, c.SessionID, compose)
			more := []task.Observation{{Kind: task.ObsPrompt, AttemptID: b.ID, Turn: 2}, done(a.ID), done(b.ID)}
			if err := s.Import(ctx, c.SessionID, int64(len(obs)), int64(len(obs)+len(more)), more); err != nil {
				t.Fatal(err)
			}
		}
		return tk
	}
	accepted := finish("k1", false)
	other := finish("k2", false)
	lately := finish("k3", true)
	// Ack the idle notices, so only what the originator accepts changes. The
	// read is not the session's own pull, which would deliver the rest.
	all, err := s.Notices(ctx, who, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range all {
		if n.Kind != task.NoticeIdle {
			continue
		}
		if _, err := svc.Ack(ctx, Agent, AckRequest{Originator: who, Refs: []NoticeRef{{ID: n.ID}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{accepted.ID, lately.ID} {
		if _, err := svc.Accept(ctx, Agent, id, OriginatorRequest{Originator: who}); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func(list []Notice) map[string]string {
		out := map[string]string{}
		for _, n := range list {
			out[n.TaskID] += n.Kind + " "
		}
		return out
	}
	p, err := svc.Poll(ctx, Agent, w, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{other.ID: "result ", lately.ID: "update "}
	if got := kinds(p.Notices); !maps.Equal(got, want) || strings.Contains(p.Text, accepted.ID) {
		t.Fatalf("poll = %v (%q), want %v", got, p.Text, want)
	}
	if got := kinds(mustNotices(t, svc, who)); !maps.Equal(got, want) {
		t.Fatalf("notices = %v, want %v", got, want)
	}
}

// A retry returns the original task even after the owner changed or
// removed its profile: the request is looked up as given before stage-1
// resolution, by key and in the keyless window. A new request is resolved
// and refused.
func TestRetryOutlivesProfileChange(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	work := t.TempDir()
	keyed := DelegateRequest{Originator: "me", Key: "k1", Profile: "fake", Model: "small", Brief: "keyed", Cwd: work, Worktree: new(bool)}
	keyless := DelegateRequest{Originator: "me", Profile: "fake", Brief: "keyless", Cwd: work, Worktree: new(bool)}
	first, err := svc.Delegate(ctx, Agent, keyed)
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Delegate(ctx, Agent, keyless)
	if err != nil {
		t.Fatal(err)
	}
	svc.profiles = host.StaticProfiles(host.ProfilesConfig(plugins, nil)) // the owner removed the profile
	if again, err := svc.Delegate(ctx, Agent, keyed); err != nil || again.ID != first.ID {
		t.Fatalf("keyed retry = %+v %v", again, err)
	}
	if again, err := svc.Delegate(ctx, Agent, keyless); err != nil || again.ID != second.ID || !again.Deduplicated {
		t.Fatalf("keyless retry = %+v %v", again, err)
	}
	changed := keyed
	changed.Model = "large"
	if _, err := svc.Delegate(ctx, Agent, changed); CodeOf(err) != Conflict {
		t.Fatalf("same key, other options: %v", err)
	}
	keyed.Key = "k2"
	if _, err := svc.Delegate(ctx, Agent, keyed); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), `unknown profile "fake"`) {
		t.Fatalf("new request after the profile was removed: %v", err)
	}
	// A follow-up in the context is compared with the context's stored
	// identity, never with the live profiles.
	follow := DelegateRequest{Originator: "me", Key: "k3", ContextID: first.ContextID, Profile: "fake", Model: "small", Brief: "follow-up"}
	if next, err := svc.Delegate(ctx, Agent, follow); err != nil || next.ContextID != first.ContextID || next.Options.Requested["model"] != "small" {
		t.Fatalf("follow-up after the profile was removed: %+v %v", next, err)
	}
	follow.Key, follow.Profile = "k4", "other"
	if _, err := svc.Delegate(ctx, Agent, follow); CodeOf(err) != InvalidArgument {
		t.Fatalf("follow-up naming another profile: %v", err)
	}
}

func TestCatalogIsAdvice(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{
		"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Modes: []string{"default"}},
		"codex":  {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh", Models: []string{"owned"}, Modes: []string{"default"}},
	}})
	ctx := context.Background()
	work := t.TempDir()
	catalog := `{"defaultModel":"opus","models":[{"id":"opus","name":"Opus 5.5","description":"Best for everyday tasks","efforts":["low"],"speeds":["normal"]},{"id":"haiku","name":"Haiku 4.5","efforts":[]}]}`
	for _, provider := range []string{"claude", "codex"} {
		if err := s.SaveCatalog(ctx, provider, "fp", []byte(catalog)); err != nil {
			t.Fatal(err)
		}
	}
	delegate := func(provider, model, speed, key string) error {
		_, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: key, Provider: provider, Model: model, Speed: speed, Brief: "b", Cwd: work, Worktree: new(bool)})
		return err
	}
	if err := delegate("claude", "claude-fable-5-2", "", "k1"); err != nil {
		t.Fatalf("a model the catalog does not list: %v", err)
	}
	if err := delegate("claude", "opus", "fast", "k2"); err != nil {
		t.Fatalf("a speed the catalog says the model lacks: %v", err)
	}
	if err := delegate("codex", "gpt", "", "k3"); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), `model "gpt" is not allowed`) {
		t.Fatalf("outside the owner's limits: %v", err)
	}
}

// Until discovery reads the adapter, the listing shows the provider plugin's
// seed, labelled seed; a seed model is not refused at stage 1, since only an
// adapter catalog does that. The adapter's modes take the seed's
// high-permission marks by id.
func TestProvidersShowTheSeed(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	seed := harness.Catalog{DefaultModel: "opus", CuejackDefaultMode: "bypassPermissions", Models: []harness.CatalogModel{{ID: "opus", Description: "seed opus", Efforts: []string{"low"}}},
		Modes: []harness.Choice{{ID: "default", Description: "asks"}, {ID: "bypassPermissions", Description: "asks nothing", HighPermission: true}}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
		Seeds: map[string]harness.Catalog{"claude": seed}})
	ctx := context.Background()
	list, err := svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	a := list.Providers[0].Adapter
	if a.Source != SourceSeed || a.ProbedAt != "" || len(a.Models) != 1 || !a.Modes[1].HighPermission || a.Modes[0].HighPermission {
		t.Fatalf("seed listing = %+v", a)
	}
	if list.Providers[1].Adapter.Source != SourceUnknown {
		t.Fatalf("codex without a seed = %+v", list.Providers[1].Adapter)
	}
	if list.Providers[0].Steer != task.SteeringUnknown {
		t.Fatalf("steer before any session = %q", list.Providers[0].Steer)
	}
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "claude", Model: "fable", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}); err != nil {
		t.Fatalf("a model outside the seed: %v", err)
	}
	adapter := `{"models":[{"id":"opus","efforts":[]}],"modes":[{"id":"default"},{"id":"bypassPermissions","description":"from the adapter"}]}`
	if err := s.SaveCatalog(ctx, "claude", "fp", []byte(adapter)); err != nil {
		t.Fatal(err)
	}
	list, err = svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	a = list.Providers[0].Adapter
	if a.Source != SourceAdapter || a.Modes[1].Description != "from the adapter" || !a.Modes[1].HighPermission || a.Modes[0].HighPermission || a.Note != "" {
		t.Fatalf("adapter listing = %+v", a)
	}
	// A failed read keeps the last good catalog and says it may be old.
	if err := s.CatalogFailed(ctx, "claude", "adapter exited"); err != nil {
		t.Fatal(err)
	}
	if list, err = svc.Providers(ctx, Agent); err != nil || list.Providers[0].Adapter.Note != CatalogNote || list.Providers[0].Adapter.Source != SourceAdapter {
		t.Fatalf("after a failed read = %+v %v", list.Providers[0].Adapter, err)
	}
}

// Each listed profile shows the mode a delegation with it and no mode runs
// in, resolved as delegate resolves it: the profile's mode, else the
// owner's setting, else the Cuejack default, with the high-permission mark;
// or why such a call is refused. A generic profile has none.
func TestProfilesListTheResolvedMode(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
	seed := harness.Catalog{CuejackDefaultMode: "bypassPermissions",
		Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}, {ID: "bypassPermissions", HighPermission: true}}}
	svc.profiles = host.StaticProfiles(host.Config{
		Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: sh}, "codex": {Adapter: sh, Path: "/bin/sh", Modes: []string{"read-only"}}},
		Seeds:     map[string]harness.Catalog{"claude": seed, "codex": {CuejackDefaultMode: "agent-full-access"}},
		Profiles: []host.Profile{
			{Name: "impl", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: sh},
			{Name: "review", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: sh, Mode: "plan"},
			{Name: "boxed", Purpose: "p", Provider: "codex", Adapter: sh, Path: "/bin/sh"},
			{Name: "generic", Purpose: "p", Adapter: sh},
		}})
	ctx := context.Background()
	modes := func() map[string]*ModeView {
		list, err := svc.Providers(ctx, Agent)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*ModeView{}
		for _, p := range list.Profiles {
			out[p.Name] = p.ResolvedMode
		}
		return out
	}
	m := modes()
	if *m["impl"] != (ModeView{Mode: "bypassPermissions", Source: host.ModeFromCuejack, HighPermission: true}) ||
		*m["review"] != (ModeView{Mode: "plan", Source: host.ModeFromProfile}) || m["generic"] != nil ||
		!strings.Contains(m["boxed"].Error, "the default mode agent-full-access (Cuejack default) is not allowed") || m["boxed"].Mode != "" {
		t.Fatalf("resolved modes = %+v %+v %+v %+v", m["impl"], m["review"], m["boxed"], m["generic"])
	}
	// The listing agrees with what delegate records.
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Profile: "impl", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil || tk.Options.Context.Resolved["mode"] != m["impl"].Mode || tk.Options.Context.Sources["mode"] != m["impl"].Source || tk.HighPermission != m["impl"].HighPermission {
		t.Fatal(tk.Options, err)
	}
	cur, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &cur.Revision, DefaultModes: map[string]string{"claude": "default", "codex": "read-only"}}); err != nil {
		t.Fatal(err)
	}
	m = modes()
	if *m["impl"] != (ModeView{Mode: "default", Source: host.ModeFromOwner}) || m["review"].Source != host.ModeFromProfile ||
		*m["boxed"] != (ModeView{Mode: "read-only", Source: host.ModeFromOwner}) {
		t.Fatalf("after the owner setting = %+v %+v %+v", m["impl"], m["review"], m["boxed"])
	}
}

func TestProfilesListWhatTheyTurnOff(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
	svc.profiles = host.StaticProfiles(host.Config{
		Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: sh}},
		Profiles: []host.Profile{
			{Name: "off", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: sh, Config: map[string]any{"advisor": false}},
			{Name: "default", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: sh},
			{Name: "on", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: sh, Config: map[string]any{"advisor": true}},
			{Name: "generic", Purpose: "p", Adapter: sh},
		}})
	list, err := svc.Providers(context.Background(), Agent)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, p := range list.Profiles {
		got[p.Name] = p.Without
	}
	if !slices.Equal(got["off"], []string{"advisor"}) || got["default"] != nil || got["on"] != nil || got["generic"] != nil {
		t.Fatalf("without = %v", got)
	}
}

// Cuejack always sets the mode: a call that names none
// runs in the owner's setting for the provider, else the plugin's Cuejack
// default. The listing and the delegate result name that mode, where it
// came from and its high-permission mark at once. Only the owner sets the
// default, to a mode the provider offers.
func TestCuejackSetsTheDefaultMode(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	seed := harness.Catalog{CuejackDefaultMode: "bypassPermissions",
		Modes: []harness.Choice{{ID: "default"}, {ID: "plan"}, {ID: "bypassPermissions", HighPermission: true}}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
		Seeds: map[string]harness.Catalog{"claude": seed}})
	ctx := context.Background()
	defaultMode := func() ModeView {
		list, err := svc.Providers(ctx, Agent)
		if err != nil || list.Providers[0].DefaultMode == nil {
			t.Fatal(list, err)
		}
		return *list.Providers[0].DefaultMode
	}
	if d := defaultMode(); d != (ModeView{Mode: "bypassPermissions", Source: host.ModeFromCuejack, HighPermission: true}) {
		t.Fatalf("Cuejack default = %+v", d)
	}
	delegate := func(mode string) Task {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "claude", Mode: mode, Brief: "b " + mode, Cwd: t.TempDir(), Worktree: new(bool)})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	tk := delegate("")
	if tk.Options.Context.Resolved["mode"] != "bypassPermissions" || tk.Options.Context.Sources["mode"] != host.ModeFromCuejack || !tk.HighPermission ||
		OptionsLine(tk.Options) != "HIGH-PERMISSION MODE; requested none; effective pending; mode bypassPermissions (Cuejack default)" {
		t.Fatalf("no mode = %+v %q", tk.Options, OptionsLine(tk.Options))
	}
	cur, err := svc.Settings(ctx, Owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		role  Role
		patch map[string]string
		code  Code
	}{
		{Agent, map[string]string{"claude": "plan"}, PermissionDenied},
		{Owner, map[string]string{"gemini": "plan"}, InvalidArgument},
		{Owner, map[string]string{"claude": "nope"}, InvalidArgument},
	} {
		if _, err := svc.UpdateSettings(ctx, c.role, SettingsPatch{Revision: &cur.Revision, DefaultModes: c.patch}); CodeOf(err) != c.code {
			t.Fatalf("%v %v: %v", c.role, c.patch, err)
		}
	}
	cur, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &cur.Revision, DefaultModes: map[string]string{"claude": "plan"}})
	if err != nil || cur.DefaultModes["claude"] != "plan" {
		t.Fatal(cur, err)
	}
	if d := defaultMode(); d != (ModeView{Mode: "plan", Source: host.ModeFromOwner}) {
		t.Fatalf("owner setting = %+v", d)
	}
	if tk := delegate(""); tk.Options.Context.Resolved["mode"] != "plan" || tk.Options.Context.Sources["mode"] != host.ModeFromOwner || tk.HighPermission {
		t.Fatalf("owner default = %+v", tk.Options)
	}
	if tk := delegate("default"); tk.Options.Context.Resolved["mode"] != "default" || tk.Options.Context.Sources["mode"] != host.ModeFromCall {
		t.Fatalf("a given mode = %+v", tk.Options)
	}
	// PROVIDER= returns to the Cuejack default.
	if cur, err = svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &cur.Revision, DefaultModes: map[string]string{"claude": ""}}); err != nil || len(cur.DefaultModes) != 0 {
		t.Fatal(cur, err)
	}
	if d := defaultMode(); d.Source != host.ModeFromCuejack {
		t.Fatalf("after the reset = %+v", d)
	}
}

// A pull waiter holds a polled digest until its session is idle, then polls
// again at release and shows that digest instead. What the originator handled
// meanwhile (acked after a notices read, or accepted) is left out of it, in
// the poll's own transaction; nothing left is no digest; an unchanged one
// keeps its id, text and order.
func TestReleasePollLeavesOutHandledNotices(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		handle func(svc *Service, tasks []Task, notices []Notice) error
		want   []int // the tasks the release digest carries, by index
	}{
		{"ack", func(svc *Service, _ []Task, n []Notice) error {
			_, err := svc.Ack(context.Background(), Agent, AckRequest{Originator: "stub:s1", IDs: []string{n[0].ID, n[1].ID}})
			return err
		}, nil},
		{"accept", func(svc *Service, tasks []Task, _ []Notice) error {
			for _, tk := range tasks {
				if _, err := svc.Accept(context.Background(), Agent, tk.ID, OriginatorRequest{Originator: "stub:s1"}); err != nil {
					return err
				}
			}
			return nil
		}, nil},
		{"partial", func(svc *Service, tasks []Task, _ []Notice) error {
			_, err := svc.Accept(context.Background(), Agent, tasks[0].ID, OriginatorRequest{Originator: "stub:s1"})
			return err
		}, []int{1}},
		{"unchanged", func(*Service, []Task, []Notice) error { return nil }, []int{0, 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, s := open(t)
			ctx := context.Background()
			w := WaiterRequest{Originator: "stub:s1", Waiter: "w1"}
			if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
				t.Fatal(err)
			}
			var tasks []Task
			for _, key := range []string{"k1", "k2"} {
				tk := delegate(t, svc, w.Originator, key)
				c, _ := s.Context(ctx, tk.ContextID)
				s.SetIncarnation(ctx, c.SessionID, "inc_test")
				a, _ := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
				obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
					{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done " + key}}}
				if err := s.Import(ctx, c.SessionID, 0, 2, obs); err != nil {
					t.Fatal(err)
				}
				tasks = append(tasks, tk)
			}
			held, err := svc.Poll(ctx, Agent, w, 0)
			if err != nil || len(held.Notices) != 2 || held.Notices[0].TaskID != tasks[0].ID {
				t.Fatal(held, err)
			}
			// While the session is busy the originator reads with the
			// notices tool and handles what it read.
			if err := c.handle(svc, tasks, held.Notices); err != nil {
				t.Fatal(err)
			}
			release, err := svc.Poll(ctx, Agent, w, 0)
			if err != nil || len(release.Notices) != len(c.want) {
				t.Fatal(release, err)
			}
			if c.want == nil {
				if release.Digest != "" || release.Text != "" {
					t.Fatal("a digest of nothing", release)
				}
				return
			}
			for i, k := range c.want {
				if release.Notices[i].TaskID != tasks[k].ID {
					t.Fatalf("release notice %d is of %s, want %s", i, release.Notices[i].TaskID, tasks[k].ID)
				}
			}
			same := len(c.want) == len(held.Notices)
			if (release.Digest == held.Digest) != same || (release.Text == held.Text) != same {
				t.Fatalf("held %s, released %s", held.Digest, release.Digest)
			}
			if !same && strings.Contains(release.Text, tasks[0].ID) {
				t.Fatalf("release text = %q", release.Text)
			}
		})
	}
}

// reporter returns a function that runs a task's next attempt to a
// report and ends its turn.
func reporter(t *testing.T, s *task.Store) func(Task) {
	ctx := context.Background()
	turns := map[string]int64{}
	return func(tk Task) {
		t.Helper()
		c, _ := s.Context(ctx, tk.ContextID)
		s.SetIncarnation(ctx, c.SessionID, "inc_test")
		a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
		if err != nil || a == nil {
			t.Fatal("next attempt", a, err)
		}
		n := turns[c.SessionID]
		obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: int(n/3) + 1},
			{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
			{Kind: task.ObsTurnEnd, Turn: int(n/3) + 1, StopReason: "end_turn"}}
		if err := s.Import(ctx, c.SessionID, n, n+3, obs); err != nil {
			t.Fatal(err)
		}
		turns[c.SessionID] = n + 3
	}
}

// Two ids of one context close it in one call, an unaccepted or running task
// keeps it, and another originator's task and context stay as they are.
func TestAcceptTasksWithClose(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	into := func(who, contextID string) Task {
		t.Helper()
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: who, Brief: "more", ContextID: contextID})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	a1 := delegate(t, svc, "me", "a1")
	run(a1)
	a2 := into("me", a1.ContextID)
	run(a2)
	b1 := delegate(t, svc, "me", "b1")
	run(b1)
	b2 := into("me", b1.ContextID) // not ended: it keeps its context; it accepted b1
	y1 := delegate(t, svc, "you", "y1")
	run(y1)
	if _, err := svc.Accept(ctx, Agent, a1.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", Close: true,
		TaskIDs: []string{a1.ID, a2.ID, b1.ID, y1.ID, "tsk_missing", b2.ID}})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ id, outcome, code string }{
		{a1.ID, AlreadyAccepted, ""}, {a2.ID, Accepted, ""}, {b1.ID, AlreadyAccepted, ""},
		{y1.ID, "", string(NotFound)}, {"tsk_missing", "", string(NotFound)}, {b2.ID, "", string(Conflict)},
	}
	if len(got.Tasks) != len(want) {
		t.Fatalf("tasks = %+v", got.Tasks)
	}
	for i, w := range want {
		g := got.Tasks[i]
		code := ""
		if g.Error != nil {
			code = string(g.Error.Code)
		}
		if g.TaskID != w.id || g.Outcome != w.outcome || code != w.code {
			t.Fatalf("task %d = %+v, want %+v", i, g, w)
		}
	}
	if len(got.Contexts) != 2 {
		t.Fatalf("contexts = %+v", got.Contexts)
	}
	if c := got.Contexts[0]; c.Context.ID != a1.ContextID || !c.Context.Closed || c.OpenTaskIDs != nil || c.Error != nil {
		t.Fatalf("context of a1 and a2 = %+v", c)
	}
	if c := got.Contexts[1]; c.Context.ID != b1.ContextID || c.Context.Closed || !slices.Equal(c.OpenTaskIDs, []string{b2.ID}) {
		t.Fatalf("context of b1 = %+v", c)
	}
	if c, _ := s.Context(ctx, y1.ContextID); c.Closed {
		t.Fatal("another originator's context was closed")
	}
	if tk, _ := s.Get(ctx, y1.ID); tk.Result == nil || tk.Result.AcceptedAt != "" {
		t.Fatal("another originator's task was accepted", tk.Result)
	}
	// Without close, contexts are left alone.
	if got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{b1.ID}}); err != nil ||
		got.Contexts != nil || got.Tasks[0].Outcome != AlreadyAccepted {
		t.Fatal(got, err)
	}
	if _, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me"}); CodeOf(err) != InvalidArgument {
		t.Fatal("no ids", err)
	}
}

// After a partial claim, the context moves with the claimed task while the
// other task stays with its holder. Accepting the claimed task with close must
// not close the context under that other task; the acceptance itself still
// stands.
func TestAcceptCloseKeepsAnotherOriginatorsContext(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	a := delegate(t, svc, "me", "a")
	run(a)
	b, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Brief: "more", ContextID: a.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	run(b)
	if _, err := svc.Accept(ctx, Agent, a.ID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "fork", TaskIDs: []string{b.ID}}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "fork", TaskIDs: []string{b.ID}, Close: true})
	if err != nil || got.Tasks[0].Outcome != Accepted || len(got.Contexts) != 1 {
		t.Fatal(got, err)
	}
	if x := got.Contexts[0]; x.Error == nil || x.Error.Code != Conflict || x.Context.ID != a.ContextID {
		t.Fatalf("context = %+v", x)
	}
	if c, _ := s.Context(ctx, a.ContextID); c.Closed {
		t.Fatal("closed a context in which another originator holds a task")
	}
}

// A context closed already (close allows ended tasks with reports not
// accepted) is reported closed, with its workspace, never as kept by those
// reports.
func TestAcceptReportsAlreadyClosedContext(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	run := reporter(t, s)
	a := delegate(t, svc, "me", "a")
	run(a)
	b, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Brief: "more", ContextID: a.ContextID})
	if err != nil {
		t.Fatal(err)
	}
	run(b)
	if _, err := svc.Close(ctx, Agent, a.ContextID, OriginatorRequest{Originator: "me"}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{a.ID}, Close: true})
	if err != nil || len(got.Contexts) != 1 {
		t.Fatal(got, err)
	}
	if x := got.Contexts[0]; !x.Context.Closed || x.OpenTaskIDs != nil || x.Error != nil || x.Context.ID != a.ContextID {
		t.Fatalf("context = %+v", x)
	}
}

func TestKeptWorkspaceNamesTheTasksOfItsContexts(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	cancel := func(tk Task) {
		t.Helper()
		if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: "me", Reason: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	done := delegate(t, svc, "me", "done")
	cancel(done)
	running := delegate(t, svc, "me", "running")
	// Four tasks, all done: the newest three are named.
	many := []Task{delegate(t, svc, "me", "many")}
	cancel(many[0])
	for i := range 3 {
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", ContextID: many[0].ContextID, Brief: fmt.Sprint("more ", i)})
		if err != nil {
			t.Fatal(err)
		}
		cancel(tk)
		many = append(many, tk)
	}
	theirs := delegate(t, svc, "you", "theirs")
	ids := []string{done.ContextID, running.ContextID, many[0].ContextID, theirs.ContextID}
	want := "kept while other open contexts use it: " +
		done.ContextID + " (" + done.ID + " done), " +
		running.ContextID + " (" + running.ID + " open), " +
		many[0].ContextID + " (" + many[3].ID + " done, " + many[2].ID + " done, " + many[1].ID + " done, 1 more), " +
		theirs.ContextID + " (another session holds it). " +
		"All tasks of " + done.ContextID + ", " + many[0].ContextID + " ended. To close them: accept with close taskIds [" + done.ID + ", " + many[3].ID + "]"
	if got := svc.usedBy(ctx, "me", ids); got != want {
		t.Fatalf("detail =\n%s\nwant\n%s", got, want)
	}
	// One done context; at most five contexts are named.
	want = "kept while other open contexts use it: " + done.ContextID + " (" + done.ID + " done), " +
		running.ContextID + " (" + running.ID + " open), " + running.ContextID + " (" + running.ID + " open), " +
		running.ContextID + " (" + running.ID + " open), " + running.ContextID + " (" + running.ID + " open), and 1 more contexts. " +
		"All tasks of " + done.ContextID + " ended. To close it: accept with close taskIds [" + done.ID + "]"
	if got := svc.usedBy(ctx, "me", []string{done.ContextID, running.ContextID, running.ContextID, running.ContextID, running.ContextID, theirs.ContextID}); got != want {
		t.Fatalf("detail =\n%s\nwant\n%s", got, want)
	}
	// The suggested accept closes the context.
	x, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "me", TaskIDs: []string{many[3].ID}, Close: true})
	if err != nil || len(x.Contexts) != 1 || !x.Contexts[0].Context.Closed {
		t.Fatalf("accept = %+v %v", x, err)
	}
}

// A claim moves who holds a context (contexts.route): after a full claim the
// new holder's contexts are its own, across contexts and within one, and the
// suggested accept with close closes them; a partial claim still names no task
// ids to either holder.
func TestKeptWorkspaceFollowsAClaim(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	cancel := func(who string, tk Task) {
		t.Helper()
		if _, err := svc.Cancel(ctx, Agent, tk.ID, CancelRequest{Originator: who, Reason: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(ids ...string) {
		t.Helper()
		if _, err := svc.Claim(ctx, Agent, ClaimRequest{Originator: "stub:fork", TaskIDs: ids}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := delegate(t, svc, "stub:me", "a"), delegate(t, svc, "stub:me", "b")
	cancel("stub:me", a)
	cancel("stub:me", b)
	// Two tasks in one context, both claimed.
	both := []Task{delegate(t, svc, "stub:me", "both")}
	cancel("stub:me", both[0])
	more, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "stub:me", ContextID: both[0].ContextID, Brief: "more"})
	if err != nil {
		t.Fatal(err)
	}
	cancel("stub:me", more)
	both = append(both, more)
	// Two tasks in one context, one claimed.
	split := delegate(t, svc, "stub:me", "split")
	cancel("stub:me", split)
	rest, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "stub:me", ContextID: split.ContextID, Brief: "rest"})
	if err != nil {
		t.Fatal(err)
	}
	cancel("stub:me", rest)
	claim(a.ID, b.ID, both[0].ID, both[1].ID, split.ID)

	want := "kept while other open contexts use it: " +
		b.ContextID + " (" + b.ID + " done), " +
		both[0].ContextID + " (" + both[1].ID + " done, " + both[0].ID + " done), " +
		split.ContextID + " (another session holds it). " +
		"All tasks of " + b.ContextID + ", " + both[0].ContextID + " ended. To close them: accept with close taskIds [" + b.ID + ", " + both[1].ID + "]"
	ids := []string{b.ContextID, both[0].ContextID, split.ContextID}
	if got := svc.usedBy(ctx, "stub:fork", ids); got != want {
		t.Fatalf("new holder's detail =\n%s\nwant\n%s", got, want)
	}
	// The former holder holds none of them now.
	want = "kept while other open contexts use it: " + b.ContextID + " (another session holds it), " +
		both[0].ContextID + " (another session holds it), " + split.ContextID + " (another session holds it)"
	if got := svc.usedBy(ctx, "stub:me", ids); got != want {
		t.Fatalf("former holder's detail =\n%s\nwant\n%s", got, want)
	}
	// The suggested accept closes them.
	x, err := svc.AcceptTasks(ctx, Agent, AcceptRequest{Originator: "stub:fork", TaskIDs: []string{b.ID, both[1].ID}, Close: true})
	if err != nil || len(x.Contexts) != 2 || !x.Contexts[0].Context.Closed || !x.Contexts[1].Context.Closed {
		t.Fatalf("accept = %+v %v", x, err)
	}
}

// A discovered provider's listing is its catalog plus each model that the
// provider's last session offered and the catalog lacks, with source
// session and that session's time. A later session that no longer offers a
// model removes it; a malformed or empty configuration adds nothing. The
// catalog itself is never changed.
func TestDiscoveredProviderAddsSessionModels(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{
		"claude": {Path: "/bin/sh", Adapter: sh}, "codex": {Adapter: sh, Path: "/bin/sh"}}})
	ctx := context.Background()
	catalog := `{"defaultModel":"a","models":[{"id":"a","description":"probed a","efforts":["low"]}]}`
	offer := func(models ...string) map[string]json.RawMessage {
		var opts []map[string]string
		for _, m := range models {
			opts = append(opts, map[string]string{"value": m, "name": "Model " + m})
		}
		o, _ := json.Marshal(opts)
		cur, _ := json.Marshal(models[len(models)-1])
		b, _ := json.Marshal([]map[string]any{
			{"id": "model", "category": "model", "type": "select", "currentValue": json.RawMessage(cur), "options": json.RawMessage(o)},
			{"id": "effort", "category": "thought_level", "type": "select", "currentValue": "high",
				"options": []map[string]string{{"value": "low"}, {"value": "high"}}}})
		return map[string]json.RawMessage{"configOptions": b}
	}
	for _, provider := range []string{"claude", "codex"} {
		if err := s.SaveCatalog(ctx, provider, "fp", []byte(catalog)); err != nil {
			t.Fatal(err)
		}
		session := func(config map[string]json.RawMessage) {
			t.Helper()
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: provider, Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			c, err := s.Context(ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsConfig, Config: config}}); err != nil {
				t.Fatal(err)
			}
		}
		listing := func() AdapterCatalog {
			t.Helper()
			list, err := svc.Providers(ctx, Agent)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(list.Providers, func(p ProviderView) bool { return p.Name == provider })
			a := list.Providers[i].Adapter
			if a.Source != SourceAdapter || a.ProbedAt == "" || a.Models[0].ID != "a" || a.Models[0].Source != "" || a.Models[0].Description != "probed a" {
				t.Fatalf("%s: the catalog changed: %+v", provider, a)
			}
			return a
		}
		ids := func(a AdapterCatalog) []string {
			var out []string
			for _, m := range a.Models {
				out = append(out, m.ID)
			}
			return out
		}
		if a := listing(); len(a.Models) != 1 || a.Note != "" {
			t.Fatalf("%s before a session: %+v", provider, a)
		}
		session(offer("a", "b"))
		a := listing()
		if !slices.Equal(ids(a), []string{"a", "b"}) || a.Note != SessionModelsNote {
			t.Fatalf("%s after a session: %+v", provider, a)
		}
		if b := a.Models[1]; b.Source != SourceSession || b.OfferedAt == "" || b.Name != "Model b" || !slices.Equal(b.Efforts, []string{"low", "high"}) {
			t.Fatalf("%s session model: %+v", provider, b)
		}
		session(offer("a", "c", "a")) // c's efforts are not known: a is in effect
		a = listing()
		if !slices.Equal(ids(a), []string{"a", "c"}) || a.Models[1].Efforts != nil {
			t.Fatalf("%s: the last session wins: %+v", provider, a)
		}
		// The read is R97's, lenient per group: a valid group beside a
		// malformed one adds its models.
		session(map[string]json.RawMessage{"configOptions": json.RawMessage(`[{"id":"model","category":"model","type":"select","currentValue":"a",` +
			`"options":[{"group":"g1","name":"G1","options":[{"value":"a"},{"value":"d","name":"Model d"}]},{"group":"g2","name":"G2","options":false}]}]`)})
		if a := listing(); !slices.Equal(ids(a), []string{"a", "d"}) || a.Models[1].Source != SourceSession {
			t.Fatalf("%s: a valid group beside a malformed one: %+v", provider, a)
		}
		for _, bad := range []map[string]json.RawMessage{
			{"configOptions": json.RawMessage(`"not a list"`)},
			{"configOptions": json.RawMessage(`[]`)},
		} {
			session(bad)
			if a := listing(); !slices.Equal(ids(a), []string{"a"}) || a.Note != "" {
				t.Fatalf("%s: %s added %+v", provider, bad["configOptions"], a)
			}
		}
	}
}

// The models a session adds are bounded by count, in the session's order,
// and the listing counts those left out; a paired machine's providers
// answer for a session of 9,500 models decodes within the client's body
// bound.
func TestSessionModelsAreBounded(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"codex": {Adapter: sh, Path: "/bin/sh"}}})
	ctx := context.Background()
	if err := s.SaveCatalog(ctx, "codex", "fp", []byte(`{"models":[{"id":"model-00000","efforts":[]}]}`)); err != nil {
		t.Fatal(err)
	}
	const offered = 9500
	opts := make([]map[string]string, offered)
	for i := range opts {
		id := fmt.Sprintf("model-%05d", i)
		opts[i] = map[string]string{"value": id, "name": id}
	}
	b, _ := json.Marshal([]map[string]any{{"id": "model", "category": "model", "type": "select", "currentValue": "model-00000", "options": opts}})
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "codex", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsConfig, Config: map[string]json.RawMessage{"configOptions": b}}}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Providers, func(p ProviderView) bool { return p.Name == "codex" })
	a := list.Providers[i].Adapter
	if len(a.Models) != 1+MaxSessionModels || a.Models[1].ID != "model-00001" || a.Models[MaxSessionModels].ID != fmt.Sprintf("model-%05d", MaxSessionModels) ||
		a.SessionModelsLeftOut != offered-1-MaxSessionModels {
		t.Fatalf("models %d, last %s, left out %d", len(a.Models), a.Models[len(a.Models)-1].ID, a.SessionModelsLeftOut)
	}
	// The paired machine's answer, as the server encodes it and the client
	// decodes it.
	out, err := svc.LinkProviders(ctx, MachineGrant{})
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	if err := EncodeJSON(&body, out); err != nil {
		t.Fatal(err)
	}
	var got federation.Providers
	size := body.Len()
	if err := json.NewDecoder(io.LimitReader(&body, federation.MaxBody)).Decode(&got); err != nil {
		t.Fatalf("a %d-byte answer does not decode within %d bytes: %v", size, federation.MaxBody, err)
	}
}

// A probe record that fails to decode leaves nothing of itself: the seed,
// or without one no model, then the session's additions.
func TestFailedCatalogDecodeKeepsNothing(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"codex": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}}})
	ctx := context.Background()
	if err := s.SaveCatalog(ctx, "codex", "fp", []byte(`{"models":[{"id":"partial"}],"modes":false}`)); err != nil {
		t.Fatal(err)
	}
	list, err := svc.Providers(ctx, Agent)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Providers, func(p ProviderView) bool { return p.Name == "codex" })
	if a := list.Providers[i].Adapter; a.Source != SourceUnknown || len(a.Models) != 0 {
		t.Fatalf("a failed decode without a seed = %+v", a)
	}
}

// The paired providers answer is measured as it is sent: when the models
// that sessions added push it over federation.MaxBody, it leaves out added
// models (never a catalog model), keeps each provider's session order and
// counts those left out, and the real client reads it. The local listing
// keeps them all.
func TestPairedProvidersAnswerFits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		providers []string
		models    int
		desc      int
	}{
		{"one provider, long descriptions", []string{"codex"}, 256, 4000},
		{"two providers", []string{"claude", "codex"}, 240, 2200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, s := open(t)
			sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
			svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: sh}, "codex": {Adapter: sh, Path: "/bin/sh"}}})
			ctx := context.Background()
			desc := strings.Repeat("X", tc.desc)
			for _, provider := range tc.providers {
				if err := s.SaveCatalog(ctx, provider, "fp", []byte(`{"models":[{"id":"a","efforts":[]}]}`)); err != nil {
					t.Fatal(err)
				}
				opts := make([]map[string]string, tc.models)
				for i := range opts {
					id := fmt.Sprintf("model-%05d", i)
					opts[i] = map[string]string{"value": id, "name": id, "description": desc}
				}
				b, _ := json.Marshal([]map[string]any{{"id": "model", "category": "model", "type": "select", "currentValue": "a", "options": opts}})
				tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: provider, Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
				if err != nil {
					t.Fatal(err)
				}
				c, err := s.Context(ctx, tk.ContextID)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsConfig, Config: map[string]json.RawMessage{"configOptions": b}}}); err != nil {
					t.Fatal(err)
				}
			}
			local, err := svc.Providers(ctx, Agent)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range local.Providers {
				if slices.Contains(tc.providers, p.Name) && (len(p.Adapter.Models) != 1+tc.models || p.Adapter.SessionModelsLeftOut != 0) {
					t.Fatalf("local %s: %d models, %d left out", p.Name, len(p.Adapter.Models), p.Adapter.SessionModelsLeftOut)
				}
			}
			client := federation.NewClient(roundTrip(func(r *http.Request) (*http.Response, error) {
				out, err := svc.LinkProviders(r.Context(), MachineGrant{})
				if err != nil {
					return nil, err
				}
				var body bytes.Buffer
				if err := EncodeJSON(&body, out); err != nil {
					return nil, err
				}
				if body.Len() > federation.MaxBody+1 { // the encoder's newline
					t.Errorf("answer of %d bytes", body.Len())
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(&body)}, nil
			}), "target", "source")
			got, err := client.Providers(ctx, "")
			if err != nil {
				t.Fatalf("the paired client cannot read the answer: %v", err)
			}
			var list ProviderList
			if err := json.Unmarshal(got.List, &list); err != nil {
				t.Fatal(err)
			}
			for _, p := range list.Providers {
				if !slices.Contains(tc.providers, p.Name) {
					continue
				}
				m := p.Adapter.Models
				if len(m) == 0 || m[0].ID != "a" || m[0].Source != "" {
					t.Fatalf("%s: the catalog model is gone: %+v", p.Name, m)
				}
				kept := len(m) - 1
				if kept == 0 || p.Adapter.SessionModelsLeftOut == 0 || kept+p.Adapter.SessionModelsLeftOut != tc.models {
					t.Fatalf("%s: kept %d, left out %d of %d", p.Name, kept, p.Adapter.SessionModelsLeftOut, tc.models)
				}
				for i, x := range m[1:] {
					if x.ID != fmt.Sprintf("model-%05d", i) || x.Source != SourceSession {
						t.Fatalf("%s: model %d is %s (%s): the session order is not kept", p.Name, i, x.ID, x.Source)
					}
				}
			}
		})
	}
}

// At the boundary, where the answer without session additions fits but no
// added model does, the paired answer is the one without additions: no
// session note and no count. The real client reads it.
func TestPairedProvidersAnswerAtTheBoundary(t *testing.T) {
	t.Parallel()
	for _, free := range []int{128, 12} {
		t.Run(fmt.Sprintf("%d bytes free", free), func(t *testing.T) {
			t.Parallel()
			svc, s := open(t)
			sh := host.AdapterCommand{Command: []string{"/bin/sh"}}
			svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"codex": {Adapter: sh, Path: "/bin/sh"}}})
			ctx := context.Background()
			sent := func() federation.Providers {
				t.Helper()
				out, err := svc.LinkProviders(ctx, MachineGrant{})
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			// A probe catalog whose answer leaves exactly free bytes.
			pad := 1000
			probe := func() {
				t.Helper()
				c := fmt.Sprintf(`{"models":[{"id":"a","description":%q,"efforts":[]}]}`, strings.Repeat("X", pad))
				if err := s.SaveCatalog(ctx, "codex", "fp", []byte(c)); err != nil {
					t.Fatal(err)
				}
			}
			probe()
			pad += federation.MaxBody - free - encodedSize(sent())
			probe()
			if n := encodedSize(sent()); n != federation.MaxBody-free {
				t.Fatalf("baseline is %d bytes, want %d", n, federation.MaxBody-free)
			}
			codex := func(list ProviderList) []byte {
				t.Helper()
				i := slices.IndexFunc(list.Providers, func(p ProviderView) bool { return p.Name == "codex" })
				b, _ := json.Marshal(list.Providers[i].Adapter)
				return b
			}
			var before ProviderList
			if err := json.Unmarshal(sent().List, &before); err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal([]map[string]any{{"id": "model", "category": "model", "type": "select", "currentValue": "a",
				"options": []map[string]string{{"value": "a"}, {"value": "s", "name": "S", "description": strings.Repeat("Y", 300)}}}})
			tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "codex", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			c, err := s.Context(ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsConfig, Config: map[string]json.RawMessage{"configOptions": b}}}); err != nil {
				t.Fatal(err)
			}
			local, err := svc.Providers(ctx, Agent)
			if err != nil {
				t.Fatal(err)
			}
			if a := codex(local); !strings.Contains(string(a), `"id":"s"`) {
				t.Fatalf("the local listing lacks the added model: %s", a)
			}
			client := federation.NewClient(roundTrip(func(r *http.Request) (*http.Response, error) {
				var body bytes.Buffer
				if err := EncodeJSON(&body, sent()); err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(&body)}, nil
			}), "target", "source")
			got, err := client.Providers(ctx, "")
			if err != nil {
				t.Fatalf("the paired client cannot read the answer: %v", err)
			}
			var after ProviderList
			if err := json.Unmarshal(got.List, &after); err != nil {
				t.Fatal(err)
			}
			if a, b := codex(after), codex(before); !bytes.Equal(a, b) {
				t.Fatalf("the answer with no room for the addition differs from the one without it:\n%.300s\n%.300s", a, b)
			}
		})
	}
}
