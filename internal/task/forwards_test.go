package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// pairMachine pairs machine mch_aaa... as name with scopes on f's ledger
// (B's side) and returns its grant id with the ledger's epoch.
func (f *fixture) pairMachine(name string, scopes Scopes) (grant, epoch string) {
	f.t.Helper()
	at := time.Now()
	secret := "cjs_" + name
	if _, err := f.s.CreateInvitation(f.ctx, name, TokenHash(secret), scopes, at, at.Add(time.Minute)); err != nil {
		f.t.Fatal(err)
	}
	g, reason, err := f.s.Pair(f.ctx, PairRequest{SecretHash: TokenHash(secret), PairingID: "pai_" + name, MachineID: "mch_" + strings.Repeat("a", 32),
		Fingerprint: TokenHash(name)}, at)
	if err != nil || reason != "" {
		f.t.Fatalf("pair: %q %v", reason, err)
	}
	id, err := f.s.Identity(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return g.ID, id.Epoch
}

func linkDelegate(grant, key, epoch, digest string) func(*Delegate) {
	return func(d *Delegate) {
		d.Originator, d.Key = LinkOriginator(grant), key
		d.Receipt = &ReceiptIn{Grant: grant, Key: key, Digest: digest, Epoch: epoch}
	}
}

func TestReceiptsAndSettle(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/work"}})
	d1 := strings.Repeat("1", 64)
	tk := f.delegate("fwd_1", "one", linkDelegate(grant, "fwd_1", epoch, d1))
	if tk.Originator != LinkOriginator(grant) {
		t.Fatalf("originator %q", tk.Originator)
	}
	again := f.delegate("fwd_1", "one", linkDelegate(grant, "fwd_1", epoch, d1))
	if again.ID != tk.ID {
		t.Fatalf("repeat made %s, want %s", again.ID, tk.ID)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Profile: "fake", Brief: "one", Cwd: "/work", Key: "fwd_1", Originator: LinkOriginator(grant),
		Receipt: &ReceiptIn{Grant: grant, Key: "fwd_1", Digest: strings.Repeat("2", 64), Epoch: epoch}}); !errors.Is(err, ErrConflict) || errors.Is(err, ErrSettled) {
		t.Fatalf("another digest: %v", err)
	}
	if r, err := f.s.Settle(f.ctx, grant, "fwd_1", epoch); err != nil || r.Outcome != ReceiptCommitted || r.TaskID != tk.ID {
		t.Fatalf("settle of a committed key: %+v %v", r, err)
	}
	// Settle first: the late original never runs.
	if r, err := f.s.Settle(f.ctx, grant, "fwd_2", epoch); err != nil || r.Outcome != ReceiptRefused || r.Kind != ReceiptSettle {
		t.Fatalf("settle of an unknown key: %+v %v", r, err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Profile: "fake", Brief: "two", Cwd: "/work", Key: "fwd_2", Originator: LinkOriginator(grant),
		Receipt: &ReceiptIn{Grant: grant, Key: "fwd_2", Digest: d1, Epoch: epoch}}); !errors.Is(err, ErrSettled) {
		t.Fatalf("late original: %v", err)
	}
	other := "hep_" + strings.Repeat("e", 32)
	if _, err := f.s.Settle(f.ctx, grant, "fwd_3", other); !errors.Is(err, ErrEpoch) {
		t.Fatalf("settle under another epoch: %v", err)
	}
	if _, _, err := f.s.Delegate(f.ctx, Delegate{Profile: "fake", Brief: "three", Cwd: "/work", Key: "fwd_3", Originator: LinkOriginator(grant),
		Receipt: &ReceiptIn{Grant: grant, Key: "fwd_3", Digest: d1, Epoch: other}}); !errors.Is(err, ErrEpoch) {
		t.Fatalf("delegate under another epoch: %v", err)
	}
	if _, _, err := f.s.ReceiptOf(f.ctx, grant, "fwd_3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another epoch wrote a receipt: %v", err)
	}
	// Quarantine refuses both, and holds the link's tasks from dispatch.
	if _, err := f.s.DeclareRestored(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	id, _ := f.s.Identity(f.ctx)
	if _, err := f.s.Settle(f.ctx, grant, "fwd_4", id.Epoch); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("settle in quarantine: %v", err)
	}
	ses := f.session(tk)
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a != nil {
		t.Fatalf("quarantine dispatched a link task: %+v %v", a, err)
	}
	if _, err := f.s.ReleaseRestored(f.ctx); err != nil {
		t.Fatal(err)
	}
	if a, err := f.s.NextAttempt(f.ctx, ses, compose); err != nil || a == nil {
		t.Fatalf("after release: %+v %v", a, err)
	}
	// A link task belongs to its grant: a local caller cannot claim it.
	if _, err := f.s.Claim(f.ctx, "orig", []string{tk.ID}); !errors.Is(err, ErrOtherGrant) {
		t.Fatalf("claim of a link task: %v", err)
	}
}

