package task

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// backMachine is the pairing back to machine mch_aaa... that B commits.
func backMachine(pairingID, key string) Machine {
	return Machine{PairingID: pairingID, Name: "x", MachineID: "mch_" + strings.Repeat("a", 32), Address: "127.0.0.1:7444",
		Pin: strings.Repeat("c", 64), Fingerprint: strings.Repeat(key, 64)}
}

// B's pairback goes through the one receipt gate: the same code again
// answers the pairing it made; the same secret with another code is
// ErrKeyUsed; another secret while that pairing is in progress or active
// is a PairedError; another epoch, a revoked grant or a grant of another
// machine commit nothing.
func TestPairBackReceipt(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	t0 := time.Now()
	if _, err := s.CreateInvitation(ctx, "mini", TokenHash("s1"), Scopes{Projects: []string{"/w"}, View: true}, t0, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	g, _, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("s1"), PairingID: "pai_a", MachineID: "mch_" + strings.Repeat("a", 32), Fingerprint: strings.Repeat("1", 64)}, t0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := s.Identity(ctx)
	in := ReceiptIn{Grant: g.ID, Key: TokenHash("back1"), Digest: strings.Repeat("d", 64), Epoch: id.Epoch}
	code := strings.Repeat("5", 64)
	other := in
	other.Epoch = "hep_" + strings.Repeat("0", 32)
	if _, _, err := s.PairBack(ctx, other, backMachine("pai_back0", "2"), code); !errors.Is(err, ErrEpoch) {
		t.Fatalf("another epoch: %v", err)
	}
	stranger := backMachine("pai_back0", "2")
	stranger.MachineID = "mch_" + strings.Repeat("e", 32)
	if _, _, err := s.PairBack(ctx, in, stranger, code); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a code of another machine: %v", err)
	}
	m, found, err := s.PairBack(ctx, in, backMachine("pai_back1", "2"), code)
	if err != nil || found || m.Name != "mini" || m.Direction != DirectionBack {
		t.Fatalf("pairback: %+v %v %v", m, found, err)
	}
	// The repeat answers the same pairing and makes no other.
	again, found, err := s.PairBack(ctx, in, backMachine("pai_back2", "3"), code)
	if err != nil || !found || again.PairingID != "pai_back1" {
		t.Fatalf("repeat: %+v %v %v", again, found, err)
	}
	changed := in
	changed.Digest = strings.Repeat("e", 64)
	if _, _, err := s.PairBack(ctx, changed, backMachine("pai_back3", "4"), code); !errors.Is(err, ErrKeyUsed) {
		t.Fatalf("same secret, another code: %v", err)
	}
	second := in
	second.Key = TokenHash("back2")
	if _, _, err := s.PairBack(ctx, second, backMachine("pai_back4", "5"), strings.Repeat("6", 64)); !errors.As(err, new(*PairedError)) {
		t.Fatalf("another secret while one exists: %v", err)
	}
	list, _ := s.Machines(ctx)
	if len(list) != 1 {
		t.Fatalf("pairings: %+v", list)
	}
	// A revoked grant pairs nothing back.
	if _, _, err := s.RevokeGrant(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	third := in
	third.Key = TokenHash("back3")
	if _, _, err := s.PairBack(ctx, third, backMachine("pai_back5", "6"), strings.Repeat("7", 64)); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("revoked grant: %v", err)
	}
}

