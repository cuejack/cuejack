package task

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/redact"
)

// regActivity and endActivity are the writes with the activity part of
// their answer.
func regActivity(s *Store, ctx context.Context, id, activity string, token redact.Secret, env string, seq int64) (ActivityDevice, error) {
	d, err := s.RegisterActivity(ctx, id, activity, token, env, seq)
	return d.Activity, err
}

func endActivity(s *Store, ctx context.Context, id, activity string, seq int64) (ActivityDevice, error) {
	d, err := s.EndActivity(ctx, id, activity, seq)
	return d.Activity, err
}

// sameActivity compares two activity records.
func sameActivity(a, b ActivityDevice) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Token.Equal(b.Token) && a.Env == b.Env && a.Activity == b.Activity && a.StartedAt == b.StartedAt && a.Seq == b.Seq
}

func TestActivityWritesGoByNumber(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	d := pairedDevice(t, f.s, "phone")
	first, err := regActivity(f.s, ctx, d.ID, "act-1", pushToken(1), PushProduction, 10)
	if err != nil || first.Seq != 10 || first.Activity != "act-1" || !first.Token.Equal(pushToken(1)) || first.StartedAt == "" {
		t.Fatalf("first registration: %+v %v", first, err)
	}
	// An older and an equal number change nothing.
	for _, seq := range []int64{9, 10} {
		got, err := regActivity(f.s, ctx, d.ID, "act-2", pushToken(2), PushSandbox, seq)
		if err != nil || !sameActivity(got, first) {
			t.Fatalf("a write with number %d changed the activity: %+v %v", seq, got, err)
		}
	}
	// A new token of the same activity keeps its start.
	time.Sleep(2 * time.Millisecond)
	rotated, err := regActivity(f.s, ctx, d.ID, "act-1", pushToken(3), PushProduction, 11)
	if err != nil || rotated.StartedAt != first.StartedAt || !rotated.Token.Equal(pushToken(3)) || rotated.Seq != 11 {
		t.Fatalf("a new token of the same activity: %+v %v", rotated, err)
	}
	// Another activity replaces it and starts now.
	next, err := regActivity(f.s, ctx, d.ID, "act-2", pushToken(4), PushSandbox, 12)
	if err != nil || next.Activity != "act-2" || next.StartedAt == first.StartedAt || next.Env != PushSandbox {
		t.Fatalf("another activity: %+v %v", next, err)
	}
	// One number for the device: the alert token's write must pass it,
	// and it then holds the activity's later writes back.
	if got, err := f.s.RegisterPush(ctx, d.ID, pushToken(7), PushProduction, 12); err != nil || !got.Token.Empty() {
		t.Fatalf("an alert registration at the activity's number was applied: %+v %v", got, err)
	}
	if got, err := f.s.RegisterPush(ctx, d.ID, pushToken(7), PushProduction, 13); err != nil || !got.Token.Equal(pushToken(7)) || got.Seq != 13 {
		t.Fatalf("an alert registration above it: %+v %v", got, err)
	}
	if got, err := endActivity(f.s, ctx, d.ID, "act-2", 13); err != nil || got.Activity != "act-2" {
		t.Fatalf("an end at the alert write's number was applied: %+v %v", got, err)
	}
	// The alert token's writes leave the activity as it is.
	if got, err := f.s.UnregisterPush(ctx, d.ID, 14); err != nil || got.Seq != 14 {
		t.Fatal(got, err)
	}
	if got, err := f.s.ActivityOf(ctx, d.ID); err != nil || got.Activity != "act-2" || !got.Token.Equal(pushToken(4)) {
		t.Fatalf("an unregister changed the activity: %+v %v", got, err)
	}
	for _, bad := range []func() error{
		func() error {
			_, err := regActivity(f.s, ctx, d.ID, "", pushToken(1), PushProduction, 20)
			return err
		},
		func() error {
			_, err := regActivity(f.s, ctx, d.ID, "a b", pushToken(1), PushProduction, 20)
			return err
		},
		func() error { _, err := regActivity(f.s, ctx, d.ID, "act", pushToken(1), "other", 20); return err },
		func() error {
			_, err := regActivity(f.s, ctx, d.ID, "act", pushToken(1), PushProduction, MaxPushSeq+1)
			return err
		},
		func() error { _, err := endActivity(f.s, ctx, d.ID, "act", -1); return err },
	} {
		if err := bad(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("a write that is not valid: %v", err)
		}
	}
	if _, err := regActivity(f.s, ctx, "dev_unknown", "act", pushToken(1), PushProduction, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown device: %v", err)
	}
}

