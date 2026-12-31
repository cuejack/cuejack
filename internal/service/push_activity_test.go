package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/task"
)

// hookedPush is a push worker whose Kick runs a hook: the service kicks
// it after a write and before it builds the answer, so a test can put
// another write of the device exactly there.
type hookedPush struct{ kick func() }

func (p hookedPush) Health() PushHealth { return PushHealth{State: PushReady} }
func (p hookedPush) Kick() {
	if p.kick != nil {
		p.kick()
	}
}
func (p hookedPush) Reload() bool { return true }
func (p hookedPush) Activity(context.Context) (ActivityContent, error) {
	return ActivityContent{V: ActivityVersion}, nil
}

func pairedPhone(t *testing.T, s *task.Store) string {
	t.Helper()
	ctx := context.Background()
	code := task.TokenHash("synthetic")
	if _, err := s.EnrollDevice(ctx, "phone", code, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	d, _, err := s.PairDevice(ctx, code, "", strings.Repeat("ef", 32))
	if err != nil {
		t.Fatal(err)
	}
	return d.ID
}

// Another write of the device lands before each answer is built, for an
// activity write and for an alert token's write.
func TestPushAnswerIsOneLedgerState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	token, other := redact.NewSecret(strings.Repeat("ab", 32)), redact.NewSecret(strings.Repeat("cd", 32))
	seq := func(n int64) *int64 { return &n }

	// An activity registration at 1; its end at 2 lands before the answer.
	svc, st := open(t)
	id := pairedPhone(t, st)
	svc.SetPush(hookedPush{kick: func() {
		if _, err := st.EndActivity(ctx, id, "act", 2); err != nil {
			t.Error(err)
		}
	}})
	got, err := svc.RegisterActivity(ctx, Owner, id, PushActivityRegistration{Activity: "act", Token: token, Environment: task.PushProduction, Seq: seq(1)})
	if err != nil || got.Seq != 1 || got.Outcome != PushApplied || !got.Activity.Active || got.Activity.Activity != "act" || got.Registered {
		t.Fatalf("the answer of the registration at 1: %+v %v", got, err)
	}
	svc.SetPush(hookedPush{})
	if now, err := svc.PushState(ctx, Owner, id); err != nil || now.Seq != 2 || now.Activity.Active || now.Activity.Activity != "" || now.Activity.Content == nil {
		t.Fatalf("the read after both writes: %+v %v", now, err)
	}

	// An alert registration at 3; an activity registration at 4 lands
	// before the answer: the answer has no activity and the number 3.
	svc.SetPush(hookedPush{kick: func() {
		if _, err := st.RegisterActivity(ctx, id, "act-2", other, task.PushSandbox, 4); err != nil {
			t.Error(err)
		}
	}})
	got, err = svc.RegisterPush(ctx, Owner, id, PushRegistration{Token: token, Environment: task.PushProduction, Seq: seq(3)})
	if err != nil || got.Seq != 3 || got.Outcome != PushApplied || !got.Registered || got.Activity.Active || got.Activity.Activity != "" {
		t.Fatalf("the answer of the alert registration at 3: %+v %v", got, err)
	}
	svc.SetPush(hookedPush{})
	// A late write is superseded with the record that holds: both parts
	// and the number are of one read.
	got, err = svc.EndActivity(ctx, Owner, id, PushActivityEnd{Activity: "act-2", Seq: seq(2)})
	if err != nil || got.Seq != 4 || got.Outcome != PushSuperseded || !got.Registered || !got.Activity.Active || got.Activity.Activity != "act-2" {
		t.Fatalf("a late end: %+v %v", got, err)
	}
}

func TestActivityCallsAreOwnerOnly(t *testing.T) {
	t.Parallel()
	svc, st := open(t)
	ctx := context.Background()
	id := pairedPhone(t, st)
	one := int64(1)
	if _, err := svc.RegisterActivity(ctx, Agent, id, PushActivityRegistration{Activity: "act", Token: redact.NewSecret(strings.Repeat("ab", 32)), Environment: task.PushProduction, Seq: &one}); err == nil {
		t.Fatal("an agent registered an activity")
	}
	if _, err := svc.EndActivity(ctx, Agent, id, PushActivityEnd{Activity: "act", Seq: &one}); err == nil {
		t.Fatal("an agent ended an activity")
	}
	if a, err := st.ActivityOf(ctx, id); err != nil || a.Seq != 0 || a.Activity != "" {
		t.Fatalf("an agent's call changed the device: %+v %v", a, err)
	}
}