// Settle races the delayed original: whichever commits first, both
// answers name one outcome, and the task exists exactly when the receipt
// says committed.
func TestFederationSettleRaceInLedger(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant, epoch := f.pairMachine("mini", Scopes{Projects: []string{"/work"}})
	for i := range 20 {
		key := fmt.Sprintf("fwd_r%d", i)
		var wg sync.WaitGroup
		var tk Task
		var derr, serr error
		var r Receipt
		wg.Add(2)
		go func() {
			defer wg.Done()
			tk, _, derr = f.s.Delegate(f.ctx, Delegate{Profile: "fake", Brief: key, Cwd: "/work", Key: key, Originator: LinkOriginator(grant),
				Receipt: &ReceiptIn{Grant: grant, Key: key, Digest: strings.Repeat("1", 64), Epoch: epoch}})
		}()
		go func() {
			defer wg.Done()
			r, serr = f.s.Settle(f.ctx, grant, key, epoch)
		}()
		wg.Wait()
		switch {
		case serr != nil:
			t.Fatalf("%s settle: %v", key, serr)
		case r.Outcome == ReceiptCommitted && (derr != nil || r.TaskID != tk.ID):
			t.Fatalf("%s: committed %s, delegate %s %v", key, r.TaskID, tk.ID, derr)
		case r.Outcome == ReceiptRefused && !errors.Is(derr, ErrSettled):
			t.Fatalf("%s: refused, delegate %v", key, derr)
		}
	}
}

func TestForwardsAndReferences(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := f.ctx
	pin, fp, code := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	bID, epoch := "mch_"+strings.Repeat("b", 32), "hep_"+strings.Repeat("c", 32)
	if _, _, err := f.s.AddMachine(ctx, Machine{PairingID: "pai_one1", Name: "b", MachineID: bID, Address: "127.0.0.1:1", Pin: pin, Fingerprint: fp}, code); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("d", 64)
	if _, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "k1", "delegate", digest, time.Minute); !errors.Is(err, ErrNotActive) {
		t.Fatalf("forward before pairing: %v", err)
	}
	if _, err := f.s.MachinePaired(ctx, "pai_one1", "grant_1", epoch, Scopes{}); err != nil {
		t.Fatal(err)
	}
	fw, existed, err := f.s.CreateForward(ctx, "pai_one1", "o", "k1", "delegate", digest, time.Minute)
	if err != nil || existed || fw.State != ForwardSending || fw.Epoch != epoch || !strings.HasPrefix(fw.ID, "fwd_") {
		t.Fatalf("forward: %+v %v", fw, err)
	}
	if again, existed, err := f.s.CreateForward(ctx, "pai_one1", "o", "k1", "delegate", digest, time.Minute); err != nil || !existed || again.ID != fw.ID {
		t.Fatalf("same key: %+v %v", again, err)
	}
	if _, err := f.s.FindForward(ctx, "o", "k1", strings.Repeat("e", 64), time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("other digest: %v", err)
	}
	if _, err := f.s.FindForward(ctx, "other", "k1", digest, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another originator's key: %v", err)
	}
	// Keyless: found while sending or unknown, whatever its age.
	kl, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "", "delegate", digest, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.FindForward(ctx, "o", "", digest, 0); err != nil || got.ID != kl.ID {
		t.Fatalf("keyless sending: %+v %v", got, err)
	}
	if err := f.s.StopSending(ctx); err != nil {
		t.Fatal(err)
	}
	unknown, err := f.s.UnknownForwards(ctx)
	if err != nil || len(unknown) != 2 {
		t.Fatalf("unknown after start: %+v %v", unknown, err)
	}
	if got, err := f.s.FindForward(ctx, "o", "", digest, 0); err != nil || got.ID != kl.ID || got.State != ForwardUnknown {
		t.Fatalf("keyless unknown: %+v %v", got, err)
	}
	// A refused keyless forward is no longer found: a repeat is new work.
	if _, err := f.s.ForwardRefused(ctx, kl.ID, "settled", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.FindForward(ctx, "o", "", digest, time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("keyless refused: %v", err)
	}

	// The receipt commits the forward and the reference.
	detail := func(state string) json.RawMessage { return json.RawMessage(`{"state":"` + state + `"}`) }
	c := Confirmed{TaskID: "task_b1", ContextID: "ctx_b1", Epoch: epoch, Version: 3, Detail: detail("submitted")}
	if _, err := f.s.CommitControl(ctx, fw.ID, Confirmed{TaskID: "task_b1", ContextID: "ctx_b1", Epoch: "hep_" + strings.Repeat("e", 32), Version: 3,
		Detail: detail("submitted")}, nil); !errors.Is(err, ErrEpoch) {
		t.Fatalf("receipt of another epoch: %v", err)
	}
	if got, err := f.s.CommitControl(ctx, fw.ID, c, nil); err != nil || got.State != ForwardCommitted || got.TaskID != "task_b1" {
		t.Fatalf("commit: %+v %v", got, err)
	}
	if got, err := f.s.CommitControl(ctx, fw.ID, c, nil); err != nil || got.State != ForwardCommitted {
		t.Fatalf("commit again: %+v %v", got, err)
	}
	if _, err := f.s.ForwardRefused(ctx, fw.ID, "late", ""); err != nil {
		t.Fatal(err)
	}
	refs, err := f.s.RemoteTasks(ctx, "o", "task_b1")
	if err != nil || len(refs) != 1 || refs[0].Version != 3 || refs[0].Key != "k1" || refs[0].MachineID != bID {
		t.Fatalf("reference: %+v %v", refs, err)
	}
	if refs, _ := f.s.RemoteTasks(ctx, "other", "task_b1"); len(refs) != 0 {
		t.Fatalf("another originator reads the reference: %+v", refs)
	}
	// By version: newer applies, older does not.
	if r, err := f.s.ApplyRemote(ctx, bID, Confirmed{TaskID: "task_b1", ContextID: "ctx_b1", Epoch: epoch, Version: 5, Detail: detail("working")}); err != nil ||
		r.Version != 5 {
		t.Fatalf("newer: %+v %v", r, err)
	}
	if r, err := f.s.ApplyRemote(ctx, bID, Confirmed{TaskID: "task_b1", ContextID: "ctx_b1", Epoch: epoch, Version: 4, Detail: detail("submitted")}); err != nil ||
		r.Version != 5 || !strings.Contains(string(r.Detail), "working") {
		t.Fatalf("older: %+v %v", r, err)
	}
	// B's history changed: A adopts the new epoch; the reference stays
	// frozen in its own, and a new forward takes the new one.
	newEpoch := "hep_" + strings.Repeat("f", 32)
	if err := f.s.AdoptEpoch(ctx, "pai_one1", newEpoch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ApplyRemote(ctx, bID, Confirmed{TaskID: "task_b1", ContextID: "ctx_b1", Epoch: newEpoch, Version: 9, Detail: detail("completed")}); !errors.Is(err, ErrEpoch) {
		t.Fatalf("read of another history: %v", err)
	}
	if fw2, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "k2", "delegate", digest, time.Minute); err != nil || fw2.Epoch != newEpoch {
		t.Fatalf("forward after adoption: %+v %v", fw2, err)
	}
	// A ledger in quarantine sends nothing.
	if _, err := f.s.DeclareRestored(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "k3", "delegate", digest, time.Minute); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("forward in quarantine: %v", err)
	}
}

