package service

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
)

func TestKeepSessionResolution(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	keeper := fixtureProfile
	keeper.Name, keeper.KeepSession = "keeper", &yes
	s := openFresh(t)
	svc := New(s, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile, keeper}), nil)
	ctx := context.Background()
	n := 0
	keep := func(profile string, call *bool) *bool {
		t.Helper()
		n++
		tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: string(rune('a' + n)), Profile: profile, Brief: "b", Cwd: t.TempDir(),
			Worktree: new(bool), KeepSession: call})
		if err != nil {
			t.Fatal(err)
		}
		if tk.HarnessSession == nil {
			t.Fatal("no harness session choice on the task")
		}
		return tk.HarnessSession.Keep
	}
	for _, c := range []struct {
		profile string
		call    *bool
		want    bool
	}{{"fake", nil, false}, {"keeper", nil, true}, {"keeper", &no, false}, {"fake", &yes, true}} {
		if got := keep(c.profile, c.call); got == nil || *got != c.want {
			t.Fatalf("%s call %v: keep = %v, want %v", c.profile, c.call, got, c.want)
		}
	}
	first, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "orig", Key: "first", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := svc.Settings(ctx, Owner)
	if _, err := svc.UpdateSettings(ctx, Agent, SettingsPatch{Revision: &cur.Revision, KeepExecutorSessions: &yes}); CodeOf(err) != PermissionDenied {
		t.Fatalf("an agent changed the setting: %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &cur.Revision, KeepExecutorSessions: &yes}); err != nil {
		t.Fatal(err)
	}
	if got := keep("fake", nil); got == nil || !*got {
		t.Fatal("the owner's setting did not apply")
	}
	if got := keep("keeper", &no); got == nil || *got {
		t.Fatal("the call did not override the owner's setting")
	}
	if c, _ := s.Context(ctx, first.ContextID); c.HarnessSession == nil || c.HarnessSession.Keep == nil || *c.HarnessSession.Keep {
		t.Fatalf("an earlier context changed with the setting: %+v", c.HarnessSession)
	}
}

// keepSession goes only with a new context on this machine; a repeat that
// changes it conflicts like any other field.
func TestKeepSessionRefusals(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	yes := true
	tk := delegate(t, svc, "orig", "first")
	for _, in := range []DelegateRequest{
		{Originator: "orig", Key: "c", ContextID: tk.ContextID, Brief: "b", KeepSession: &yes},
		{Originator: "orig", Key: "p", To: "someone", Brief: "b", KeepSession: &yes},
		{Originator: "orig", Key: "m", Machine: "other", Provider: "claude", Cwd: "/w", Brief: "b", KeepSession: &yes},
	} {
		if _, err := svc.Delegate(ctx, Agent, in); CodeOf(err) != InvalidArgument {
			t.Fatalf("%+v: %v", in, err)
		}
	}
	in := DelegateRequest{Originator: "orig", Key: "k", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}
	if _, err := svc.Delegate(ctx, Agent, in); err != nil {
		t.Fatal(err)
	}
	in.KeepSession = &yes
	if _, err := svc.Delegate(ctx, Agent, in); CodeOf(err) != Conflict {
		t.Fatalf("a repeat with another keepSession: %v", err)
	}
}

// Purge is the owner's, and unavailable without an executor.
func TestPurgeIsOwnerOnly(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	if _, err := svc.PurgeCandidates(ctx, Agent, PurgeRequest{}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.PurgeOne(ctx, Agent, "ses_x", PurgeRequest{}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	if _, err := svc.PurgeCandidates(ctx, Owner, PurgeRequest{}); CodeOf(err) != Unavailable {
		t.Fatal(err)
	}
}
