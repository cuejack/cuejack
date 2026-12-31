package local

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// highConfig is a claude provider whose seed has a mode that skips the
// owner's approvals.
var highConfig = host.Config{Providers: map[string]host.Provider{"claude": {Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}},
	Seeds: map[string]harness.Catalog{"claude": {CuejackDefaultMode: "default", Modes: []harness.Choice{{ID: "default"}, {ID: "bypassPermissions", HighPermission: true}}}}}

// connected makes a connected agent on d with the scope given and joins a
// handle; it returns the handle's originator and a context fenced to it.
func connected(t *testing.T, d *fedDaemon, allMacs bool, risky string) (string, context.Context) {
	t.Helper()
	ctx := context.Background()
	s := d.svc.Load()
	g, err := s.CreateGrant(ctx, service.Owner, service.GrantRequest{Name: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetGrantScope(ctx, service.Owner, g.ID, service.GrantScopeRequest{AllMacs: allMacs, Risky: risky}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return j.Originator, service.WithJoined(ctx, service.BindRequest{Handle: j.Handle, Connection: "grant:" + g.ID, Grant: g.ID})
}

// A request to another machine carries the chain's level, and that
// machine admits the mode it resolves now.
func TestRemoteRequestCarriesTheLevel(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.opts.Config = highConfig
	r := runOf(t, a, b)
	s := a.svc.Load()
	me, fenced := connected(t, a, true, task.RiskyAsk)
	call := service.DelegateRequest{Originator: me, Machine: "b", Provider: "claude", Mode: "bypassPermissions", Cwd: r.proj, Brief: "explicit", Key: "explicit", Worktree: new(bool)}
	if _, err := s.Delegate(fenced, service.Agent, call); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("explicit high mode: %v", err)
	}
	a.faults.setRewrite(federation.ProvidersPath, func(raw []byte) []byte {
		owner := b.owner()
		settings, e := owner.Settings(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = owner.UpdateSettings(ctx, service.SettingsPatch{Revision: &settings.Revision, DefaultModes: map[string]string{"claude": "bypassPermissions"}}); e != nil {
			t.Fatal(e)
		}
		return raw
	})
	call.Key, call.Mode, call.Brief = "changed-default", "", "after the default changed"
	if _, err := s.Delegate(fenced, service.Agent, call); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("B ran its new high default under Ask me: %v", err)
	}
	for _, tk := range b.tasks() {
		if tk.HighPermission {
			t.Fatalf("B recorded a high-permission task: %+v", tk)
		}
	}
	a.faults.setRewrite("", nil)
	// A safe mode passes and B records the carried origin with it.
	call.Key, call.Mode, call.Brief = "safe", "default", "safe"
	if _, err := s.Delegate(fenced, service.Agent, call); err != nil {
		t.Fatal(err)
	}
	st, err := task.Open(filepath.Join(b.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var bt service.Task
	for _, tk := range b.tasks() {
		if tk.Brief == "safe" {
			bt = tk
		}
	}
	o, err := st.ContextOrigin(ctx, bt.ContextID)
	if err != nil || o.Risky != task.RiskyAsk || !o.AllMacs || o.Grant != "" {
		t.Fatalf("B's origin of %s: %+v %v", bt.ContextID, o, err)
	}
}

// Over federation, an executor of a connected agent whose grant reaches
// only this Mac delegates to another machine from its own session (nested
// delegation on); the chain's origin refuses it as the agent's own call is
// refused.
func TestNestedExecutorKeepsAllMacsOff(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config, b.opts.Config = highConfig, highConfig
	r := runOf(t, a, b)
	s := a.svc.Load()
	me, fenced := connected(t, a, false, task.RiskyAgents)
	parent, err := s.Delegate(fenced, service.Agent, service.DelegateRequest{Originator: me, Provider: "claude", Brief: "parent", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	call := service.DelegateRequest{Originator: me, Machine: "b", Provider: "claude", Cwd: r.proj, Brief: "direct", Worktree: new(bool)}
	if _, err = s.Delegate(fenced, service.Agent, call); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("direct: %v", err)
	}
	st, err := task.Open(filepath.Join(a.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := st.Context(ctx, parent.ContextID)
	inc, err := st.SetIncarnation(ctx, c.SessionID, "inc_parent")
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	nested := service.WithExecutorSession(ctx, inc)
	call.Originator, call.Brief = "claude:synthetic-child-session", "nested"
	if _, err = s.Delegate(nested, service.Agent, call); service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("the nested executor reached machine b: %v", err)
	}
}

// A context on another machine follows the sending grant's scope now.
// After the owner narrows the grant from Never ask, the next message makes
// B's root context record the narrowed level.
func TestRemoteContextFollowsTheGrant(t *testing.T) {
	pairParallel(t)
	for _, risky := range []string{task.RiskyAsk, task.RiskyAgents} {
		t.Run(risky, func(t *testing.T) {
			ctx := context.Background()
			a, b := newFedDaemon(t), newFedDaemon(t)
			b.opts.Config = highConfig
			r := runOf(t, a, b)
			s := a.svc.Load()
			me, fenced := connected(t, a, true, task.RiskyNever)
			bind, _ := service.JoinedFrom(fenced)
			tk, err := s.Delegate(fenced, service.Agent, service.DelegateRequest{Originator: me, Machine: "b", Provider: "claude", Mode: "default", Cwd: r.proj, Brief: "remote", Key: "remote", Worktree: new(bool)})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.SetGrantScope(ctx, service.Owner, bind.Grant, service.GrantScopeRequest{AllMacs: false, Risky: risky}); err != nil {
				t.Fatal(err)
			}
			// The grant reaches only this Mac now: refused here.
			_, err = s.Message(fenced, service.Agent, tk.ID, service.MessageRequest{Originator: me, Text: "go on", Key: "after-off"})
			if service.CodeOf(err) != service.PermissionDenied {
				t.Fatalf("all Macs off: %v", err)
			}
			// All Macs again, still narrowed: B has the old level until an
			// accepted request records the new one.
			if _, err = s.SetGrantScope(ctx, service.Owner, bind.Grant, service.GrantScopeRequest{AllMacs: true, Risky: risky}); err != nil {
				t.Fatal(err)
			}
			st, err := task.Open(filepath.Join(b.dir, "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			var bt service.Task
			for _, x := range b.tasks() {
				if x.Brief == "remote" {
					bt = x
				}
			}
			o, err := st.ContextOrigin(ctx, bt.ContextID)
			if err != nil || o.Risky != task.RiskyNever {
				t.Fatalf("B's root after the refused request: %+v %v", o, err)
			}
			// An accepted request records the narrowed level.
			if _, err = s.Message(fenced, service.Agent, tk.ID, service.MessageRequest{Originator: me, Text: "go on", Delivery: task.DeliveryQueue, Key: "text"}); err != nil {
				t.Fatal(err)
			}
			if o, err = st.ContextOrigin(ctx, bt.ContextID); err != nil || o.Risky != risky {
				t.Fatalf("B's root after an accepted request: %+v %v", o, err)
			}
		})
	}
}

// scopedExecRun is two daemons whose B runs synthetic executors (profile
// fake) and has a claude provider with a high-permission mode, and a
// connected agent on A with Never ask and all Macs.
func scopedExecRun(t *testing.T) (*fedRun, string, context.Context, string) {
	t.Helper()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.execute()
	b.opts.Config.Providers, b.opts.Config.Seeds = highConfig.Providers, highConfig.Seeds
	r := runOf(t, a, b)
	me, fenced := connected(t, a, true, task.RiskyNever)
	bind, _ := service.JoinedFrom(fenced)
	return r, me, fenced, bind.Grant
}

// rootLevel is the level B's chain root of task id holds, and whether B's
// executor of that context may start a high-permission child.
func rootLevel(t *testing.T, r *fedRun, id string) (string, error) {
	t.Helper()
	ctx := context.Background()
	b := r.onB(t)
	tk, err := b.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	o, err := b.ContextOrigin(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	inc, err := b.SetIncarnation(ctx, c.SessionID, "inc_probe_"+tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.b.svc.Load().Delegate(service.WithExecutorSession(ctx, inc), service.Agent, service.DelegateRequest{Originator: "claude:b-executor",
		Provider: "claude", Mode: "bypassPermissions", Brief: "nested high", Cwd: r.proj, Worktree: new(bool), Key: "nested-" + o.Risky})
	return o.Risky, err
}

// Every accepted control of the chain (a plain-text message, a cancel, an
// accept) records the grant's level as narrowed on B's root, so B's
// executor can no longer start a high-permission child.
func TestEveryControlCarriesTheLevel(t *testing.T) {
	pairParallel(t)
	for _, kind := range []string{"text", "cancel", "accept"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			r, me, fenced, grant := scopedExecRun(t)
			s := r.a.svc.Load()
			brief := "idle one"
			if kind == "accept" {
				brief = "fake:report done"
			}
			tk, err := s.Delegate(fenced, service.Agent, service.DelegateRequest{Originator: me, Key: "k", Machine: "b", Profile: "fake", Cwd: r.proj, Brief: brief, Worktree: &off})
			if err != nil {
				t.Fatal(err)
			}
			eventually(t, "the task settles", func() bool {
				d, err := s.Task(fenced, service.Agent, tk.ID, service.TaskQuery{Originator: me})
				return err == nil && (d.State == task.InputRequired || d.State == task.Completed)
			})
			if level, err := rootLevel(t, r, tk.ID); level != task.RiskyNever || err != nil {
				t.Fatalf("before: %s %v", level, err)
			}
			if _, err := s.SetGrantScope(ctx, service.Owner, grant, service.GrantScopeRequest{AllMacs: true, Risky: task.RiskyAsk}); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "text":
				_, err = s.Message(fenced, service.Agent, tk.ID, service.MessageRequest{Originator: me, Key: "m", Text: "more", Delivery: task.DeliveryQueue})
			case "cancel":
				_, err = s.Cancel(fenced, service.Agent, tk.ID, service.CancelRequest{Originator: me, Reason: "stop"})
			case "accept":
				_, err = s.AcceptTasks(fenced, service.Agent, service.AcceptRequest{Originator: me, TaskIDs: []string{tk.ID}})
			}
			if err != nil {
				t.Fatal(err)
			}
			level, err := rootLevel(t, r, tk.ID)
			if level != task.RiskyAsk || service.CodeOf(err) != service.PermissionDenied {
				t.Fatalf("after %s: root %s, nested high %v", kind, level, err)
			}
		})
	}
}

// A request sent under Never ask that reaches B only after a newer one
// under Ask me changes nothing: its fence fails (the task moved on), and
// B's root keeps Ask me. The fence refuses first, so this test does not
// reach the revision ordering; TestCarriedLevelFollowsTheSender proves
// that an older revision never restores an older level.
func TestStaleControlKeepsTheNewerLevel(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r, me, fenced, grant := scopedExecRun(t)
	s := r.a.svc.Load()
	tk, err := s.Delegate(fenced, service.Agent, service.DelegateRequest{Originator: me, Key: "k", Machine: "b", Profile: "fake", Cwd: r.proj, Brief: "idle one", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	b := r.onB(t)
	var first string
	eventually(t, "the first turn ends", func() bool {
		d, err := s.Task(fenced, service.Agent, tk.ID, service.TaskQuery{Originator: me})
		first = d.AttemptID
		return err == nil && d.State == task.InputRequired
	})
	err = r.delayed(t, func() error {
		_, err := s.Message(fenced, service.Agent, tk.ID, service.MessageRequest{Originator: me, Text: "late, sent under never", Delivery: task.DeliveryQueue})
		return err
	}, func() {
		if _, err := s.SetGrantScope(ctx, service.Owner, grant, service.GrantScopeRequest{AllMacs: true, Risky: task.RiskyAsk}); err != nil {
			t.Fatal(err)
		}
		// An interrupt is never held, so it does not wait behind the
		// delayed message.
		if _, err := s.Message(fenced, service.Agent, tk.ID, service.MessageRequest{Originator: me, Key: "m2", Text: "next turn", Delivery: task.DeliveryInterrupt}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the next attempt", func() bool {
			x, err := b.Get(ctx, tk.ID)
			return err == nil && x.AttemptID != first && x.State == task.InputRequired
		})
	})
	if service.CodeOf(err) != service.Conflict {
		t.Fatalf("the stale request: %v", err)
	}
	if level, err := rootLevel(t, r, tk.ID); level != task.RiskyAsk || service.CodeOf(err) != service.PermissionDenied {
		t.Fatalf("after the stale request: root %s, nested high %v", level, err)
	}
}