func TestCommitForwardRechecksPairing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := f.ctx
	bID := "mch_" + strings.Repeat("b", 32)
	e1, e2 := "hep_"+strings.Repeat("1", 32), "hep_"+strings.Repeat("2", 32)
	if _, _, err := f.s.AddMachine(ctx, Machine{PairingID: "pai_one1", Name: "b", MachineID: bID, Address: "127.0.0.1:1", Pin: strings.Repeat("1", 64),
		Fingerprint: strings.Repeat("2", 64)}, strings.Repeat("3", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.MachinePaired(ctx, "pai_one1", "grant_1", e1, Scopes{}); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("d", 64)
	old, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "k1", "delegate", digest, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.AdoptEpoch(ctx, "pai_one1", e2); err != nil {
		t.Fatal(err)
	}
	detail := json.RawMessage(`{}`)
	if _, err := f.s.CommitControl(ctx, old.ID, Confirmed{TaskID: "task_1", ContextID: "ctx_1", Epoch: e1, Version: 1, Detail: detail}, nil); !errors.Is(err, ErrEpoch) {
		t.Fatalf("receipt of the old epoch: %v", err)
	}
	cur, _, err := f.s.CreateForward(ctx, "pai_one1", "o", "k2", "delegate", digest, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RemoveMachine(ctx, "pai_one1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CommitControl(ctx, cur.ID, Confirmed{TaskID: "task_2", ContextID: "ctx_2", Epoch: e2, Version: 1, Detail: detail}, nil); !errors.Is(err, ErrNotActive) {
		t.Fatalf("receipt after removal: %v", err)
	}
	for _, id := range []string{old.ID, cur.ID} {
		if got, _ := f.s.ForwardByID(ctx, id); got.State != ForwardSending {
			t.Fatalf("forward %s: %+v", id, got)
		}
	}
}

// ReceiptOf returns the receipt of a grant's request key, and the digest
// of its request; ErrNotFound when there is none.
func (s *Store) ReceiptOf(ctx context.Context, grant, key string) (Receipt, string, error) {
	return receiptIn(ctx, s.db, grant, key)
}
