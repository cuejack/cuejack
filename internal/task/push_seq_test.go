package task

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// pushWriteCase is one push write of a device: a registration of a
// token, or an unregister, with its number.
type pushWriteCase struct {
	seq   int64
	token int // 0: unregister
}

func (w pushWriteCase) run(ctx context.Context, s *Store, id string) (PushDevice, error) {
	if w.token == 0 {
		return s.UnregisterPush(ctx, id, w.seq)
	}
	return s.RegisterPush(ctx, id, pushToken(w.token), PushSandbox, w.seq)
}

func (w pushWriteCase) holds(d PushDevice) bool {
	if d.Seq != w.seq {
		return false
	}
	if w.token == 0 {
		return d.Token.Empty() && d.Env == "" && d.At == ""
	}
	return d.Token.Equal(pushToken(w.token)) && d.Env == PushSandbox && d.At != ""
}

func permutations(n int) [][]int {
	if n == 1 {
		return [][]int{{0}}
	}
	var out [][]int
	for _, p := range permutations(n - 1) {
		for at := 0; at <= len(p); at++ {
			q := append(append(append([]int{}, p[:at]...), n-1), p[at:]...)
			out = append(out, q)
		}
	}
	return out
}

// Every order of two registrations and two unregisters (24) is run on its own
// device.
func TestPushWritesGoByNumber(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	writes := []pushWriteCase{{seq: 10, token: 1}, {seq: 20}, {seq: 30, token: 2}, {seq: 40}}
	for n, order := range permutations(len(writes)) {
		d := pairedDevice(t, s, fmt.Sprintf("phone-%d", n))
		top := -1
		for _, i := range order {
			w := writes[i]
			got, err := w.run(ctx, s, d.ID)
			if err != nil {
				t.Fatalf("order %v, write %d: %v", order, w.seq, err)
			}
			applied := top < 0 || w.seq > writes[top].seq
			if applied {
				top = i
			}
			if (got.Seq == w.seq) != applied || !writes[top].holds(got) {
				t.Fatalf("order %v, after write %d: %+v, want the write %d (applied %v)", order, w.seq, got, writes[top].seq, applied)
			}
			if read, err := s.PushOf(ctx, d.ID); err != nil || !writes[top].holds(read) {
				t.Fatalf("order %v, after write %d: stored %+v %v", order, w.seq, read, err)
			}
		}
		if top != len(writes)-1 {
			t.Fatalf("order %v ends at write %d", order, writes[top].seq)
		}
	}
}

func TestPushWriteRepeatAndBounds(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d := pairedDevice(t, s, "phone")
	if got, err := s.PushOf(ctx, d.ID); err != nil || got.Seq != 0 {
		t.Fatalf("a new device: %+v %v", got, err)
	}
	// 0 is not greater than a new device's number.
	if got, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, 0); err != nil || !got.Token.Empty() {
		t.Fatalf("a write with 0 was applied: %+v %v", got, err)
	}
	first, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, 7)
	if err != nil || first.Seq != 7 || !first.Token.Equal(pushToken(1)) {
		t.Fatalf("register: %+v %v", first, err)
	}
	for _, repeat := range []pushWriteCase{{seq: 7, token: 1}, {seq: 7, token: 2}, {seq: 7}, {seq: 6}, {seq: 6, token: 3}} {
		got, err := repeat.run(ctx, s, d.ID)
		if err != nil || !got.Token.Equal(first.Token) || got.Env != first.Env || got.At != first.At || got.Seq != first.Seq {
			t.Fatalf("write %+v changed the registration: %+v %v, first %+v", repeat, got, err, first)
		}
	}
	top, err := s.UnregisterPush(ctx, d.ID, MaxPushSeq)
	if err != nil || top.Seq != MaxPushSeq || !top.Token.Empty() {
		t.Fatalf("the greatest number: %+v %v", top, err)
	}
	for _, bad := range []int64{-1, MaxPushSeq + 1} {
		if _, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("register with %d: %v", bad, err)
		}
		if _, err := s.UnregisterPush(ctx, d.ID, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unregister with %d: %v", bad, err)
		}
	}
	if _, err := s.UnregisterPush(ctx, "dev_unknown", 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown device: %v", err)
	}
}

// The ledger has no renewal of a pairing: a new pairing is a new device at 0,
// and it takes the phone's next number, which is greater than every number the
// phone used before.
func TestPushSeqAcrossRevokeAndNewPairing(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	d := pairedDevice(t, s, "phone")
	if _, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, 100); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.EndPushToken(ctx, d.ID, pushToken(1)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// The same number again registers nothing; the next number does.
	if got, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, 100); err != nil || !got.Token.Empty() || got.Seq != 100 {
		t.Fatalf("a repeat after Apple's end: %+v %v", got, err)
	}
	if got, err := s.RegisterPush(ctx, d.ID, pushToken(1), PushSandbox, 101); err != nil || !got.Token.Equal(pushToken(1)) {
		t.Fatalf("the next number: %+v %v", got, err)
	}
	if _, err := s.RevokeDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PushOf(ctx, d.ID); err != nil || !got.Token.Empty() || got.Seq != 101 {
		t.Fatalf("after revoke: %+v %v", got, err)
	}
	for _, w := range []pushWriteCase{{seq: 102, token: 2}, {seq: 103}} {
		if _, err := w.run(ctx, s, d.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a revoked device took write %d: %v", w.seq, err)
		}
	}
	if got, err := s.PushOf(ctx, d.ID); err != nil || got.Seq != 101 {
		t.Fatalf("a refused write changed the number: %+v %v", got, err)
	}
	again := pairedDevice(t, s, "phone again")
	if got, err := s.PushOf(ctx, again.ID); err != nil || got.Seq != 0 || !got.Token.Empty() {
		t.Fatalf("a new pairing: %+v %v", got, err)
	}
	// The old pairing's late unregister (a smaller number, another
	// device) cannot undo the new pairing's registration.
	if got, err := s.RegisterPush(ctx, again.ID, pushToken(3), PushSandbox, 104); err != nil || !got.Token.Equal(pushToken(3)) {
		t.Fatalf("the new pairing's register: %+v %v", got, err)
	}
	if got, err := s.UnregisterPush(ctx, again.ID, 103); err != nil || !got.Token.Equal(pushToken(3)) || got.Seq != 104 {
		t.Fatalf("an older unregister undid the new pairing: %+v %v", got, err)
	}
}
