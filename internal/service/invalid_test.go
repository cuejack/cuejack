package service

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// TestRefusalsNameEachCause: an invalid delegate or message names each
// field that broke a rule, its value as given, what the context has and
// the next step.
func TestRefusalsNameEachCause(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	repo := gitRepo(t)
	wt, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "wt", Profile: "fake", Brief: "b", Cwd: repo})
	if err != nil || wt.Workspace == nil || wt.Workspace.Base != "main" {
		t.Fatalf("worktree context: %+v %v", wt.Workspace, err)
	}
	plain := delegate(t, svc, "me", "plain")
	off, on := false, true
	other := t.TempDir()
	long := strings.Repeat("k", 300)
	for _, c := range []struct {
		name string
		in   DelegateRequest
		want string
	}{
		{"base differs", DelegateRequest{ContextID: wt.ContextID, Base: "merge/ip"},
			"base merge/ip does not match this context's base main. A context keeps its base. " +
				"To work from another base, have the executor rebase, or delegate a new context."},
		{"several differ", DelegateRequest{ContextID: plain.ContextID, Cwd: other, Worktree: &on},
			"cwd " + other + " does not match this context's cwd " + plain.Cwd + ". " +
				"worktree true does not match this context's worktree false. " +
				"A context keeps its cwd. Leave out cwd, or delegate a new context without contextId. " +
				"A context keeps its workspace. Leave out worktree, or delegate a new context without contextId."},
		{"no worktree base", DelegateRequest{ContextID: plain.ContextID, Base: "main"},
			"base main does not apply: this context has no worktree base. Leave out base, or delegate a new context with a worktree."},
		{"workspace differs", DelegateRequest{ContextID: plain.ContextID, Workspace: "w"},
			"workspace w does not match this context's workspace " + plain.Workspace.Name + ". " +
				"A context keeps its workspace. Leave out workspace, or delegate a new context without contextId."},
		{"new only", DelegateRequest{ContextID: wt.ContextID, Branch: "topic/green", KeepSession: &off},
			"branch topic/green and keepSession false do not go with contextId. branch names the branch of a new worktree. " +
				"Remove branch: the workspace has its branch, or there is none. keepSession applies only to a new context on this machine: " +
				"a context keeps the choice it was created with, and another machine's own settings decide there."},
		{"missing cwd", DelegateRequest{Profile: "fake"}, "Give cwd: the absolute directory where a new context works."},
		{"several new", DelegateRequest{Profile: "fake", Cwd: other, Key: long, ReferenceTaskIDs: make([]string, 33)},
			"key has 300 bytes. The limit is 256 bytes. referenceTaskIds has 33 items. The limit is 32."},
		{"peer", DelegateRequest{To: "someone", Cwd: other, Base: "main"},
			"cwd " + other + " and base main do not go with to. A task for a peer takes only to, brief and title: the peer works where it already is, " +
				"with its own settings. To start an executor, give provider or profile and cwd instead of to."},
	} {
		c.in.Originator = "me"
		if c.in.Brief == "" {
			c.in.Brief = "b"
		}
		_, err := svc.Delegate(ctx, Agent, c.in)
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != c.want {
			t.Errorf("%s: %v\nwant %s", c.name, err, c.want)
		}
	}
	// A swarm names each member's field by its place.
	swarm := DelegateRequest{Originator: "me", Brief: "b", Cwd: other, Model: "m", Finalizer: Of("z"), Members: MemberList{Set: true,
		Members: []MemberRequest{{Name: Of("all"), Profile: Of("fake")}, {Name: Of("a")}, {Name: Of("a"), Profile: Of("fake")}}}}
	_, err = svc.Delegate(ctx, Agent, swarm)
	want := "model m does not go with members. A swarm is always new work on this machine. " +
		"Give provider, profile, model, effort, mode and speed in each member, not on the call."
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != want {
		t.Errorf("swarm call: %v\nwant %s", err, want)
	}
	swarm.Model = ""
	_, err = svc.Delegate(ctx, Agent, swarm)
	want = "members[0].name all is not valid. A member's name is 1 to 32 letters, digits, _ or -, starts with a letter or digit, and is not all. " +
		"Give members[1].provider or members[1].profile: each member needs one. The providers tool lists them. " +
		"members[2].name a is given twice. Each member's name must differ, also after count (NAME-1 to NAME-N). " +
		"finalizer z names no member. Give the name of one member (with count, NAME-1 to NAME-N), or omit finalizer for the first."
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != want {
		t.Errorf("swarm members: %v\nwant %s", err, want)
	}
	// After a repeated name the finalizer is looked up among every name.
	_, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Brief: "b", Cwd: other, Finalizer: Of("integrator-2"),
		Members: MemberList{Set: true, Members: []MemberRequest{{Name: Of("integrator-1"), Profile: Of("fake")},
			{Name: Of("integrator"), Count: Of(2), Profile: Of("fake")}}}})
	want = "members[1].name integrator-1 is given twice. Each member's name must differ, also after count (NAME-1 to NAME-N)."
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != want {
		t.Errorf("swarm repeat: %v\nwant %s", err, want)
	}
	// A count out of range is named alone: no repeat, total or finalizer
	// is judged on names that were not made (a negative count the service
	// refuses before the ledger).
	for _, c := range []struct {
		name      string
		members   []MemberRequest
		finalizer Given[string]
		want      string
	}{
		{"count over and 32", []MemberRequest{{Name: Of("integrator"), Count: Of(32), Profile: Of("fake")}, {Name: Of("integrator-1"), Count: Of(33), Profile: Of("fake")}}, Given[string]{},
			"members[1].count 33 is not valid. count is a whole number from 1 to 32."},
		{"once and count over", []MemberRequest{{Name: Of("integrator"), Profile: Of("fake")}, {Name: Of("integrator"), Count: Of(33), Profile: Of("fake")}}, Given[string]{},
			"members[1].count 33 is not valid. count is a whole number from 1 to 32."},
		{"negative and finalizer", []MemberRequest{{Name: Of("a"), Count: Of(-1), Profile: Of("fake")}}, Of("a-2"),
			"count is a whole number of at least 1. Omit it for one member."},
	} {
		_, err = svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Brief: "b", Cwd: other, Finalizer: c.finalizer,
			Members: MemberList{Set: true, Members: c.members}})
		if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != c.want {
			t.Errorf("swarm %s: %v\nwant %s", c.name, err, c.want)
		}
	}
	_, err = svc.Message(ctx, Agent, plain.ID, MessageRequest{Originator: "me", Key: long, Text: "x"})
	if e := (*Error)(nil); !errors.As(err, &e) || e.Code != InvalidArgument || e.Message != "key has 300 bytes. The limit is 256 bytes." {
		t.Errorf("message key: %v", err)
	}
}

// A refusal that quotes a schema's own long text still fits the body the
// client reads, and keeps the field's position.
func TestErrorFitsItsBody(t *testing.T) {
	t.Parallel()
	for _, n := range []int{10, 2100, 100_000} {
		for _, char := range []string{"a", "<", "\u00e9"} {
			long := strings.Repeat(char, n)
			e := (&Error{Code: InvalidArgument, Message: "field: " + long, Field: &FieldRefusal{Position: 7, Name: long, Problem: long}}).Fitted()
			var b bytes.Buffer
			if err := EncodeJSON(&b, e); err != nil || b.Len() > MaxErrorBody || e.Field.Position != 7 || e.Field.Problem == "" {
				t.Errorf("%d of %q: %d bytes, %+v %v", n, char, b.Len(), e.Field.Position, err)
			}
			if e.Field.Name != "" && e.Field.Name != long {
				t.Errorf("%d of %q: the name is cut", n, char)
			}
		}
	}
}