func TestActivityEndNamesItsActivity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	d := pairedDevice(t, f.s, "phone")
	if _, err := regActivity(f.s, ctx, d.ID, "old", pushToken(1), PushProduction, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := regActivity(f.s, ctx, d.ID, "new", pushToken(2), PushProduction, 2); err != nil {
		t.Fatal(err)
	}
	got, err := endActivity(f.s, ctx, d.ID, "old", 3)
	if err != nil || got.Seq != 3 || got.Activity != "new" || !got.Token.Equal(pushToken(2)) {
		t.Fatalf("a late end of the old activity: %+v %v", got, err)
	}
	got, err = endActivity(f.s, ctx, d.ID, "new", 4)
	if err != nil || got.Seq != 4 || got.Activity != "" || !got.Token.Empty() || got.StartedAt != "" || got.Env != "" {
		t.Fatalf("the end of the current activity: %+v %v", got, err)
	}
	// A registration still on its way has a smaller number.
	if got, err = regActivity(f.s, ctx, d.ID, "new", pushToken(2), PushProduction, 2); err != nil || got.Activity != "" {
		t.Fatalf("an older registration came back after the end: %+v %v", got, err)
	}
}

func TestActivityTokenEndAndDeviceEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	d := pairedDevice(t, f.s, "phone")
	reg, err := regActivity(f.s, ctx, d.ID, "act", pushToken(1), PushProduction, 1)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := f.s.ActivityDevices(ctx, time.Now(), time.Hour); err != nil || len(list) != 1 || !sameActivity(list[0], reg) {
		t.Fatalf("the devices with an activity: %+v %v", list, err)
	}
	if list, err := f.s.ActivityDevices(ctx, time.Now().Add(2*time.Hour), time.Hour); err != nil || len(list) != 0 {
		t.Fatalf("a device not used within the bound is listed: %+v %v", list, err)
	}
	if ok, err := f.s.EndActivityToken(ctx, d.ID, pushToken(9)); err != nil || ok {
		t.Fatalf("an answer about another token ended this one: %v %v", ok, err)
	}
	if ok, err := f.s.EndActivityToken(ctx, d.ID, pushToken(1)); err != nil || !ok {
		t.Fatalf("the token was not ended: %v %v", ok, err)
	}
	got, err := f.s.ActivityOf(ctx, d.ID)
	if err != nil || !got.Token.Empty() || got.Env != "" || got.Activity != "act" || got.StartedAt != reg.StartedAt || got.Seq != 1 {
		t.Fatalf("after the token's end: %+v %v", got, err)
	}
	if list, err := f.s.ActivityDevices(ctx, time.Now(), time.Hour); err != nil || len(list) != 0 {
		t.Fatalf("an ended activity takes updates: %+v %v", list, err)
	}
	time.Sleep(2 * time.Millisecond)
	if got, err = regActivity(f.s, ctx, d.ID, "act", pushToken(2), PushProduction, 2); err != nil || got.StartedAt != reg.StartedAt {
		t.Fatalf("the same activity again started its time again: %+v %v", got, err)
	}
	if _, err := f.s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = f.s.ActivityOf(ctx, d.ID); err != nil || got.Activity != "" || !got.Token.Empty() || got.StartedAt != "" {
		t.Fatalf("a revoked device keeps its activity: %+v %v", got, err)
	}
	if _, err := regActivity(f.s, ctx, d.ID, "act", pushToken(3), PushProduction, 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoked device registered an activity: %v", err)
	}
}