// A's back invitation pairs only the machine it is bound to, never
// expires, works only while its pairing is active, and survives the
// cleanup of expired invitations.
func TestBackInvitation(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	b := "mch_" + strings.Repeat("b", 32)
	m := Machine{PairingID: "pai_00001", Name: "b", MachineID: b, Address: "127.0.0.1:7443", Pin: strings.Repeat("c", 64),
		Fingerprint: strings.Repeat("d", 64), BackScopes: Scopes{Projects: []string{"/p"}, View: true}}
	if _, _, err := s.AddMachine(ctx, m, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBackInvitation(ctx, m.PairingID, TokenHash("back")); !errors.Is(err, ErrNotPairing) {
		t.Fatalf("before active: %v", err)
	}
	epoch := "hep_" + strings.Repeat("1", 32)
	if _, err := s.MachinePaired(ctx, m.PairingID, "grant_x", epoch, Scopes{}); err != nil {
		t.Fatal(err)
	}
	// In quarantine no back invitation is made.
	if _, err := s.DeclareRestored(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBackInvitation(ctx, m.PairingID, TokenHash("back")); !errors.Is(err, ErrQuarantine) {
		t.Fatalf("in quarantine: %v", err)
	}
	if _, err := s.ReleaseRestored(ctx); err != nil {
		t.Fatal(err)
	}
	inv, err := s.CreateBackInvitation(ctx, m.PairingID, TokenHash("back"))
	if err != nil || inv.MachineID != b || inv.PairingID != m.PairingID || inv.Scopes.Projects[0] != "/p" || !inv.Scopes.View {
		t.Fatalf("back invitation: %+v %v", inv, err)
	}
	if _, err := s.CreateBackInvitation(ctx, m.PairingID, TokenHash("back2")); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second one: %v", err)
	}
	// The cleanup of expired invitations keeps it.
	late := time.Now().Add(72 * time.Hour)
	if _, err := s.CreateInvitation(ctx, "late", TokenHash("s3"), Scopes{Projects: []string{"/w"}}, late, late.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BackInvitation(ctx, m.PairingID); err != nil || got.ID != inv.ID {
		t.Fatalf("after the cleanup: %+v %v", got, err)
	}
	req := func(machine, pairing string) PairRequest {
		return PairRequest{SecretHash: TokenHash("back"), PairingID: pairing, MachineID: machine, Fingerprint: strings.Repeat("9", 64)}
	}
	if _, reason, err := s.Pair(ctx, req("mch_"+strings.Repeat("e", 32), "pai_e"), late); err != nil || reason != PairConflict {
		t.Fatalf("another machine: %q %v", reason, err)
	}
	// No expiry: a week later the bound machine pairs.
	g, reason, err := s.Pair(ctx, req(b, "pai_b"), late.Add(7*24*time.Hour))
	if err != nil || reason != "" || g.MachineID != b || g.Name != "b" || g.Scopes.Projects[0] != "/p" {
		t.Fatalf("bound machine: %+v %q %v", g, reason, err)
	}
	if got, _ := s.BackInvitation(ctx, m.PairingID); got.GrantID != g.ID {
		t.Fatalf("used by: %+v", got)
	}
	// Another back invitation of a pairing that is no longer active.
	m2 := m
	m2.PairingID, m2.Name, m2.MachineID, m2.Fingerprint = "pai_00002", "c", "mch_"+strings.Repeat("c", 32), strings.Repeat("8", 64)
	if _, _, err := s.AddMachine(ctx, m2, strings.Repeat("f", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MachinePaired(ctx, m2.PairingID, "grant_y", epoch, Scopes{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBackInvitation(ctx, m2.PairingID, TokenHash("back-c")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MachineRevoked(ctx, m2.PairingID); err != nil {
		t.Fatal(err)
	}
	c := PairRequest{SecretHash: TokenHash("back-c"), PairingID: "pai_c", MachineID: m2.MachineID, Fingerprint: strings.Repeat("7", 64)}
	if _, reason, err := s.Pair(ctx, c, late); err != nil || reason != PairRevoked {
		t.Fatalf("pairing not active: %q %v", reason, err)
	}
}

// One relationship ends both ways in one transaction: revoking a grant
// removes the pairing of the same relationship, and removing, a refused
// key or a pairing back refused as revoked revokes its grant. Another
// relationship with the same machine is untouched.
func TestRevokeCouples(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := "mch_" + strings.Repeat("b", 32)
	epoch := "hep_" + strings.Repeat("1", 32)
	// setup: A's active out pairing to b whose back invitation b used.
	setup := func(t *testing.T) (*Store, Machine, Grant) {
		s, err := Open(freshPath(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		m := Machine{PairingID: "pai_00001", Name: "b", MachineID: b, Address: "127.0.0.1:7443", Pin: strings.Repeat("c", 64),
			Fingerprint: strings.Repeat("d", 64), BackScopes: Scopes{View: true}}
		if _, _, err := s.AddMachine(ctx, m, strings.Repeat("e", 64)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MachinePaired(ctx, m.PairingID, "grant_x", epoch, Scopes{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateBackInvitation(ctx, m.PairingID, TokenHash("back")); err != nil {
			t.Fatal(err)
		}
		g, _, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("back"), PairingID: "pai_b", MachineID: b, Fingerprint: strings.Repeat("9", 64)}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		// An unrelated grant to the same machine from a plain invitation.
		if _, err := s.CreateInvitation(ctx, "b2", TokenHash("plain"), Scopes{Projects: []string{"/w"}}, time.Now(), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("plain"), PairingID: "pai_back2", MachineID: b, Fingerprint: strings.Repeat("8", 64)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		return s, m, g
	}
	revoked := func(t *testing.T, s *Store, id string) bool {
		t.Helper()
		gs, _ := s.MachineGrants(ctx)
		for _, g := range gs {
			if g.ID == id {
				return g.RevokedAt != ""
			}
		}
		t.Fatalf("no grant %s", id)
		return false
	}
	others := func(t *testing.T, s *Store) {
		t.Helper()
		gs, _ := s.MachineGrants(ctx)
		for _, g := range gs {
			if g.Name == "b2" && g.RevokedAt != "" {
				t.Fatal("the unrelated grant was revoked")
			}
		}
	}
	t.Run("revoke", func(t *testing.T) {
		s, m, g := setup(t)
		_, _, removed, err := s.RevokeMachineGrant(ctx, g.ID)
		if err != nil || len(removed) != 1 || removed[0].PairingID != m.PairingID || removed[0].State != "removed" {
			t.Fatalf("revoke: %+v %v", removed, err)
		}
		if _, _, again, err := s.RevokeMachineGrant(ctx, g.ID); err != nil || len(again) != 0 {
			t.Fatalf("again: %+v %v", again, err)
		}
		others(t, s)
	})
	for name, end := range map[string]func(*Store, context.Context, string) (Machine, error){
		"remove":  (*Store).RemoveMachine,
		"refused": (*Store).MachineRevoked,
	} {
		t.Run(name, func(t *testing.T) {
			s, m, g := setup(t)
			if _, err := end(s, ctx, m.PairingID); err != nil {
				t.Fatal(err)
			}
			if !revoked(t, s, g.ID) {
				t.Fatal("the grant of the relationship stays active")
			}
			others(t, s)
		})
	}
	// B's side: its pairing back fails as revoked, so its grant goes too.
	t.Run("pairback refused", func(t *testing.T) {
		s, err := Open(freshPath(t))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		a := "mch_" + strings.Repeat("a", 32)
		if _, err := s.CreateInvitation(ctx, "mini", TokenHash("s1"), Scopes{Projects: []string{"/w"}, View: true}, time.Now(), time.Now().Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		g, _, err := s.Pair(ctx, PairRequest{SecretHash: TokenHash("s1"), PairingID: "pai_a", MachineID: a, Fingerprint: strings.Repeat("1", 64)}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := s.Identity(ctx)
		m, _, err := s.PairBack(ctx, ReceiptIn{Grant: g.ID, Key: TokenHash("k"), Digest: strings.Repeat("d", 64), Epoch: id.Epoch}, backMachine("pai_back1", "2"), strings.Repeat("5", 64))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.MachineFailed(ctx, m.PairingID, PairExpired); err != nil || revoked(t, s, g.ID) {
			t.Fatalf("another reason revoked the grant: %v", err)
		}
		// A failed pairing back may not be failed again; make a fresh one.
		if _, err := s.write(`UPDATE machines SET state='pairing' WHERE pairing_id=?`, m.PairingID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MachineFailed(ctx, m.PairingID, PairRevoked); err != nil || !revoked(t, s, g.ID) {
			t.Fatalf("refused as revoked: %v", err)
		}
	})
}
